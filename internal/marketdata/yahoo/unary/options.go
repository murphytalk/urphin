package unary

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	c "github.com/murphytalk/urphin/internal"
)

// OptionPriceSnapshot contains Yahoo's last trade for one option contract.
type OptionPriceSnapshot struct {
	Price         float64
	LastTradeDate time.Time
}

type OptionSnapshot struct {
	LastPrice         *float64
	ImpliedVolatility *float64
}

type optionChainResponse struct {
	OptionChain struct {
		Result []struct {
			Options []optionExpiration `json:"options"`
		} `json:"result"`
		Error *struct {
			Code        string `json:"code"`
			Description string `json:"description"`
		} `json:"error"`
	} `json:"optionChain"`
}

type optionExpiration struct {
	Expiration int64            `json:"expirationDate"`
	Calls      []optionContract `json:"calls"`
	Puts       []optionContract `json:"puts"`
}

type optionContract struct {
	Strike            float64  `json:"strike"`
	LastPrice         *float64 `json:"lastPrice"`
	ImpliedVolatility *float64 `json:"impliedVolatility"`
	LastTradeDate     int64    `json:"lastTradeDate"`
	Expiration        int64    `json:"expiration"`
}

// GetOptionSnapshots looks up the requested contracts with one chain request per ticker and expiration.
func (u *UnaryAPI) GetOptionSnapshots(ctx context.Context, options []c.Option) (map[c.Option]OptionSnapshot, error) {
	ctx, cancel := u.requestContext(ctx)
	defer cancel()
	groups := make(map[string][]c.Option)
	var batchErr error
	for _, option := range options {
		if strings.TrimSpace(option.Ticker) == "" || !validStrike(option.Strike) || (option.CP != "C" && option.CP != "P") {
			batchErr = errors.Join(batchErr, fmt.Errorf("invalid option contract %+v", option))
			continue
		}
		key := option.Ticker + " " + option.Expiry
		groups[key] = append(groups[key], option)
	}
	result := make(map[c.Option]OptionSnapshot, len(options))
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		if err := ctx.Err(); err != nil {
			return result, errors.Join(batchErr, err)
		}
		group := groups[key]
		chains, err := u.owner.getOptionExpirations(ctx, group[0].Ticker, group[0].Expiry)
		if err != nil {
			batchErr = errors.Join(batchErr, err)
			continue
		}
		for _, option := range group {
			contract, found := findOptionContract(chains, option.CP, option.Strike)
			if !found {
				continue
			}
			snapshot := OptionSnapshot{}
			if contract.LastPrice != nil && *contract.LastPrice >= 0 {
				snapshot.LastPrice = contract.LastPrice
			}
			if contract.ImpliedVolatility != nil && *contract.ImpliedVolatility > 0 {
				snapshot.ImpliedVolatility = contract.ImpliedVolatility
			}
			result[option] = snapshot
		}
	}
	return result, errors.Join(batchErr, ctx.Err())
}

func validStrike(strike float64) bool { return strike > 0 && !math.IsInf(strike, 0) }

func (u *requestOwner) getOptionLastPrice(ctx context.Context, ticker, optionType, expiration string, strike float64) (OptionPriceSnapshot, error) {
	ticker = strings.TrimSpace(ticker)
	if ticker == "" {
		return OptionPriceSnapshot{}, fmt.Errorf("Yahoo option ticker is required")
	}
	if !validStrike(strike) {
		return OptionPriceSnapshot{}, fmt.Errorf("invalid option strike %v", strike)
	}
	optionType = strings.ToLower(strings.TrimSpace(optionType))
	if optionType != "call" && optionType != "put" {
		return OptionPriceSnapshot{}, fmt.Errorf("invalid option type %q: use call or put", optionType)
	}
	chains, err := u.getOptionExpirations(ctx, ticker, expiration)
	if err != nil {
		return OptionPriceSnapshot{}, err
	}
	contract, found := findOptionContract(chains, strings.ToUpper(optionType[:1]), strike)
	if !found {
		return OptionPriceSnapshot{}, fmt.Errorf("Yahoo returned no %s contract for %s expiring %s at strike %.8g", strings.ToUpper(optionType), ticker, expiration, strike)
	}
	if contract.LastPrice == nil || *contract.LastPrice <= 0 {
		return OptionPriceSnapshot{}, fmt.Errorf("Yahoo has no positive last price for %s %s %s %.8g", ticker, strings.ToUpper(optionType), expiration, strike)
	}
	var lastTradeDate time.Time
	if contract.LastTradeDate > 0 {
		lastTradeDate = time.Unix(contract.LastTradeDate, 0).UTC()
	}
	return OptionPriceSnapshot{Price: *contract.LastPrice, LastTradeDate: lastTradeDate}, nil
}

func (u *requestOwner) getOptionExpirations(ctx context.Context, ticker, expiration string) ([]optionExpiration, error) {
	expirationDate, err := time.Parse("2006-01-02", expiration)
	if err != nil {
		return nil, fmt.Errorf("invalid option expiration %q: use YYYY-MM-DD", expiration)
	}
	epoch := expirationDate.Unix()
	query := url.Values{"date": {strconv.FormatInt(epoch, 10)}}
	var result optionChainResponse
	if u.randomMktData {
		return nil, fmt.Errorf("Yahoo option quotes are unavailable in random market-data mode")
	}
	path := "/v7/finance/options/" + url.PathEscape(ticker)
	if err := u.getJSON(ctx, path, query, &result); err != nil {
		return nil, err
	}
	if result.OptionChain.Error != nil {
		return nil, fmt.Errorf("Yahoo options API returned %s: %s", result.OptionChain.Error.Code, result.OptionChain.Error.Description)
	}
	if len(result.OptionChain.Result) == 0 {
		return nil, fmt.Errorf("Yahoo returned no option chain for %s expiring %s", ticker, expiration)
	}
	chains := slices.DeleteFunc(result.OptionChain.Result[0].Options, func(chain optionExpiration) bool {
		return chain.Expiration != 0 && chain.Expiration != epoch
	})
	for i, chain := range chains {
		otherExpiration := func(contract optionContract) bool { return contract.Expiration != 0 && contract.Expiration != epoch }
		chains[i].Calls = slices.DeleteFunc(chain.Calls, otherExpiration)
		chains[i].Puts = slices.DeleteFunc(chain.Puts, otherExpiration)
	}
	return chains, nil
}

func findOptionContract(chains []optionExpiration, callOrPut string, strike float64) (optionContract, bool) {
	for _, chain := range chains {
		contracts := chain.Puts
		if callOrPut == "C" {
			contracts = chain.Calls
		}
		for _, contract := range contracts {
			if math.Abs(contract.Strike-strike) > 1e-8 {
				continue
			}
			return contract, true
		}
	}
	return optionContract{}, false
}
