package domain

import "context"

type CostProvider interface {
	Name() CloudProvider
	GetCosts(
		ctx context.Context,
		account string,
		r TimeRange,
	) ([]CostItem, error)
	GetForecast(
		ctx context.Context,
		account string,
		r TimeRange,
	) (*ForecastItem, error)
}
