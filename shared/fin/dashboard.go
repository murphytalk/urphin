package fin

import (
	"maps"
	"math"
	"slices"
	"strings"
	"unicode"
)

type DashboardHolding struct {
	SectorWeights                           map[string]float64
	Symbol, Currency, QuoteCurrency, Sector string
	Shares, Price, PreviousClose            float64
	AvgCost                                 float64
	HasPreviousClose                        bool
	CurrencyMismatch                        bool
	UnavailableReason                       string
}

type DashboardValue struct {
	Symbol, Currency, Sector              string
	Shares, Price                         float64
	Native, Base, Exposure                float64
	DayChange, DayBasis, DayChangePercent float64
	CostChange, CostBasis, CostReturn     float64
	CostChangeNative                      float64
	Status                                string
	NativeAvailable                       bool
	BaseAvailable, DayChangeAvailable     bool
	CostChangeAvailable                   bool
}

type DashboardSector struct {
	Name, DailyChangeLabel                    string
	Exposure, DailyChange                     float64
	CostChange, CostReturn                    float64
	DailyChangeAvailable, CostChangeAvailable bool
	MarketValues, ProfitValues                []DashboardCurrencyValue
}

type DashboardCurrencyValue struct {
	Currency string  `json:"currency"`
	Amount   float64 `json:"amount"`
}

type Dashboard struct {
	Rows                   []DashboardValue
	Sectors                []DashboardSector
	GrossBase              float64
	CostChange, CostReturn float64
	CostChangeAvailable    bool
	Partial                bool
}

