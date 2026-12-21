package cloudprint_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	cp "github.com/cloudprint-me/cloudprint-go"
)

const (
	jobFields = `"print_job_id":"` + jobID + `","printer_id":"` + printerID + `","document_id":"` + documentID + `","status":"pending"`
	jobJSON   = `{` + jobFields + `,"document_format":"pdf","document_raw_language":null}`
)

func oauth(token string, ttl int) *http.Response {
	return response(200, fmt.Sprintf(`{"token_type":"Bearer","access_token":%q,"scope":"printers:read","expires_in":%d}`, token, ttl))
}

func account(rt roundTrip) *cp.Client {
	return must(cp.NewClient("shop", "secret", nil, options(rt)))
}

func printOne(ctx context.Context, c *cp.Client) error {
	_, err := c.PrintJobs().Create(ctx, cp.PrintRequest{PrinterID: printerID, IdempotencyKey: "order-42"}, documentID)
	return err
}

func TestUnauthorizedReplay(t *testing.T) {
	for _, rejectAgain := range []bool{false, true} {
		var tokens, jobs int
		var payload string
		c := account(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/oauth/token" {
				tokens++
				return oauth(tokenName(tokens), 3600), nil
			}
			jobs++
			body := string(must(io.ReadAll(r.Body)))
			if jobs == 1 {
				payload = body
			}
			if r.GetBody != nil || body == "" || body != payload || r.Header.Get("Authorization") != "Bearer "+tokenName(jobs) || r.Header.Get("Idempotency-Key") != "order-42" {
				t.Fatal("unsafe print replay")
			}
			if jobs == 1 || rejectAgain {
				return response(401, ""), nil
			}
			return response(201, jobJSON), nil
		})
		err := printOne(t.Context(), c)
		if (err != nil) != rejectAgain || jobs != 2 || tokens != 2 {
			t.Fatalf("jobs %d tokens %d error %v", jobs, tokens, err)
		}
		must(c.AccessToken(t.Context()))
		if rejectAgain && tokens != 3 {
			t.Fatal("rejected token remained cached")
		}
	}
}

func tokenName(n int) string { return fmt.Sprintf("token-%d", n) }

func TestConcurrentCallersShareTokenRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var calls atomic.Int32
		c := account(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			<-release
			return oauth("shared", 3600), nil
		})
		for range 2 {
			go func() {
				token, err := c.AccessToken(t.Context())
				if err != nil || token.Value() != "shared" {
					t.Errorf("expected the shared token, got error %v", err)
				}
			}()
		}
		synctest.Wait() // Both callers must be waiting before the exchange can finish.
		close(release)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Errorf("got %d token requests, want one", calls.Load())
		}
	})
}

