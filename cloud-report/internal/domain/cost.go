package domain

import "time"

type CloudProvider string

const (
	AWS   CloudProvider = "aws"
	Azure CloudProvider = "azure"
	GCP   CloudProvider = "gcp"
)

type TimeRange struct {
	From time.Time
	To   time.Time
}

type CostItem struct {
	Provider CloudProvider
	Account  string
	Service  string
	Month    time.Time
	Cost     float64
	Currency string
}

type CostReport struct {
	GeneratedAt time.Time
	Range       TimeRange
	Items       []CostItem
	Total       float64
}

type ForecastItem struct {
	Provider CloudProvider
	Account  string
	Amount   float64
	Currency string
}

type ForecastReport struct {
	GeneratedAt time.Time
	Range       TimeRange
	Items       []ForecastItem
	Total       float64
}
