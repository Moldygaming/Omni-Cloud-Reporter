package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"cloud-report/internal/domain"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/managementgroups/armmanagementgroups"
)

type Provider struct {
	queryClient    *armcostmanagement.QueryClient
	entitiesClient *armmanagementgroups.EntitiesClient
}

// New creates an Azure provider using client credential auth via environment variables:
// AZURE_TENANT_ID, AZURE_CLIENT_ID, AZURE_CLIENT_SECRET. Optional AZURE_AUTHORITY_HOST.
func New(ctx context.Context) (*Provider, error) {
	cred, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		return nil, fmt.Errorf("azure credential: %w", err)
	}

	costFactory, err := armcostmanagement.NewClientFactory(cred, nil)
	if err != nil {
		return nil, fmt.Errorf("azure cost factory: %w", err)
	}
	queryClient := costFactory.NewQueryClient()

	mgFactory, err := armmanagementgroups.NewClientFactory(cred, nil)
	if err != nil {
		return nil, fmt.Errorf("azure mg factory: %w", err)
	}
	entitiesClient := mgFactory.NewEntitiesClient()

	return &Provider{
		queryClient:    queryClient,
		entitiesClient: entitiesClient,
	}, nil
}

func (p *Provider) Name() domain.CloudProvider {
	return domain.Azure
}

func (p *Provider) GetCosts(ctx context.Context, subscription string, r domain.TimeRange) ([]domain.CostItem, error) {
	scope := fmt.Sprintf("/subscriptions/%s", subscription)

	req := arccQueryRequest(r)

	resp, err := p.queryClient.Usage(ctx, scope, req, nil)
	if err != nil {
		return nil, fmt.Errorf("query costs: %w", err)
	}

	return parseCostRows(subscription, resp.Properties, r)
}

func (p *Provider) GetForecast(ctx context.Context, subscription string, r domain.TimeRange) (*domain.ForecastItem, error) {
	// Forecast not implemented for Azure yet; return nil to avoid blocking other providers.
	return nil, nil
}

func arccQueryRequest(r domain.TimeRange) armcostmanagement.QueryDefinition {
	return armcostmanagement.QueryDefinition{
		Type:      to.Ptr(armcostmanagement.ExportTypeUsage),
		Timeframe: to.Ptr(armcostmanagement.TimeframeTypeCustom),
		TimePeriod: &armcostmanagement.QueryTimePeriod{
			From: &r.From,
			To:   &r.To,
		},
		Dataset: &armcostmanagement.QueryDataset{
			Granularity: to.Ptr(armcostmanagement.GranularityTypeDaily),
			Aggregation: map[string]*armcostmanagement.QueryAggregation{
				"totalCost": {
					Name:     to.Ptr("PreTaxCost"),
					Function: to.Ptr(armcostmanagement.FunctionTypeSum),
				},
			},
			Grouping: []*armcostmanagement.QueryGrouping{
				{
					Type: to.Ptr(armcostmanagement.QueryColumnTypeDimension),
					Name: to.Ptr("ServiceName"),
				},
				{
					Type: to.Ptr(armcostmanagement.QueryColumnTypeDimension),
					Name: to.Ptr("MeterCategory"),
				},
				{
					Type: to.Ptr(armcostmanagement.QueryColumnTypeDimension),
					Name: to.Ptr("Meter"),
				},
				{
					Type: to.Ptr(armcostmanagement.QueryColumnTypeDimension),
					Name: to.Ptr("ChargeType"),
				},
			},
		},
	}
}