func TestConcurrentRefreshAndLateUnauthorized(t *testing.T) {
	const workers = 16
	var tokens, stale, success atomic.Int32
	allStale := make(chan struct{})
	refreshed := make(chan struct{})
	c := account(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/oauth/token" {
			return oauth(tokenName(int(tokens.Add(1))), 3600), nil
		}
		if r.Header.Get("Authorization") == "Bearer token-1" {
			n := stale.Add(1)
			if n == workers {
				close(allStale)
			}
			select {
			case <-allStale:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			if n != 1 {
				select {
				case <-refreshed:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			}
			return response(401, ""), nil
		}
		if success.Add(1) == 1 {
			close(refreshed)
		}
		return response(200, `{"printers":[],"next_cursor":null}`), nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			if _, err := c.ListPrinters(ctx, cp.ListOptions{}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if tokens.Load() != 2 || success.Load() != workers {
		t.Errorf("issued %d tokens for %d successes", tokens.Load(), success.Load())
	}
}

func TestRefreshCancellation(t *testing.T) {
	started := make(chan struct{})
	var calls atomic.Int32
	c := account(func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return oauth("second", 3600), nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := c.AccessToken(ctx); done <- err }()
	<-started
	waiter, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if _, err := c.AccessToken(waiter); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiter: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader: %v", err)
	}
	if must(c.AccessToken(t.Context())).Value() != "second" {
		t.Fatal("cancelled refresh poisoned cache")
	}
}

func TestPrivateTokenCache(t *testing.T) {
	pemKey, _ := keyPair()
	n := 0
	opts := options(func(r *http.Request) (*http.Response, error) {
		n++
		if r.URL.Path == "/oauth/token" {
			return oauth(tokenName(n), 3600), nil
		}
		var data struct {
			Permissions []string `json:"permissions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		id := strings.Split(r.URL.Path, "/")[4]
		if data.Permissions == nil {
			data.Permissions = []string{"agents:read"}
		}
		return response(200, fmt.Sprintf(`{"access_token":%q,"token_type":"Bearer","expires_in":3600,"account_id":%q,"installation_id":%q,"permissions":%s}`, tokenName(n), accountID, id, must(json.Marshal(data.Permissions)))), nil
	})
	app := must(cp.NewApplication("app", keyID, pemKey, opts))
	otherOpts := opts
	otherOpts.AudienceOrigin = "https://audience.example.test"
	otherApp := must(cp.NewApplication("app", keyID, pemKey, otherOpts))
	scopes := []cp.Permission{cp.PrintersRead}
	clients := []*cp.Client{
		must(cp.NewClient("client", "first", nil, opts)), must(cp.NewClient("client", "second", nil, opts)),
		must(app.Installation(cp.Installation{ID: installationID, Permissions: scopes})),
		must(app.Installation(cp.Installation{ID: installationID})),
		must(app.Installation(cp.Installation{ID: agentID, Permissions: scopes})),
		must(otherApp.Installation(cp.Installation{ID: installationID, Permissions: scopes})),
	}
	scopes[0] = cp.AgentsRead
	for i, c := range clients {
		token := must(c.AccessToken(t.Context()))
		if token.Value() != tokenName(i+1) {
			t.Fatal("credentials crossed client boundaries")
		}
		if i == 2 && token.Permissions[0] != cp.PrintersRead {
			t.Fatal("input mutation changed permissions")
		}
		token.Permissions[0] = cp.PrintJobsWrite
		again := must(c.AccessToken(t.Context()))
		if again.Value() != token.Value() || again.Permissions[0] == cp.PrintJobsWrite {
			t.Fatal("cache missing or mutable through caller")
		}
	}
	if must(clients[2].AccessToken(t.Context())).Value() != tokenName(3) {
		t.Fatal("another audience replaced the original installation token")
	}
}

func TestRejectMismatchedTokenBeforeResourceAccess(t *testing.T) {
	pemKey, _ := keyPair()
	for _, tc := range []struct{ id, account, permissions string }{
		{agentID, accountID, `["agents:read"]`}, {installationID, agentID, `["agents:read"]`},
		{installationID, accountID, `["printers:read"]`}, {installationID, accountID, `["agents:read","print_jobs:write"]`},
		{installationID, accountID, `[]`},
	} {
		opts := options(func(r *http.Request) (*http.Response, error) {
			if !strings.HasSuffix(r.URL.Path, "/access-tokens") {
				t.Fatal("sent a mismatched token to a resource")
			}
			return response(200, fmt.Sprintf(`{"token_type":"Bearer","access_token":"x","expires_in":60,"installation_id":%q,"account_id":%q,"permissions":%s}`, tc.id, tc.account, tc.permissions)), nil
		})
		app := must(cp.NewApplication("app", keyID, pemKey, opts))
		c := must(app.Installation(cp.Installation{ID: installationID, AccountID: accountID, Permissions: []cp.Permission{cp.AgentsRead}}))
		if _, err := c.ListAgents(t.Context(), cp.ListOptions{}); !errors.Is(err, cp.ErrInvalidResponse) {
			t.Error(err)
		}
	}
}

func installationToken(token, account string) *http.Response {
	return response(200, fmt.Sprintf(`{"access_token":%q,"token_type":"Bearer","expires_in":3600,"account_id":%q,"installation_id":%q,"permissions":["agents:read"]}`, token, account, installationID))
}

func TestInstallationPinsAccountAcrossRefresh(t *testing.T) {
	key, _ := keyPair()
	var tokens, calls int
	opts := options(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/access-tokens") {
			tokens++
			if tokens == 2 {
				return installationToken("wrong-account", agentID), nil
			}
			return installationToken(tokenName(tokens), accountID), nil
		}
		calls++
		if calls == 1 {
			return response(401, ""), nil
		}
		if r.Header.Get("Authorization") != "Bearer token-3" {
			t.Fatal("sent a rejected token to the resource")
		}
		return response(200, `{"agents":[],"next_cursor":null}`), nil
	})
	app := must(cp.NewApplication("app", keyID, key, opts))
	client := must(app.Installation(cp.Installation{ID: installationID}))
	_, err := client.ListAgents(t.Context(), cp.ListOptions{})
	if !errors.Is(err, cp.ErrInvalidResponse) || calls != 1 || tokens != 2 {
		t.Fatalf("cross-account refresh: calls=%d tokens=%d err=%v", calls, tokens, err)
	}
	if _, err := client.ListAgents(t.Context(), cp.ListOptions{}); err != nil || calls != 2 || tokens != 3 {
		t.Fatalf("recovery: calls=%d tokens=%d err=%v", calls, tokens, err)
	}
}

func TestMeRejectsMismatchedIdentity(t *testing.T) {
	key, _ := keyPair()
	var identity cp.AccountContext
	rt := func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/oauth/token":
			return oauth("account", 3600), nil
		case "/api/v1/me":
			return response(200, string(must(json.Marshal(identity)))), nil
		default:
			return installationToken("installation", accountID), nil
		}
	}
	app := must(cp.NewApplication("app", keyID, key, options(rt)))
	installed := must(app.Installation(cp.Installation{ID: installationID}))
	direct := account(rt)
	for _, tc := range []struct {
		client  *cp.Client
		account string
		mode    string
		id      *string
	}{
		{installed, agentID, "app_installation", new(installationID)},
		{installed, accountID, "app_installation", new(agentID)},
		{installed, accountID, "app_installation", nil},
		{installed, accountID, "client_credentials", new(installationID)},
		{direct, accountID, "client_credentials", new(installationID)},
		{direct, accountID, "app_installation", nil},
	} {
		identity = cp.AccountContext{AccountID: tc.account, AuthorizationMode: tc.mode, InstallationID: tc.id}
		if result, err := tc.client.Me(t.Context()); !errors.Is(err, cp.ErrInvalidResponse) || result != nil {
			t.Errorf("accepted mismatched identity %+v, err=%v", identity, err)
		}
	}
	identity = cp.AccountContext{AccountID: accountID, AuthorizationMode: "app_installation", InstallationID: new(installationID)}
	if got := must(installed.Me(t.Context())); got.AccountID != accountID {
		t.Fatal("wrong installation account")
	}
}

func TestShortLivedAndInvalidOAuthTokens(t *testing.T) {
	calls := 0
	c := account(func(*http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			return oauth("old", 15), nil
		case 2:
			return oauth("bad\nvalue", 3600), nil
		default:
			return response(401, `{"error":"invalid_client","error_description":"secret"}`), nil
		}
	})
	must(c.AccessToken(t.Context()))
	if _, err := c.AccessToken(t.Context()); !errors.Is(err, cp.ErrInvalidResponse) {
		t.Fatal("near expiry or malformed token reused")
	}
	_, err := c.AccessToken(t.Context())
	var e *cp.APIError
	if !errors.As(err, &e) || e.Code != "invalid_client" || calls != 3 {
		t.Fatal("wrong OAuth error or automatic retry")
	}
}

type trackedBody struct {
	io.Reader
	closed   bool
	closeErr error
}

func (b *trackedBody) Close() error { b.closed = true; return b.closeErr }

func TestCloseErrorPreservesPrintResult(t *testing.T) {
	closeErr := errors.New("secret " + link)
	rejected := &trackedBody{Reader: strings.NewReader(""), closeErr: closeErr}
	accepted := &trackedBody{Reader: strings.NewReader(jobJSON), closeErr: closeErr}
	var calls int
	c := account(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/oauth/token" {
			return oauth("token", 3600), nil
		}
		calls++
		if calls == 1 {
			return &http.Response{StatusCode: http.StatusUnauthorized, Body: rejected}, nil
		}
		return &http.Response{StatusCode: http.StatusCreated, Body: accepted}, nil
	})
	job, err := c.PrintJobs().Create(t.Context(), cp.PrintRequest{PrinterID: printerID}, documentID)
	if err != nil || calls != 2 || job == nil || job.ID != jobID {
		t.Fatalf("lost confirmed print after 401: calls=%d err=%v", calls, err)
	}
	if !rejected.closed || !accepted.closed {
		t.Fatal("response left open")
	}
}

func TestAPIErrorDiagnostics(t *testing.T) {
	for _, status := range []int{409, 422, 429, 500, 503} {
		calls := 0
		b := &trackedBody{Reader: strings.NewReader(`{"error_code":"partner.idempotency.conflict","message":"secret","details":{"link":"` + link + `"}}`)}
		c := account(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/oauth/token" {
				return oauth("secret", 3600), nil
			}
			calls++
			resp := response(status, "")
			resp.Body = b
			resp.Header.Set("X-Request-ID", "request.42")
			resp.Header.Set("Retry-After", "0")
			return resp, nil
		})
		err := printOne(t.Context(), c)
		var e *cp.APIError
		if !errors.As(err, &e) || e.Code != "partner.idempotency.conflict" || e.RequestID != "request.42" || e.StatusCode != status || e.RetryAfter == nil || *e.RetryAfter != 0 || calls != 1 || !b.closed {
			t.Errorf("unexpected HTTP %d handling: %#v", status, e)
		}
		assertRedacted(t, err)
	}
}

func assertRedacted(t *testing.T, v any) {
	t.Helper()
	diagnostic := fmt.Sprintf("%v %+v %#v", v, v, v) + string(must(json.Marshal(v)))
	if strings.Contains(diagnostic, "secret") || strings.Contains(diagnostic, "private-test-value") || strings.Contains(diagnostic, "connect.example.test") {
		t.Error("diagnostics exposed sensitive data")
	}
}

func TestNoRetryOnUncertainOutcome(t *testing.T) {
	for _, cause := range []error{io.ErrUnexpectedEOF, errors.New("secret " + link), &cp.APIError{StatusCode: 401}} {
		calls := 0
		c := account(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/oauth/token" {
				return oauth("secret", 3600), nil
			}
			calls++
			if r.GetBody != nil {
				t.Fatal("transport could replay the print")
			}
			return nil, cause
		})
		err := printOne(t.Context(), c)
		if !errors.Is(err, cp.ErrTransport) || !errors.Is(err, cause) || calls != 1 {
			t.Errorf("ambiguous response triggered %d print submissions, error %v", calls, err)
		}
		assertRedacted(t, err)
	}
}

func TestInterruptedPrintResponseIsNotReplayed(t *testing.T) {
	body := &trackedBody{Reader: io.MultiReader(strings.NewReader(`{"print_job_id":"`), iotest.ErrReader(io.ErrUnexpectedEOF))}
	calls := 0
	c := account(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/oauth/token" {
			return oauth("secret", 3600), nil
		}
		calls++
		resp := response(http.StatusCreated, "")
		resp.Body = body
		return resp, nil
	})
	_, err := c.PrintJobs().Create(t.Context(), cp.PrintRequest{PrinterID: printerID}, documentID)
	if !errors.Is(err, cp.ErrTransport) || !errors.Is(err, io.ErrUnexpectedEOF) || calls != 1 || !body.closed {
		t.Fatalf("partial success response: calls=%d closed=%v err=%v", calls, body.closed, err)
	}
}

func TestNoRedirectOrClientMutation(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		var calls int
		opts := options(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Host != "api.example.test" {
				t.Fatal("redirect followed")
			}
			resp := response(status, "")
			resp.Header.Set("Location", "https://elsewhere.test/secret")
			resp.Header.Set("Retry-After", time.Now().UTC().Add(time.Minute).Format(http.TimeFormat))
			return resp, nil
		})
		original := opts.HTTPClient
		original.Timeout = time.Minute
		c := must(cp.NewClient("shop", "secret", nil, opts))
		_, err := c.AccessToken(t.Context())
		var e *cp.APIError
		if !errors.As(err, &e) || e.StatusCode != status || e.RetryAfter == nil || *e.RetryAfter <= 0 || calls != 1 || original.CheckRedirect != nil || original.Timeout != time.Minute {
			t.Errorf("redirect handling: %v", err)
		}
		assertRedacted(t, err)
	}
}

func TestInvalidResponses(t *testing.T) {
	for _, body := range []string{"null", "{", `{"printers":[]}`, `{"printers":[],"next_cursor":""}`, `{"printers":null,"next_cursor":null}`, `{"printers":[null],"next_cursor":null}`, `{"printers":[],"next_cursor":"current"}`, `{"printers":[],"next_cursor":null}{}`} {
		c := account(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/oauth/token" {
				return oauth("token", 3600), nil
			}
			return response(200, body), nil
		})
		if _, err := c.ListPrinters(t.Context(), cp.ListOptions{Cursor: "current"}); !errors.Is(err, cp.ErrInvalidResponse) {
			t.Errorf("accepted malformed page %q", body)
		}
	}
}

