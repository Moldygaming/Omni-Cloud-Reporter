package aws

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"cloud-report/internal/domain"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer/types"
	"github.com/aws/aws-sdk-go-v2/service/organizations"
)

type Provider struct {
	ce  *costexplorer.Client
	org *organizations.Client
}

func New(ctx context.Context) (*Provider, error) {
	cfg, err := config.LoadDefaultConfig(ctx,
		config.WithRegion("us-east-1"), // Cost Explorer is global
	)
	if err != nil {
		return nil, err
	}

	return &Provider{
		ce:  costexplorer.NewFromConfig(cfg),
		org: organizations.NewFromConfig(cfg),
	}, nil
}

func (p *Provider) Name() domain.CloudProvider {
	return domain.AWS
}

func (p *Provider) GetCosts(
	ctx context.Context,
	account string,
	r domain.TimeRange,
) ([]domain.CostItem, error) {

	input := &costexplorer.GetCostAndUsageInput{
		// Request monthly unblended costs grouped by AWS service for the linked account.
		TimePeriod: &types.DateInterval{
			Start: awsDate(r.From),
			End:   awsDate(r.To),
		},
		Granularity: types.GranularityMonthly,
		Metrics:     []string{"UnblendedCost"},
		Filter: &types.Expression{
			And: []types.Expression{
				{
					Dimensions: &types.DimensionValues{
						Key:    types.DimensionLinkedAccount,
						Values: []string{account},
					},
				},
				{
					Not: &types.Expression{
						Dimensions: &types.DimensionValues{
							Key:    types.DimensionRecordType,
							Values: []string{"Tax"},
						},
					},
				},
			},
		},

		GroupBy: []types.GroupDefinition{
			{
				Type: types.GroupDefinitionTypeDimension,
				Key:  awsString("SERVICE"),
			},
		},
	}

	out, err := p.ce.GetCostAndUsage(ctx, input)
	if err != nil {
		return nil, err
	}

	var items []domain.CostItem

	for _, resultByTime := range out.ResultsByTime {
		periodStart, _ := time.Parse("2006-01-02", awsStringValue(resultByTime.TimePeriod.Start))
		for _, group := range resultByTime.Groups {
			amountStr := *group.Metrics["UnblendedCost"].Amount
			amount, err := strconv.ParseFloat(amountStr, 64)
			if err != nil {
				return nil, fmt.Errorf("parse cost: %w", err)
			}
			if amount == 0 {
				continue
			}
			service := ""
			if len(group.Keys) > 0 {
				service = group.Keys[0]
			}
			// resource id grouping removed (unsupported); service only

			items = append(items, domain.CostItem{
				Provider: domain.AWS,
				Account:  account,
				Service:  service,
				Month:    periodStart,
				Cost:     amount,
				Currency: *group.Metrics["UnblendedCost"].Unit,
			})
		}
	}

	return items, nil
}

func (p *Provider) GetForecast(
	ctx context.Context,
	account string,
	r domain.TimeRange,
) (*domain.ForecastItem, error) {
	input := &costexplorer.GetCostForecastInput{
		// Ask Cost Explorer for the forecasted unblended cost for the linked account over the range.
		TimePeriod: &types.DateInterval{
			Start: awsDate(r.From),
			End:   awsDate(r.To),
		},
		Granularity: types.GranularityMonthly,
		Metric:      types.MetricUnblendedCost,
		Filter: &types.Expression{
			Dimensions: &types.DimensionValues{
				Key:    types.DimensionLinkedAccount,
				Values: []string{account},
			},
		},
	}

	out, err := p.ce.GetCostForecast(ctx, input)
	if err != nil {
		return nil, err
	}

	if out.Total == nil || out.Total.Amount == nil {
		return nil, nil
	}

	amount, err := strconv.ParseFloat(*out.Total.Amount, 64)
	if err != nil {
		return nil, fmt.Errorf("parse forecast: %w", err)
	}

	return &domain.ForecastItem{
		Provider: domain.AWS,
		Account:  account,
		Amount:   amount,
		Currency: awsStringValue(out.Total.Unit),
	}, nil
}

func awsDate(t time.Time) *string {
	s := t.Format("2006-01-02")
	return &s
}

func awsString(s string) *string {
	return &s
}

func awsStringValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// AccountsForOUs returns all account IDs for the given organizational unit IDs.
func (p *Provider) AccountsForOUs(ctx context.Context, ous []string) ([]string, error) {
	var accounts []string
	for _, ou := range ous {
		paginator := organizations.NewListAccountsForParentPaginator(p.org, &organizations.ListAccountsForParentInput{
			ParentId: awsString(ou),
		})

		for paginator.HasMorePages() {
			page, err := paginator.NextPage(ctx)
			if err != nil {
				return nil, fmt.Errorf("list accounts for OU %s: %w", ou, err)
			}
			for _, acct := range page.Accounts {
				if acct.Id != nil && *acct.Id != "" {
					accounts = append(accounts, *acct.Id)
				}
			}
		}
	}
	return accounts, nil
}
