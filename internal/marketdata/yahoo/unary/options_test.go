package unary

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	c "github.com/murphytalk/urphin/internal"
)

func TestGetOptionLastPriceSelectsCallAndExpiry(t *testing.T) {
	lastTrade := time.Date(2026, time.November, 9, 15, 30, 0, 0, time.UTC)
	var gotPath, gotDate string
	api := NewUnaryAPI(Config{
		BaseURL: "https://query1.finance.yahoo.com",
		HTTPClient: &http.Client{Transport: currencyRoundTrip(func(req *http.Request) (*http.Response, error) {
			gotPath = req.URL.Path
			gotDate = req.URL.Query().Get("date")
			body := fmt.Sprintf(`{"optionChain":{"result":[{"options":[{"calls":[{"strike":255,"lastPrice":14.25,"lastTradeDate":%d}],"puts":[{"strike":255,"lastPrice":12.5,"lastTradeDate":%d}]}]}],"error":null}}`, lastTrade.Unix(), lastTrade.Unix())
			return sessionRaceResponse(http.StatusOK, body), nil
		})},
	})
	t.Cleanup(api.CloseIdleConnections)

	got, err := api.GetOptionLastPrice(context.Background(), " AMZN ", "CALL", "2026-11-23", 255)
	if err != nil {
		t.Fatalf("GetOptionLastPrice() error = %v", err)
	}
	wantExpiry, _ := time.Parse("2006-01-02", "2026-11-23")
	if gotPath != "/v7/finance/options/AMZN" || gotDate != fmt.Sprint(wantExpiry.Unix()) {
		t.Errorf("Yahoo request = %s?date=%s", gotPath, gotDate)
	}
	if got.Price != 14.25 || !got.LastTradeDate.Equal(lastTrade) {
		t.Errorf("option snapshot = %+v, want price 14.25 at %s", got, lastTrade)
	}
}

func TestOptionSnapshotsBatchByExpiryAndKeepFieldsIndependent(t *testing.T) {
	early, _ := time.Parse("2006-01-02", "2026-05-15")
	late, _ := time.Parse("2006-01-02", "2026-06-19")
	calls := make(map[string]int)
	api := NewUnaryAPI(Config{
		BaseURL: "https://query1.finance.yahoo.com",
		HTTPClient: &http.Client{Transport: currencyRoundTrip(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/v7/finance/options/QQQ" {
				t.Fatalf("path = %s", req.URL.Path)
			}
			expiry := req.URL.Query().Get("date")
			calls[expiry]++
			body := fmt.Sprintf(`{"optionChain":{"result":[{"options":[
				{"expirationDate":%d,"calls":[{"strike":450,"lastPrice":999}]},
				{"expirationDate":%s,"calls":[{"strike":450,"expiration":%d,"lastPrice":888},
					{"strike":450,"lastPrice":0},{"strike":500,"impliedVolatility":0.24}],"puts":[{"strike":450,"lastPrice":4}]}
			]}]}}`, early.Unix()-86400, expiry, early.Unix()-86400)
			return sessionRaceResponse(http.StatusOK, body), nil
		})},
	})
	t.Cleanup(api.CloseIdleConnections)
	first := c.Option{Ticker: "QQQ", Expiry: "2026-05-15", Strike: 450, CP: "C"}
	second := c.Option{Ticker: "QQQ", Expiry: "2026-05-15", Strike: 500, CP: "C"}
	put := c.Option{Ticker: "QQQ", Expiry: "2026-05-15", Strike: 450, CP: "P"}
	later := c.Option{Ticker: "QQQ", Expiry: "2026-06-19", Strike: 450, CP: "C"}
	missing := c.Option{Ticker: "QQQ", Expiry: "2026-06-19", Strike: 600, CP: "C"}
	got, err := api.GetOptionSnapshots(context.Background(), []c.Option{first, second, put, later, first, missing})
	if err != nil || len(got) != 4 || len(calls) != 2 || calls[fmt.Sprint(early.Unix())] != 1 || calls[fmt.Sprint(late.Unix())] != 1 {
		t.Fatalf("batch = %+v, %v, requests %+v", got, err, calls)
	}
	if got[first].LastPrice == nil || *got[first].LastPrice != 0 || got[first].ImpliedVolatility != nil ||
		got[second].LastPrice != nil || got[second].ImpliedVolatility == nil || *got[second].ImpliedVolatility != .24 ||
		got[put].LastPrice == nil || *got[put].LastPrice != 4 {
		t.Errorf("contract fields: %+v", got)
	}
}

func TestRegularMarketPricesPreserveMissingPreviousClose(t *testing.T) {
	api := NewUnaryAPI(Config{
		BaseURL: "https://query1.finance.yahoo.com",
		HTTPClient: &http.Client{Transport: currencyRoundTrip(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/v7/finance/quote" || req.URL.Query().Get("symbols") != "QQQ" {
				t.Errorf("quote URL = %s", req.URL)
			}
			return sessionRaceResponse(http.StatusOK, `{"quoteResponse":{"result":[{"symbol":"QQQ","marketState":"CLOSED","regularMarketPrice":{"raw":495}}]}}`), nil
		})},
	})
	t.Cleanup(api.CloseIdleConnections)
	got, err := api.GetRegularMarketPrices(context.Background(), "QQQ")
	if err != nil || got.Price != 495 || got.PricePrevClose != 0 {
		t.Fatalf("regular price = %+v, %v", got, err)
	}
}

func TestGetOptionLastPriceRejectsInvalidOptionInputs(t *testing.T) {
	api := NewUnaryAPI(Config{RandomMktData: true})
	t.Cleanup(api.CloseIdleConnections)
	for _, test := range []struct {
		name       string
		ticker     string
		optionType string
		expiration string
		strike     float64
	}{
		{name: "missing ticker", optionType: "call", expiration: "2026-11-23", strike: 255},
		{name: "invalid type", ticker: "AMZN", optionType: "other", expiration: "2026-11-23", strike: 255},
		{name: "invalid expiration", ticker: "AMZN", optionType: "call", expiration: "2026/11/23", strike: 255},
		{name: "invalid strike", ticker: "AMZN", optionType: "call", expiration: "2026-11-23", strike: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := api.GetOptionLastPrice(context.Background(), test.ticker, test.optionType, test.expiration, test.strike); err == nil {
				t.Fatal("GetOptionLastPrice() error = nil, want validation error")
			}
		})
	}
}
