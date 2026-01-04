package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"cloud-report/internal/domain"
	"cloud-report/internal/providers/aws"
	"cloud-report/internal/providers/azure"
	"cloud-report/internal/providers/gcp"
	"cloud-report/internal/report"
)

func main() {
	ctx := context.Background()

	awsProvider, err := aws.New(ctx)
	if err != nil {
		log.Fatalf("init aws provider: %v", err)
	}

	azureProvider, azureErr := azure.New(ctx)
	if azureErr != nil {
		log.Printf("warn: init azure provider failed, azure disabled: %v", azureErr)
	}

	var gcpProvider *gcp.Provider

	providers := []domain.CostProvider{awsProvider}
	if azureErr == nil {
		providers = append(providers, azureProvider)
	}

	fromFlag := flag.String("from", "", "Start date (YYYY-MM-DD). Default: first day of current month")
	toFlag := flag.String("to", "", "End date (YYYY-MM-DD). Default: today (UTC)")
	forecastFlag := flag.Bool("forecast", false, "Include forecast for the current month")
	aggregateFlag := flag.Bool("aggregate", false, "Aggregate costs across the range by service")
	awsAccountsFlag := flag.String("aws-accounts", "148652852588", "Comma-separated AWS linked account IDs")
	awsOUFlag := flag.String("aws-organizational-units", "", "Comma-separated AWS OU IDs to expand into linked accounts")
	azureSubsFlag := flag.String("azure-subscriptions", "", "Comma-separated Azure subscription IDs")
	azureMGFlag := flag.String("azure-management-groups", "", "Comma-separated Azure management group IDs to expand into subscriptions")
	gcpProjectFlag := flag.String("gcp-project", "", "GCP project ID that hosts the billing export table")
	gcpDatasetFlag := flag.String("gcp-billing-dataset", "", "BigQuery dataset name for the billing export")
	gcpTableFlag := flag.String("gcp-billing-table", "", "BigQuery table name for the billing export (without dataset)")
	gcpBillingAccountsFlag := flag.String("gcp-billing-accounts", "", "Comma-separated GCP billing account IDs (e.g. 0000-0000-0000)")

	flag.Parse()

	if *gcpProjectFlag != "" && *gcpDatasetFlag != "" && *gcpTableFlag != "" {
		table := fmt.Sprintf("%s.%s", *gcpDatasetFlag, *gcpTableFlag)
		p, err := gcp.New(ctx, *gcpProjectFlag, table)
		if err != nil {
			log.Printf("warn: init gcp provider failed, gcp disabled: %v", err)
		} else {
			gcpProvider = p
			providers = append(providers, gcpProvider)
		}
	} else if *gcpProjectFlag != "" || *gcpDatasetFlag != "" || *gcpTableFlag != "" {
		log.Printf("warn: gcp disabled: need gcp-project, gcp-billing-dataset, and gcp-billing-table")
	}

	service := report.New(providers...)

	now := time.Now().UTC()
	// Build the requested reporting window; defaults to month-to-date when flags are omitted.
	tr, err := buildTimeRange(*fromFlag, *toFlag, now)
	if err != nil {
		log.Fatalf("invalid time range: %v", err)
	}

	accounts := parseCSV(*awsAccountsFlag)
	ous := parseCSV(*awsOUFlag)
	if len(ous) > 0 {
		ouAccounts, err := awsProvider.AccountsForOUs(ctx, ous)
		if err != nil {
			log.Fatalf("list accounts for OUs: %v", err)
		}
		accounts = append(accounts, ouAccounts...)
	}
	accounts = dedupe(accounts)

	azureSubs := parseCSV(*azureSubsFlag)
	azureMGs := parseCSV(*azureMGFlag)
	if azureErr == nil && len(azureMGs) > 0 {
		subs, err := azureProvider.SubscriptionsForManagementGroups(ctx, azureMGs)
		if err != nil {
			log.Fatalf("list subscriptions for mg: %v", err)
		}
		azureSubs = append(azureSubs, subs...)
	}
	azureSubs = dedupe(azureSubs)

	gcpAccounts := dedupe(parseCSV(*gcpBillingAccountsFlag))

	targets := map[domain.CloudProvider][]string{
		domain.AWS:   accounts,
		domain.Azure: azureSubs,
	}
	if gcpProvider != nil && len(gcpAccounts) > 0 {
		targets[domain.GCP] = gcpAccounts
	}

	rpt, err := service.Generate(ctx, targets, tr)
	if err != nil {
		log.Fatalf("generate costs: %v", err)
	}

	fmt.Printf("Cost from %s to %s\n", tr.From.Format("2006-01-02"), tr.To.Format("2006-01-02"))
	fmt.Printf("Total cost: %.2f\n", rpt.Total)
	for _, i := range rpt.Items {
		fmt.Printf(
			"%s %s %s %s: %.2f %s\n",
			i.Month.Format("2006-01"),
			i.Provider,
			i.Account,
			i.Service,
			i.Cost,
			i.Currency,
		)
	}

	if *aggregateFlag {
		aggs := aggregateCosts(rpt.Items)
		fmt.Printf("\nAggregated by service\n")
		for _, a := range aggs {
			fmt.Printf("%s %s: %.2f %s\n", a.Provider, a.Service, a.Amount, a.Currency)
		}
	}

	if *forecastFlag {
		forecastRange := currentMonthRange(now)
		// Forecast is always run for the current month, independent of the historical range above.
		fr, err := service.Forecast(ctx, targets, forecastRange)
		if err != nil {
			log.Fatalf("forecast: %v", err)
		}

		fmt.Printf("\nForecast for %s to %s\n", forecastRange.From.Format("2006-01-02"), forecastRange.To.Format("2006-01-02"))
		fmt.Printf("Total forecast: %.2f\n", fr.Total)
		for _, i := range fr.Items {
			fmt.Printf("%s %s: %.2f %s\n", i.Provider, i.Account, i.Amount, i.Currency)
		}
	}
}

