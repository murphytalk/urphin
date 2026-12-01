package gsheet

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func writeFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

func serviceAccountKey(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	data, err := json.Marshal(map[string]string{
		"type": "service_account", "client_email": "test@example.invalid",
		"private_key": string(keyPEM), "private_key_id": "key-id",
		"token_uri": "https://example.invalid/token",
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "service-account.json")
	writeFile(t, path, data)
	return path
}

func tokenResponse() *http.Response {
	return response(http.StatusOK, `{"access_token":"service-access","token_type":"Bearer","expires_in":3600}`)
}

func TestReadValuesWithOneServiceAccountKey(t *testing.T) {
	credentials := serviceAccountKey(t)
	before, err := os.ReadFile(credentials)
	if err != nil {
		t.Fatal(err)
	}
	reader := NewReader(credentials)
	var tokenCalls, sheetCalls int
	reader.transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
		deadline, ok := request.Context().Deadline()
		if !ok || time.Until(deadline) > readTimeout || time.Until(deadline) <= 0 {
			t.Errorf("request deadline = %v, set = %v", deadline, ok)
		}
		switch request.URL.String() {
		case googleTokenURL:
			tokenCalls++
			if request.Method != http.MethodPost {
				t.Errorf("token method = %s", request.Method)
			}
			if err := request.ParseForm(); err != nil {
				t.Fatal(err)
			}
			parts := strings.Split(request.Form.Get("assertion"), ".")
			if len(parts) != 3 {
				t.Fatal("invalid JWT assertion")
			}
			claims, err := base64.RawURLEncoding.DecodeString(parts[1])
			if err != nil {
				t.Fatal(err)
			}
			var claim struct {
				Scope    string `json:"scope"`
				Audience string `json:"aud"`
			}
			if json.Unmarshal(claims, &claim) != nil || claim.Scope != readOnlyScope || claim.Audience != googleTokenURL {
				t.Errorf("JWT claims = %+v", claim)
			}
			return tokenResponse(), nil
		case sheetsBaseURL + "sheet_id/values/%27REBALANCE%27%21A:A":
			sheetCalls++
			if request.Method != http.MethodGet || request.Body != nil {
				t.Errorf("expected a Sheets GET without a body")
			}
			if request.Header.Get("Authorization") != "Bearer service-access" {
				t.Error("missing Sheets bearer token")
			}
			return response(http.StatusOK, `{"values":[["AAPL",1],["MSFT"]]}`), nil
		default:
			t.Fatalf("unexpected request to %s", request.URL)
			return nil, nil
		}
	})
	values, err := reader.ReadValues(t.Context(), "sheet_id", "'REBALANCE'!A:A")
	if err != nil {
		t.Fatal(err)
	}
	if tokenCalls != 1 || sheetCalls != 1 {
		t.Fatalf("token calls = %d, sheet calls = %d", tokenCalls, sheetCalls)
	}
	if len(values) != 2 || len(values[0]) != 2 || len(values[1]) != 1 || values[0][0] != "AAPL" || values[0][1] != float64(1) {
		t.Fatalf("values = %#v", values)
	}
	after, err := os.ReadFile(credentials)
	if err != nil || string(after) != string(before) {
		t.Fatalf("service account key changed: %v", err)
	}
}

func TestReadValuesHandlesEndpointResponses(t *testing.T) {
	credentials := serviceAccountKey(t)
	redirect := func() *http.Response {
		r := response(http.StatusTemporaryRedirect, "")
		r.Header.Set("Location", "https://example.invalid")
		return r
	}
	for _, tc := range []struct {
		name    string
		token   *http.Response
		sheet   *http.Response
		wantErr string
	}{
		{"missing values", tokenResponse(), response(http.StatusOK, "{}"), ""},
		{"forbidden", tokenResponse(), response(http.StatusForbidden, "secret body"), "HTTP 403"},
		{"sheet redirect", tokenResponse(), redirect(), "Google Sheets request failed"},
		{"malformed", tokenResponse(), response(http.StatusOK, "{"), "decode Google Sheets response"},
		{"trailing JSON", tokenResponse(), response(http.StatusOK, "{} {}"), "decode Google Sheets response"},
		{"token rejected", response(http.StatusBadRequest, "secret body"), nil, "authenticate Google Sheets"},
		{"token redirect", redirect(), nil, "authenticate Google Sheets"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := NewReader(credentials)
			reader.transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch request.URL.String() {
				case googleTokenURL:
					return tc.token, nil
				case sheetsBaseURL + "sheet_id/values/range":
					if tc.sheet != nil {
						return tc.sheet, nil
					}
				}
				t.Fatalf("unexpected request to %s", request.URL)
				return nil, nil
			})
			values, err := reader.ReadValues(t.Context(), "sheet_id", "range")
			if tc.wantErr == "" {
				if err != nil || values == nil || len(values) != 0 {
					t.Fatalf("ReadValues = %#v, %v", values, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) || strings.Contains(err.Error(), "secret body") {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestReadValuesHonorsCancellation(t *testing.T) {
	reader := NewReader(serviceAccountKey(t))
	ctx, cancel := context.WithCancel(t.Context())
	reader.transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.String() != googleTokenURL {
			t.Fatalf("unexpected request to %s", request.URL)
		}
		cancel()
		return nil, request.Context().Err()
	})
	_, err := reader.ReadValues(ctx, "sheet_id", "range")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
}

func TestReadValuesRejectsMissingOrUnsupportedCredentials(t *testing.T) {
	dir := t.TempDir()
	reader := NewReader(filepath.Join(dir, "missing.json"))
	if _, err := reader.ReadValues(t.Context(), "sheet_id", "range"); err == nil {
		t.Fatal("missing credentials were accepted")
	}
	path := filepath.Join(dir, "credentials.json")
	for _, data := range []string{
		`{`,
		`{"type":"external_account"}`,
		`{"type":"service_account"}`,
		`{"installed":{"client_id":"id","client_secret":"secret"}}`,
		`{"web":{"client_id":"id","client_secret":"secret"}}`,
		`{"type":"authorized_user","refresh_token":"secret"}`,
	} {
		writeFile(t, path, []byte(data))
		reader := NewReader(path)
		reader.transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("invalid credentials triggered a network request")
			return nil, nil
		})
		_, err := reader.ReadValues(t.Context(), "sheet_id", "range")
		if err == nil || !strings.Contains(err.Error(), "expected a service account JSON key") || strings.Contains(err.Error(), "secret") {
			t.Fatalf("error = %v", err)
		}
	}
}