// CalculateDashboardValues applies FX after native valuation and weights only comparable rows.
func CalculateDashboardValues(holdings []DashboardHolding, base string, rates map[string]float64) Dashboard {
	base = strings.ToUpper(strings.TrimSpace(base))
	if base == "" {
		base = "USD"
	}
	d := Dashboard{}
	denominators := make(map[string]float64)
	sectorDenominators := make(map[string]float64)
	sectorNumerators := make(map[string]float64)
	sectorUnavailable := make(map[string]bool)
	costSectorNumerators := make(map[string]float64)
	costSectorDenominators := make(map[string]float64)
	costSectorUnavailable := make(map[string]bool)
	sectorMarketValues := make(map[string]map[string]float64)
	sectorProfitValues := make(map[string]map[string]float64)
	allocations := make([]map[string]float64, 0, len(holdings))
	for _, h := range holdings {
		if h.Shares == 0 && h.UnavailableReason == "" {
			continue
		}
		currency, mismatch := ResolveQuoteCurrency(h.Currency, h.QuoteCurrency)

		sector := strings.TrimSpace(h.Sector)
		if sector == "" {
			sector = "Unknown sector"
		}
		weights := dashboardSectorWeights(h)
		allocations = append(allocations, weights)
		row := DashboardValue{Symbol: h.Symbol, Currency: currency, Sector: sector, Shares: h.Shares, Price: h.Price}
		if h.UnavailableReason != "" {
			row.Status = h.UnavailableReason
			d.Partial = true
			d.Rows = append(d.Rows, row)
			continue
		}
		if !finiteDashboard(h.Price) || h.Price <= 0 || currency == "" {
			switch {
			case currency == "":
				row.Status = "Currency unavailable"
			default:
				row.Status = "Quote pending or unusable"
			}
			d.Partial = true
			d.Rows = append(d.Rows, row)
			continue
		}
		if mismatch || h.CurrencyMismatch {
			row.Status = "Position and quote currencies disagree"
			d.Partial = true
			d.Rows = append(d.Rows, row)
			continue
		}
		row.Native = h.Shares * h.Price
		row.NativeAvailable = finiteDashboard(row.Native)
		rate, ok := FXRate(currency, base, rates)
		if !ok || !finiteDashboard(row.Native*rate) {
			row.Status = "FX conversion unavailable"
			d.Partial = true
			d.Rows = append(d.Rows, row)
			continue
		}
		row.Base = row.Native * rate
		row.BaseAvailable = true
		row.DayChangeAvailable = h.HasPreviousClose && finiteDashboard(h.PreviousClose) && h.PreviousClose > 0
		if row.DayChangeAvailable {
			row.DayChange = h.Shares * (h.Price - h.PreviousClose) * rate
			row.DayBasis = math.Abs(h.Shares * h.PreviousClose * rate)
			row.DayChangeAvailable = finiteDashboard(row.DayChange) && finiteDashboard(row.DayBasis) && row.DayBasis > 0
			if row.DayChangeAvailable {
				row.DayChangePercent = row.DayChange / row.DayBasis * 100
				row.DayChangeAvailable = finiteDashboard(row.DayChangePercent)
			}
		}
		row.CostChangeAvailable = finiteDashboard(h.AvgCost) && h.AvgCost > 0
		if row.CostChangeAvailable {
			costBasisNative := h.Shares * h.AvgCost
			costBasisBase := costBasisNative * rate
			row.CostChangeNative = row.Native - costBasisNative
			row.CostBasis = math.Abs(costBasisBase)
			row.CostChange = row.Base - costBasisBase
			row.CostChangeAvailable = finiteDashboard(costBasisNative) && finiteDashboard(row.CostChangeNative) && finiteDashboard(row.CostBasis) && row.CostBasis > 0 && finiteDashboard(row.CostChange)
			if row.CostChangeAvailable {
				row.CostReturn = row.CostChange / row.CostBasis * 100
				row.CostChangeAvailable = finiteDashboard(row.CostReturn)
			}
		}
		exposure := math.Abs(row.Base)
		if exposure > 0 {
			for name, weight := range weights {
				denominators[name] += exposure * weight
				if sectorMarketValues[name] == nil {
					sectorMarketValues[name] = make(map[string]float64)
				}
				sectorMarketValues[name][currency] += row.Native * weight
				if row.DayChangeAvailable {
					sectorDenominators[name] += row.DayBasis * weight
					sectorNumerators[name] += row.DayChange * weight
				} else {
					sectorUnavailable[name] = true
				}
				if row.CostChangeAvailable {
					costSectorNumerators[name] += row.CostChange * weight
					costSectorDenominators[name] += row.CostBasis * weight
					if sectorProfitValues[name] == nil {
						sectorProfitValues[name] = make(map[string]float64)
					}
					sectorProfitValues[name][currency] += row.CostChangeNative * weight
				} else {
					costSectorUnavailable[name] = true
				}
			}
		}
		d.Rows = append(d.Rows, row)
	}
	costComplete, costChange, costBasis := len(d.Rows) > 0, 0.0, 0.0
	for i, row := range d.Rows {
		if !row.BaseAvailable {
			for name := range allocations[i] {
				sectorUnavailable[name] = true
				costSectorUnavailable[name] = true
			}
			costComplete = false
			continue
		}
		d.GrossBase += math.Abs(row.Base)
		if row.CostChangeAvailable {
			costChange += row.CostChange
			costBasis += row.CostBasis
		} else {
			costComplete = false
		}
	}
	if costComplete && costBasis > 0 && finiteDashboard(costChange) && finiteDashboard(costBasis) {
		costReturn := costChange / costBasis * 100
		if finiteDashboard(costReturn) {
			d.CostChange, d.CostReturn, d.CostChangeAvailable = costChange, costReturn, true
		}
	}
	for i := range d.Rows {
		row := &d.Rows[i]
		if row.BaseAvailable && d.GrossBase > 0 && finiteDashboard(row.Base) {
			row.Exposure = math.Abs(row.Base) / d.GrossBase * 100
		}
	}
	sectors := make([]string, 0, len(denominators))
	for name := range denominators {
		sectors = append(sectors, name)
	}
	slices.Sort(sectors)
	for _, name := range sectors {
		sector := DashboardSector{Name: name}
		if d.GrossBase > 0 {
			sector.Exposure = denominators[name] / d.GrossBase * 100
		}
		basis := sectorDenominators[name]
		if !sectorUnavailable[name] && basis > 0 && finiteDashboard(basis) {
			change := sectorNumerators[name] / basis * 100
			if finiteDashboard(change) {
				sector.DailyChange, sector.DailyChangeAvailable = change, true
			}
		}
		if sector.DailyChangeAvailable {
			sector.DailyChangeLabel = "available"
		} else {
			sector.DailyChangeLabel = "Daily change unavailable"
		}
		costBasis := costSectorDenominators[name]
		if !costSectorUnavailable[name] && costBasis > 0 && finiteDashboard(costBasis) {
			costChange := costSectorNumerators[name]
			costReturn := costChange / costBasis * 100
			if finiteDashboard(costChange) && finiteDashboard(costReturn) {
				sector.CostChange, sector.CostReturn, sector.CostChangeAvailable = costChange, costReturn, true
			}
		}
		sector.MarketValues = dashboardCurrencyValues(sectorMarketValues[name])
		if sector.CostChangeAvailable {
			sector.ProfitValues = dashboardCurrencyValues(sectorProfitValues[name])
		}
		d.Sectors = append(d.Sectors, sector)
	}
	slices.SortFunc(d.Rows, func(a, b DashboardValue) int {
		if a.Exposure > b.Exposure {
			return -1
		}
		if a.Exposure < b.Exposure {
			return 1
		}
		return strings.Compare(a.Symbol, b.Symbol)
	})
	return d
}

