// Package gsheet reads formatted values from Google Sheets without modifying them.
package gsheet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

const (
	googleTokenURL = "https://oauth2.googleapis.com/token"
	sheetsBaseURL  = "https://sheets.googleapis.com/v4/spreadsheets/"
	readOnlyScope  = "https://www.googleapis.com/auth/spreadsheets.readonly"
	readTimeout    = 20 * time.Second
)

var spreadsheetIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Reader loads its service account key on each ReadValues call.
type Reader struct {
	credentialsFile string
	transport       http.RoundTripper
}

func NewReader(credentialsFile string) *Reader {
	return &Reader{credentialsFile: credentialsFile}
}

// ReadValues returns formatted, row-major values. Missing values means an empty result.
func (r *Reader) ReadValues(ctx context.Context, spreadsheetID, rangeName string) ([][]any, error) {
	if r == nil || r.credentialsFile == "" {
		return nil, errors.New("Google Sheets credentials are not configured")
	}
	if !spreadsheetIDPattern.MatchString(spreadsheetID) || rangeName == "" {
		return nil, errors.New("invalid Google Sheets spreadsheet ID or range")
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	data, err := os.ReadFile(r.credentialsFile)
	if err != nil {
		return nil, errors.New("read Google credentials file")
	}
	config, err := google.JWTConfigFromJSON(data, readOnlyScope)
	if err != nil || config.Email == "" || len(config.PrivateKey) == 0 {
		return nil, errors.New("invalid Google credentials file: expected a service account JSON key")
	}
	config.TokenURL = googleTokenURL
	transport := r.transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	client := &http.Client{
		// The JWT token source uses PostForm without a request context.
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			return transport.RoundTrip(request.WithContext(ctx))
		}),
		CheckRedirect: rejectRedirect,
	}
	authContext := context.WithValue(ctx, oauth2.HTTPClient, client)
	token, err := config.TokenSource(authContext).Token()
	if err != nil || !token.Valid() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("authenticate Google Sheets request failed")
	}
	requestURL := sheetsBaseURL + url.PathEscape(spreadsheetID) + "/values/" + url.PathEscape(rangeName)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, errors.New("build Google Sheets request")
	}
	token.SetAuthHeader(request)
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Google Sheets request failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		switch response.StatusCode {
		case http.StatusForbidden, http.StatusNotFound:
			return nil, fmt.Errorf("Google Sheets read denied or spreadsheet unavailable (HTTP %d); check spreadsheet access and ID", response.StatusCode)
		default:
			return nil, fmt.Errorf("Google Sheets request failed (HTTP %d)", response.StatusCode)
		}
	}
	var result struct {
		Values [][]any `json:"values"`
	}
	decoder := json.NewDecoder(response.Body)
	if err := decoder.Decode(&result); err != nil {
		return nil, errors.New("decode Google Sheets response")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, errors.New("decode Google Sheets response")
	}
	if result.Values == nil {
		return [][]any{}, nil
	}
	return result.Values, nil
}

func rejectRedirect(*http.Request, []*http.Request) error {
	return errors.New("Google endpoint redirect rejected")
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }
