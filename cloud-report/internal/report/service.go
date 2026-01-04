package report

import (
	"context"
	"log"
	"sync"
	"time"

	"cloud-report/internal/domain"
)

type Service struct {
	providers []domain.CostProvider
}

func New(providers ...domain.CostProvider) *Service {
	return &Service{providers: providers}
}

func (s *Service) Generate(
	ctx context.Context,
	targets map[domain.CloudProvider][]string,
	r domain.TimeRange,
) (*domain.CostReport, error) {

	results := make(chan []domain.CostItem)
	var wg sync.WaitGroup

	for _, p := range s.providers {
		accounts := targets[p.Name()]
		for _, acct := range accounts {
			wg.Add(1)

			// Fetch each account concurrently to aggregate costs faster across providers.
			go func(provider domain.CostProvider, account string) {
				defer wg.Done()
				items, err := provider.GetCosts(ctx, account, r)
				if err != nil {
					log.Printf("cost fetch failed provider=%s account=%s: %v", provider.Name(), account, err)
					return
				}
				results <- items
			}(p, acct)
		}
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	report := &domain.CostReport{
		GeneratedAt: time.Now(),
		Range:       r,
	}

	for items := range results {
		for _, i := range items {
			report.Items = append(report.Items, i)
			report.Total += i.Cost
		}
	}

	return report, nil
}

func (s *Service) Forecast(
	ctx context.Context,
	targets map[domain.CloudProvider][]string,
	r domain.TimeRange,
) (*domain.ForecastReport, error) {

	results := make(chan *domain.ForecastItem)
	var wg sync.WaitGroup

	for _, p := range s.providers {
		accounts := targets[p.Name()]
		for _, acct := range accounts {
			wg.Add(1)

			// Fetch forecast per account concurrently, mirroring cost behavior.
			go func(provider domain.CostProvider, account string) {
				defer wg.Done()
				item, err := provider.GetForecast(ctx, account, r)
				if err != nil {
					log.Printf("forecast fetch failed provider=%s account=%s: %v", provider.Name(), account, err)
					return
				}
				if item == nil {
					log.Printf("forecast empty provider=%s account=%s", provider.Name(), account)
					return
				}
				results <- item
			}(p, acct)
		}
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	report := &domain.ForecastReport{
		GeneratedAt: time.Now(),
		Range:       r,
	}

	for item := range results {
		report.Items = append(report.Items, *item)
		report.Total += item.Amount
	}

	return report, nil
}
