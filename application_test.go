package cloudprint_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	cp "github.com/cloudprint-me/cloudprint-go"
	"github.com/golang-jwt/jwt/v5"
)

func TestApplicationAudience(t *testing.T) {
	pemKey, public := keyPair()
	const gateway = "https://gateway.example.test:8443"
	const environment = "https://api.example.test:9443"
	for _, tc := range []struct {
		name, baseURL, audienceOrigin string
		wantRoute, wantAudience       string
	}{
		{"default", "", "", canonicalAPI, canonicalAPI},
		{"explicit HTTPS port", canonicalAPI + ":443", "", canonicalAPI + ":443", canonicalAPI},
		{"gateway", gateway + "/", "", gateway, canonicalAPI},
		{"independent environment", gateway, environment + "/", gateway, environment},
		{"audience only", "", environment, canonicalAPI, environment},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			opts := options(func(r *http.Request) (*http.Response, error) {
				calls++
				audience := tc.wantAudience + "/partner-api/v1"
				endpoint := tc.wantRoute + "/partner-api/v1/usage?period=2026-01"
				if calls == 2 {
					path := "/developer-api/v1/app-installations/" + installationID + "/access-tokens"
					audience = tc.wantAudience + path
					endpoint = tc.wantRoute + path
				}
				if r.URL.String() != endpoint {
					t.Fatalf("request URL %q, want %q", r.URL, endpoint)
				}
				_, err := jwt.Parse(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), func(*jwt.Token) (any, error) { return public, nil }, jwt.WithValidMethods([]string{"RS256"}), jwt.WithAudience(audience))
				if err != nil {
					t.Errorf("assertion for %s: %v", endpoint, err)
				}
				return response(403, ""), nil
			})
			opts.APIBaseURL = tc.baseURL
			opts.AudienceOrigin = tc.audienceOrigin
			app := must(cp.NewApplication("app", keyID, pemKey, opts))
			_, usageErr := app.Usage(t.Context(), "2026-01")
			client := must(app.Installation(cp.Installation{ID: strings.ToUpper(installationID)}))
			_, tokenErr := client.AccessToken(t.Context())
			var apiErr *cp.APIError
			if calls != 2 || !errors.As(usageErr, &apiErr) || !errors.As(tokenErr, &apiErr) {
				t.Fatal("expected one rejection per request")
			}
		})
	}
}
