package unary

import (
	"context"
	"net/http"
	"testing"
)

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