func parseCostRows(subscription string, props *armcostmanagement.QueryProperties, r domain.TimeRange) ([]domain.CostItem, error) {
	if props == nil || props.Columns == nil || props.Rows == nil {
		return nil, nil
	}

	colIndex := map[string]int{}
	for i, c := range props.Columns {
		if c.Name != nil {
			colIndex[*c.Name] = i
		}
	}

	serviceIdx, ok := colIndex["ServiceName"]
	if !ok {
		return nil, fmt.Errorf("response missing ServiceName column")
	}
	meterCategoryIdx, hasMeterCategory := colIndex["MeterCategory"]
	meterNameIdx, hasMeterName := colIndex["Meter"]
	if !hasMeterName {
		meterNameIdx, hasMeterName = colIndex["MeterName"]
	}
	chargeTypeIdx, hasChargeType := colIndex["ChargeType"]
	costIdx, ok := colIndex["PreTaxCost"]
	if !ok {
		costIdx, ok = colIndex["totalCost"]
		if !ok {
			return nil, fmt.Errorf("response missing cost column")
		}
	}
	monthIdx, hasMonth := colIndex["UsageDate"]
	currencyIdx, hasCurrency := colIndex["Currency"]

	var items []domain.CostItem
	for _, row := range props.Rows {
		service := stringValue(row, serviceIdx)
		meterCat := ""
		if hasMeterCategory {
			meterCat = stringValue(row, meterCategoryIdx)
		}
		meterName := ""
		if hasMeterName {
			meterName = stringValue(row, meterNameIdx)
		}
		chargeType := ""
		if hasChargeType {
			chargeType = stringValue(row, chargeTypeIdx)
		}

		// cost can be float64 or json.Number; handle both.
		var cost float64
		switch v := row[costIdx].(type) {
		case float64:
			cost = v
		case int64:
			cost = float64(v)
		case int32:
			cost = float64(v)
		case json.Number:
			fv, _ := v.Float64()
			cost = fv
		case string:
			fmt.Sscanf(v, "%f", &cost)
		}

		var month time.Time
		if hasMonth {
			switch v := row[monthIdx].(type) {
			case float64:
				month = parseUsageDateFloat(v)
			case int64:
				month = parseUsageDateFloat(float64(v))
			case json.Number:
				fv, _ := v.Float64()
				month = parseUsageDateFloat(fv)
			case string:
				month = parseUsageDateString(v)
			}
		}
		if month.IsZero() {
			month = time.Date(r.From.Year(), r.From.Month(), 1, 0, 0, 0, 0, time.UTC)
		}

		currency := ""
		if hasCurrency {
			currency = stringValue(row, currencyIdx)
		}

		detail := service
		if meterName != "" {
			detail = fmt.Sprintf("%s | %s", detail, meterName)
		}
		if chargeType != "" {
			detail = fmt.Sprintf("%s | %s", detail, chargeType)
		}
		if meterCat != "" {
			detail = fmt.Sprintf("%s | %s", detail, meterCat)
		}

		items = append(items, domain.CostItem{
			Provider: domain.Azure,
			Account:  subscription,
			Service:  detail,
			Month:    month,
			Cost:     cost,
			Currency: currency,
		})
	}

	return items, nil
}

// SubscriptionsForManagementGroups returns subscription IDs for the given management group IDs.

func (p *Provider) SubscriptionsForManagementGroups(ctx context.Context, mgIDs []string) ([]string, error) {
	var subs []string
	for _, mg := range mgIDs {
		filter := fmt.Sprintf("name eq '%s'", mg)
		search := armmanagementgroups.EntitySearchTypeChildrenOnly
		pager := p.entitiesClient.NewListPager(&armmanagementgroups.EntitiesClientListOptions{
			GroupName: to.Ptr(filter),
			Search:    &search,
		})
		for pager.More() {
			page, err := pager.NextPage(ctx)
			if err != nil {
				return nil, fmt.Errorf("list subscriptions for mg %s: %w", mg, err)
			}
			for _, e := range page.Value {
				if e.Type != nil && *e.Type == "Subscription" && e.Name != nil {
					subs = append(subs, *e.Name)
				}
			}
		}
	}
	return subs, nil
}

func parseUsageDateFloat(v float64) time.Time {
	// Azure returns UsageDate as YYYYMMDD numeric.
	if v == 0 {
		return time.Time{}
	}
	// convert to integer then format.
	iv := int64(v)
	return parseUsageDateString(fmt.Sprintf("%d", iv))
}

func parseUsageDateString(s string) time.Time {
	if len(s) == 8 {
		if t, err := time.Parse("20060102", s); err == nil {
			return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
		}
	}
	if len(s) == 6 {
		if t, err := time.Parse("200601", s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func stringValue(row []interface{}, idx int) string {
	if idx < 0 || idx >= len(row) {
		return ""
	}
	switch v := row[idx].(type) {
	case string:
		return v
	case fmt.Stringer:
		return v.String()
	case json.Number:
		return v.String()
	case float64:
		return fmt.Sprintf("%g", v)
	case int64:
		return fmt.Sprintf("%d", v)
	case int32:
		return fmt.Sprintf("%d", v)
	default:
		return ""
	}
}
