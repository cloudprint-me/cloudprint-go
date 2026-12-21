package cloudprint_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	cp "github.com/cloudprint-me/cloudprint-go"
	"github.com/golang-jwt/jwt/v5"
)

type remoteKey struct {
	public crypto.PublicKey
	sign   func([]byte) ([]byte, error)
}

func (s *remoteKey) Public() crypto.PublicKey { return s.public }
func (s *remoteKey) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	if opts != crypto.SHA256 || len(digest) != crypto.SHA256.Size() {
		return nil, errors.New("unexpected signing parameters")
	}
	return s.sign(digest)
}

func TestRemoteSigner(t *testing.T) {
	key := must(rsa.GenerateKey(rand.Reader, 2048))
	signer := &remoteKey{public: &key.PublicKey, sign: func(d []byte) ([]byte, error) { return rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d) }}
	ids := map[string]bool{}
	app := must(cp.NewApplicationWithSigner("shop", strings.ToUpper(keyID), signer, options(func(r *http.Request) (*http.Response, error) {
		audience := canonicalAPI + "/partner-api/v1"
		if strings.HasSuffix(r.URL.Path, "/access-tokens") {
			audience = canonicalAPI + r.URL.Path
		}
		claims := new(jwt.RegisteredClaims)
		token, err := jwt.ParseWithClaims(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("shop"), jwt.WithSubject("shop"), jwt.WithAudience(audience), jwt.WithIssuedAt(), jwt.WithExpirationRequired())
		if err != nil || !token.Valid || token.Header["kid"] != keyID || claims.ID == "" || ids[claims.ID] || claims.IssuedAt == nil || claims.ExpiresAt.Sub(claims.IssuedAt.Time) != 2*time.Minute {
			t.Fatal("invalid assertion")
		}
		ids[claims.ID] = true
		if r.URL.Path == "/partner-api/v1/usage" {
			return response(200, `{"period":"2026-01","starts_at":"2026-01-01T00:00:00Z","ends_at":"2026-02-01T00:00:00Z"}`), nil
		}
		return installationToken("secret", accountID), nil
	})))
	for range 2 {
		must(app.Usage(t.Context(), "2026-01"))
	}
	c := must(app.Installation(cp.Installation{ID: installationID, AccountID: accountID}))
	if must(c.AccessToken(t.Context())).Value() != "secret" || len(ids) != 3 {
		t.Error("wrong issued token or assertion count")
	}
}

func TestExpiredAssertionNeverSent(t *testing.T) {
	key := must(rsa.GenerateKey(rand.Reader, 2048))
	synctest.Test(t, func(t *testing.T) {
		signer := &remoteKey{public: &key.PublicKey, sign: func(d []byte) ([]byte, error) {
			time.Sleep(120 * time.Second)
			return rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d)
		}}
		app := must(cp.NewApplicationWithSigner("shop", keyID, signer, options(func(*http.Request) (*http.Response, error) {
			t.Fatal("sent expired assertion")
			return nil, nil
		})))
		if _, err := app.Usage(t.Context(), ""); !errors.Is(err, cp.ErrSigning) {
			t.Fatal(err)
		}
	})
}

func TestSignerFailsClosed(t *testing.T) {
	_, public := keyPair()
	noHTTP := options(func(*http.Request) (*http.Response, error) { t.Fatal("sent invalid assertion"); return nil, nil })
	for _, s := range []crypto.Signer{nil, (*remoteKey)(nil), &remoteKey{public: "secret"}, &remoteKey{public: &rsa.PublicKey{N: big.NewInt(15), E: 3}}} {
		if _, err := cp.NewApplicationWithSigner("app", keyID, s, noHTTP); !errors.Is(err, cp.ErrInvalidArgument) {
			t.Error("invalid key accepted")
		}
	}
	for _, reason := range []string{"unavailable", "wrong signature", "cancelled", "during signing"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			want := cp.ErrSigning
			if reason == "cancelled" {
				cancel()
				want = context.Canceled
			}
			signer := &remoteKey{public: public, sign: func([]byte) ([]byte, error) {
				switch reason {
				case "cancelled":
					t.Fatal("signed after cancellation")
				case "during signing":
					cancel()
				case "wrong signature":
					return []byte("secret"), nil
				}
				return nil, errors.New("secret " + link)
			}}
			if reason == "during signing" {
				want = context.Canceled
			}
			app := must(cp.NewApplicationWithSigner("app", keyID, signer, noHTTP))
			_, err := app.Usage(ctx, "")
			if !errors.Is(err, want) {
				t.Fatal(err)
			}
			assertRedacted(t, err)
			assertRedacted(t, app)
		})
	}
}