func TestCallbacksAndAuthorization(t *testing.T) {
	key, _ := keyPair()
	app := must(cp.NewApplication("app", keyID, key, cp.Options{}))
	for _, uri := range []string{callbackURI + "?id=a%2Bb", "http://localhost:3000/ok", "http://[::1]:3000/ok", "http://127.0.0.1/ok"} {
		u := must(url.Parse(must(app.AuthorizationURL(uri, "one+two", []cp.Permission{cp.PrintersRead, cp.AgentsRead}))))
		q := u.Query()
		if u.Host != "my.cloudprint.me" || u.Path != "/app/installations/new" || q.Get("client_id") != "app" || q.Get("redirect_uri") != uri || q.Get("state") != "one+two" || q.Get("permissions") != "agents:read printers:read" {
			t.Error("consent URL")
		}
	}
	for _, uri := range []string{"http://example.test", "https://*.test", "https://user@example.test", callbackURI + "#x", callbackURI + "?state=x"} {
		if _, err := app.AuthorizationURL(uri, "state", []cp.Permission{cp.AgentsRead}); !errors.Is(err, cp.ErrInvalidArgument) {
			t.Error("invalid redirect")
		}
	}
	for _, action := range []string{"installed", "permissions_updated"} {
		q := url.Values{"setup_action": {action}, "state": {"state"}, "installation_id": {strings.ToUpper(installationID)}}
		if must(cp.InstallationCallback(q, "state")) != installationID {
			t.Error("callback ID")
		}
	}
	if must(cp.InstallationCallback(url.Values{"setup_action": {"cancelled"}, "state": {"state"}}, "state")) != "" {
		t.Error("cancelled")
	}
	if must(cp.OnboardingCallback(url.Values{"result": {"ready"}, "state": {"state"}, "agent_id": {agentID}}, "state")) != agentID {
		t.Error("onboarded")
	}
	if must(cp.OnboardingCallback(url.Values{"result": {"expired"}, "state": {"state"}}, "state")) != "" {
		t.Error("expired")
	}
	for _, raw := range []string{"state=&result=expired", "state=state&state=state&result=expired", "state=state&result=other", "state=state&result=ready&agent_id=bad", "state=state&result=ready&agent_id=" + agentID + "&agent_id=" + agentID, "state=state&result=expired&result=ready", "state=other&result=expired"} {
		if _, err := cp.OnboardingCallback(must(url.ParseQuery(raw)), "state"); !errors.Is(err, cp.ErrInvalidArgument) {
			t.Error("accepted invalid callback")
		}
	}
}

