package gcp

import (
	"cloud-report/internal/domain"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"cloud.google.com/go/bigquery"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"
)

type Provider struct {
	bq    *bigquery.Client
	table string
}

func New(ctx context.Context, projectID string, table string) (*Provider, error) {
	if projectID == "" {
		return nil, fmt.Errorf("gcp project id required")
	}
	if table == "" {
		return nil, fmt.Errorf("gcp billing export table required")
	}

	client, err := bigquery.NewClient(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("init bigquery client: %w", err)
	}

	datasetID, tableID, err := parseTableRef(table)
	if err != nil {
		return nil, err
	}
	if _, err := client.Dataset(datasetID).Table(tableID).Metadata(ctx); err != nil {
		var gerr *googleapi.Error
		if errors.As(err, &gerr) && gerr.Code == 404 {
			return nil, fmt.Errorf("gcp billing export table %s not found; enable billing export to BigQuery and check dataset/table flags", table)
		}
		return nil, fmt.Errorf("check billing export table %s: %w", table, err)
	}

	return &Provider{bq: client, table: table}, nil
}

func (p *Provider) Name() domain.CloudProvider {
	return domain.GCP
}

func (p *Provider) GetCosts(ctx context.Context, billingAccount string, r domain.TimeRange) ([]domain.CostItem, error) {
	if billingAccount == "" {
		return nil, fmt.Errorf("billing account id is required")
	}

	// Query the standard Billing Export table aggregated monthly by service and resource name.
	query := p.bq.Query(fmt.Sprintf(
		"SELECT\n  billing_account_id,\n  service.description AS service,\n  IFNULL(resource.name, '') AS resource_name,\n  DATE_TRUNC(usage_start_time, MONTH) AS month,\n  SUM(cost) AS cost,\n  ANY_VALUE(currency) AS currency\nFROM `%s`\nWHERE usage_start_time >= @from AND usage_start_time < @to\n  AND billing_account_id = @billing_account\nGROUP BY billing_account_id, service, resource_name, month\nHAVING cost <> 0\nORDER BY month, service, resource_name",
		p.table,
	))

	query.Parameters = []bigquery.QueryParameter{
		{Name: "from", Value: r.From},
		{Name: "to", Value: r.To},
		{Name: "billing_account", Value: billingAccount},
	}

	it, err := query.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("run billing query: %w", err)
	}

	type row struct {
		BillingAccountID string    `bigquery:"billing_account_id"`
		Service          string    `bigquery:"service"`
		ResourceName     string    `bigquery:"resource_name"`
		Month            time.Time `bigquery:"month"`
		Cost             float64   `bigquery:"cost"`
		Currency         string    `bigquery:"currency"`
	}

	var items []domain.CostItem
	for {
		var r row
		err := it.Next(&r)
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read billing rows: %w", err)
		}

		label := r.Service
		if r.ResourceName != "" {
			label = fmt.Sprintf("%s | %s", label, r.ResourceName)
		}

		items = append(items, domain.CostItem{
			Provider: domain.GCP,
			Account:  r.BillingAccountID,
			Service:  label,
			Month:    time.Date(r.Month.Year(), r.Month.Month(), 1, 0, 0, 0, 0, time.UTC),
			Cost:     r.Cost,
			Currency: r.Currency,
		})
	}

	return items, nil
}

func parseTableRef(full string) (string, string, error) {
	parts := strings.Split(full, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("gcp billing table must be in the form dataset.table")
	}
	return parts[0], parts[1], nil
}

func (p *Provider) GetForecast(ctx context.Context, billingAccount string, r domain.TimeRange) (*domain.ForecastItem, error) {
	// Forecast not implemented for GCP.
	return nil, nil
}