func TestExistingAccessToken(t *testing.T) {
	calls := 0
	opts := options(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/api/v1/print-jobs" || r.Header.Get("Authorization") != "Bearer "+tokenName(calls) || r.Header.Get("Idempotency-Key") != "order-42" {
			t.Fatal("unexpected issuance, retry or token")
		}
		return response(401, `{"error":"invalid_token"}`), nil
	})
	for _, v := range []string{"", "Bearer token", "secret\n", "secret:token", "a=b"} {
		if _, err := cp.NewClientWithToken(v, opts); !errors.Is(err, cp.ErrInvalidArgument) {
			t.Errorf("accepted invalid token")
		} else {
			assertRedacted(t, err)
		}
	}
	for i := 1; i <= 2; i++ {
		c := must(cp.NewClientWithToken(tokenName(i), opts))
		token := must(c.AccessToken(t.Context()))
		if token.Value() != tokenName(i) || !token.ExpiresAt.IsZero() || token.Permissions != nil || token.AccountID != "" || token.InstallationID != "" {
			t.Fatal("incorrect token metadata")
		}
		*token = cp.AccessToken{}
		var apiErr *cp.APIError
		if !errors.As(printOne(t.Context(), c), &apiErr) || apiErr.StatusCode != 401 || calls != i {
			t.Fatal("unexpected rejection or replay")
		}
	}
	assertRedacted(t, must(cp.NewClientWithToken("secret", opts)))
}

func TestMalformedIssuedBearerNeverSent(t *testing.T) {
	key, _ := keyPair()
	var resources int
	opts := options(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Path == "/oauth/token":
			return oauth("secret:token", 3600), nil
		case strings.HasSuffix(r.URL.Path, "/access-tokens"):
			return installationToken("a=b", accountID), nil
		default:
			resources++
			return response(200, `{"agents":[],"next_cursor":null}`), nil
		}
	})
	app := must(cp.NewApplication("app", keyID, key, opts))
	for _, c := range []*cp.Client{
		must(cp.NewClient("shop", "secret", nil, opts)),
		must(app.Installation(cp.Installation{ID: installationID})),
	} {
		if _, err := c.ListAgents(t.Context(), cp.ListOptions{}); !errors.Is(err, cp.ErrInvalidResponse) {
			t.Error("accepted a token that cannot be used as a bearer credential")
		} else {
			assertRedacted(t, err)
		}
	}
	if resources != 0 {
		t.Errorf("sent invalid credentials to %d resource requests", resources)
	}
}

func TestTokenContext(t *testing.T) {
	var body string
	c := must(cp.NewClientWithToken("token", options(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1/me" {
			t.Fatal("unexpected token exchange")
		}
		return response(200, body), nil
	})))
	for _, tc := range []struct {
		fields string
		valid  bool
	}{
		{`"authorization_mode":"client_credentials"`, true},
		{`"authorization_mode":"app_installation","installation_id":"` + installationID + `"`, true},
		{`"authorization_mode":"app_installation"`, false},
		{`"authorization_mode":"app_installation","installation_id":"bad"`, false},
		{`"authorization_mode":"client_credentials","installation_id":"` + installationID + `"`, false},
		{`"authorization_mode":"unknown"`, false},
	} {
		body = `{"account_id":"` + accountID + `",` + tc.fields + `}`
		me, err := c.Me(t.Context())
		if tc.valid && (err != nil || me.AccountID != accountID) || !tc.valid && !errors.Is(err, cp.ErrInvalidResponse) {
			t.Errorf("context %s: %v", tc.fields, err)
		}
	}
}