func TestSensitiveValues(t *testing.T) {
	c := account(func(r *http.Request) (*http.Response, error) { return oauth("secret", 3600), nil })
	assertRedacted(t, must(c.AccessToken(t.Context())))
	var issued cp.IssuedInvitation
	if err := json.Unmarshal([]byte(`{"agent_onboarding_url":"`+link+`"}`), &issued); err != nil {
		t.Fatal(err)
	}
	assertRedacted(t, issued)
	assertRedacted(t, cp.ManagedAccount{OnboardingURL: &issued.OnboardingURL})
	if issued.OnboardingURL.Value() != link {
		t.Fatal("link changed")
	}
	if _, err := c.PrintJobs().FromFile(t.Context(), cp.PrintRequest{PrinterID: printerID}, "/missing/secret", ""); !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	} else {
		assertRedacted(t, err)
	}
}

func TestExpiredTokenNeverUsed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sent := false
		c := account(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/oauth/token" {
				time.Sleep(2 * time.Second)
				return oauth("expired", 1), nil
			}
			sent = true
			return response(201, jobJSON), nil
		})
		if err := printOne(t.Context(), c); !errors.Is(err, cp.ErrInvalidResponse) || sent {
			t.Errorf("expired token reached print API: sent=%v, err=%v", sent, err)
		}
	})
}