func buildTimeRange(fromStr, toStr string, now time.Time) (domain.TimeRange, error) {
	startOfMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	defaultFrom := startOfMonth
	defaultTo := now

	from, err := parseDate(fromStr, defaultFrom)
	if err != nil {
		return domain.TimeRange{}, err
	}

	to, err := parseDate(toStr, defaultTo)
	if err != nil {
		return domain.TimeRange{}, err
	}

	if to.Before(from) {
		return domain.TimeRange{}, fmt.Errorf("invalid range: to %s before from %s", to, from)
	}

	return domain.TimeRange{From: from, To: to}, nil
}

func parseDate(v string, fallback time.Time) (time.Time, error) {
	if strings.TrimSpace(v) == "" {
		return fallback, nil
	}
	t, err := time.Parse("2006-01-02", v)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func currentMonthRange(now time.Time) domain.TimeRange {
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	return domain.TimeRange{From: start, To: end}
}

func parseCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	var values []string
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			values = append(values, trimmed)
		}
	}
	return values
}

func dedupe(values []string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, v := range values {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

type aggregateRow struct {
	Provider domain.CloudProvider
	Service  string
	Currency string
	Amount   float64
}

func aggregateCosts(items []domain.CostItem) []aggregateRow {
	byKey := make(map[aggregateRow]float64)
	for _, i := range items {
		key := aggregateRow{Provider: i.Provider, Service: i.Service, Currency: i.Currency}
		byKey[key] += i.Cost
	}

	rows := make([]aggregateRow, 0, len(byKey))
	for k, v := range byKey {
		k.Amount = v
		rows = append(rows, k)
	}

	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Provider != rows[j].Provider {
			return rows[i].Provider < rows[j].Provider
		}
		return rows[i].Service < rows[j].Service
	})

	return rows
}