// ResolveQuoteCurrency returns the native currency and whether the quote agrees.
func ResolveQuoteCurrency(position, quote string) (currency string, mismatch bool) {
	position = strings.ToUpper(strings.TrimSpace(position))
	quote = strings.ToUpper(strings.TrimSpace(quote))
	if position == "" {
		return quote, false
	}
	return position, quote != "" && position != quote
}

func FXRate(from, to string, rates map[string]float64) (float64, bool) {
	if from == to {
		return 1, from != ""
	}
	if rate := rates[from+to]; rate > 0 && finiteDashboard(rate) {
		return rate, true
	}
	if rate := rates[to+from]; rate > 0 && finiteDashboard(rate) && finiteDashboard(1/rate) {
		return 1 / rate, true
	}
	return 0, false
}

func finiteDashboard(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func dashboardCurrencyValues(values map[string]float64) []DashboardCurrencyValue {
	currencies := slices.Sorted(maps.Keys(values))
	result := make([]DashboardCurrencyValue, 0, len(currencies))
	for _, currency := range currencies {
		if finiteDashboard(values[currency]) {
			result = append(result, DashboardCurrencyValue{Currency: currency, Amount: values[currency]})
		}
	}
	return result
}

func dashboardSectorWeights(h DashboardHolding) map[string]float64 {
	weights := make(map[string]float64)
	total := 0.0
	for _, key := range slices.Sorted(maps.Keys(h.SectorWeights)) {
		weight := h.SectorWeights[key]
		if strings.TrimSpace(key) == "" || !finiteDashboard(weight) || weight < 0 || weight > 1 {
			total = 0
			break
		}
		if weight > 0 {
			weights[sectorLabel(key)] += weight
			total += weight
		}
	}
	if total <= 0 || total > 1.001 {
		return map[string]float64{sectorLabel(h.Sector): 1}
	}
	if total >= 0.999 {
		for name := range weights {
			weights[name] /= total
		}
	} else {
		weights["Unknown sector"] += 1 - total
	}
	return weights
}

func sectorLabel(value string) string {
	words := strings.Fields(strings.NewReplacer("-", " ", "_", " ").Replace(value))
	key := strings.ToLower(strings.Join(words, ""))
	switch key {
	case "":
		return "Unknown sector"
	case "technology":
		return "Technology"
	case "healthcare":
		return "Healthcare"
	case "financialservices":
		return "Financial Services"
	case "realestate":
		return "Real Estate"
	case "communicationservices":
		return "Communication Services"
	case "consumercyclical":
		return "Consumer Cyclical"
	case "consumerdefensive":
		return "Consumer Defensive"
	case "basicmaterials":
		return "Basic Materials"
	case "energy":
		return "Energy"
	case "industrials":
		return "Industrials"
	case "utilities":
		return "Utilities"
	case "unknownsector":
		return "Unknown sector"
	}
	for i, word := range words {
		letters := []rune(word)
		letters[0] = unicode.ToUpper(letters[0])
		words[i] = string(letters)
	}
	return strings.Join(words, " ")
}
