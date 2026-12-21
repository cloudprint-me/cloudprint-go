package cloudprint_test

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"testing"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func TestInvalidInputNeverSent(t *testing.T) {
	ctx := t.Context()
	noHTTP := roundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("sent invalid request")
		return nil, nil
	})
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, cp.ErrInvalidArgument) {
			t.Errorf("want ErrInvalidArgument, got %v", err)
		}
	}
	key, _ := keyPair()
	for _, base := range []string{"http://api.example.test", "https://api.example.test/path", "https://user@api.example.test", "https://api.example.test?key=test", "https://api.example.test#fragment", "https://*.example.test", "https://api.example.test:", "https://api.example.test:0", "https://api.example.test:65536"} {
		_, err := cp.NewDownloads(cp.Options{APIBaseURL: base})
		check(err)
		_, err = cp.NewClientWithToken("secret", cp.Options{APIBaseURL: base})
		check(err)
		opts := options(noHTTP)
		opts.AudienceOrigin = base
		_, err = cp.NewApplication("app", keyID, key, opts)
		check(err)
	}
	_, err := cp.NewApplication("app", keyID, []byte("secret"), options(noHTTP))
	check(err)
	for _, p := range [][]cp.Permission{{}, {cp.AgentsRead, cp.AgentsRead}, {"unknown"}} {
		_, err := cp.NewClient("id", "secret", p, options(noHTTP))
		check(err)
	}
	c := account(noHTTP)
	_, err = c.AccessToken(cp.WithRequestID(ctx, "token\n"))
	check(err)
	for _, o := range []cp.PrintOptions{
		{Copies: 100}, {Copies: -1}, {DPI: new(71)}, {MediaWidthMM: new(58.0)}, {OffsetXMM: math.NaN()}, {MarginLeftMM: -1}, {ColorMode: "wrong"}, {ScaleMode: "wrong"}, {Intent: "wrong"}, {Orientation: "wrong"}, {DuplexMode: "wrong"},
	} {
		_, err := c.PrintJobs().Create(ctx, cp.PrintRequest{PrinterID: printerID, Options: o}, documentID)
		check(err)
	}
	for _, key := range []string{"not valid", "key\r\n", strings.Repeat("x", 129)} {
		_, err := c.PrintJobs().Create(ctx, cp.PrintRequest{PrinterID: printerID, IdempotencyKey: key}, documentID)
		check(err)
	}
	_, err = c.PrintJobs().FromBase64(ctx, cp.PrintRequest{PrinterID: printerID}, "%%%", cp.DocumentOptions{})
	check(err)
	_, err = c.PrintJobs().FromURL(ctx, cp.PrintRequest{PrinterID: printerID}, "http://example.test/a", cp.DocumentOptions{})
	check(err)
	_, err = c.Upload(ctx, strings.NewReader("text"), cp.DocumentOptions{Filename: "label", Language: "invalid"})
	check(err)
	_, err = c.ListPrinters(ctx, cp.ListOptions{Limit: 101})
	check(err)
	downloads := must(cp.NewDownloads(options(noHTTP)))
	for _, name := range []string{"..", "../installer", "a\\b", "a\n", "%2fother"} {
		_, err := downloads.Download(ctx, name)
		check(err)
	}
	_, err = cp.NewApplication("app", "wrong", key, options(noHTTP))
	check(err)
	app := must(cp.NewApplication("app", keyID, key, options(noHTTP)))
	_, err = app.Installation(cp.Installation{ID: "../installation"})
	check(err)
	_, err = app.Installation(cp.Installation{ID: "00000000-0000-0000-0000-000000000000"})
	check(err)
	_, err = app.Usage(ctx, "2026-13")
	check(err)
	accounts := app.ManagedAccounts()
	_, err = accounts.List(ctx, cp.AccountListOptions{ExternalCustomerID: "A", Cursor: relationshipID})
	check(err)
	_, err = accounts.Get(ctx, "../test")
	check(err)
	check(accounts.RevokeAgent(ctx, relationshipID, "."))
	invitations := accounts.Invitations(relationshipID)
	check(invitations.Revoke(ctx, ".."))
	for _, o := range []cp.Onboarding{
		{ReturnURI: callbackURI, State: ""}, {ReturnURI: callbackURI, State: "x\n"}, {ReturnURI: callbackURI, State: strings.Repeat("я", 257)},
		{ReturnURI: callbackURI + "?result=expired", State: "x"}, {ReturnURI: callbackURI + "?state%5B%5D=x", State: "x"},
		{ReturnURI: callbackURI + "?agent.id=x", State: "x"},
	} {
		_, err := invitations.Create(ctx, cp.CreateInvitationRequest{Onboarding: o, IdempotencyKey: "key"})
		check(err)
	}
}

func TestReadyToPrintAndTerminalStates(t *testing.T) {
	for _, s := range []cp.PrintJobStatus{cp.JobPrinted, cp.JobFailed, cp.JobCancelled} {
		if !s.Terminal() {
			t.Errorf("%s is terminal", s)
		}
	}
	for _, s := range []cp.PrintJobStatus{cp.JobPending, cp.JobReserved, cp.JobPrinting, "future"} {
		if s.Terminal() {
			t.Errorf("%s should not stop polling", s)
		}
	}
	m := cp.ManagedAccount{Status: cp.AccountActive, OnboardingStatus: cp.OnboardingReady, Health: &cp.AccountHealth{OnlineAgentCount: 1}}
	if m.ReadyToPrint() {
		t.Fatal("connected computer without printers")
	}
	m.Health.OnlinePrinterCount = 1
	if !m.ReadyToPrint() {
		t.Fatal("active account with online devices")
	}
	m.Status = cp.AccountSuspended
	if m.ReadyToPrint() {
		t.Fatal("suspended account")
	}
}

func TestManagedRetryIsExplicit(t *testing.T) {
	key, _ := keyPair()
	var calls int
	var prevAssertion string
	rt := func(r *http.Request) (*http.Response, error) {
		calls++
		auth := r.Header.Get("Authorization")
		if auth == prevAssertion || r.Header.Get("Idempotency-Key") != "provision-42" {
			t.Fatal("wrong assertion or key")
		}
		prevAssertion = auth
		if calls == 1 {
			return response(401, ""), nil
		}
		return response(200, `{"relationship_id":"`+relationshipID+`","cloudprint_account_id":"`+accountID+`","installation_id":"`+installationID+`","external_customer_id":"customer","status":"active","agent_onboarding_url":"`+link+`"}`), nil
	}
	accounts := must(cp.NewApplication("app", keyID, key, options(rt))).ManagedAccounts()
	req := cp.CreateAccountRequest{ExternalCustomerID: "customer", Name: "Shop", Onboarding: cp.Onboarding{ReturnURI: callbackURI, State: "attempt"}, IdempotencyKey: "provision-42"}
	ctx := t.Context()
	if _, err := accounts.Create(ctx, req); err == nil || calls != 1 {
		t.Fatal("management request retried automatically")
	}
	if must(accounts.Create(ctx, req)).OnboardingURL.Value() != link || calls != 2 {
		t.Fatal("explicit replay failed")
	}
}

func TestDocumentMetadata(t *testing.T) {
	ctx := t.Context()
	req := cp.PrintRequest{PrinterID: printerID}
	const url = "https://files.example.test/invoice.pdf"
	for _, tc := range []struct {
		name, source string
		valid        bool
	}{
		{"100%.pdf", url, true},
		{strings.Repeat("я", 125) + "a.pdf", "https://files.example.test:443/invoice.pdf", true},
		{strings.Repeat("я", 126) + ".pdf", url, false},
		{"invoice.pdf", "https://files.example.test:8443/invoice.pdf", false},
	} {
		calls := 0
		c := account(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Path == "/oauth/token" {
				return oauth("token", 3600), nil
			}
			return response(201, jobJSON), nil
		})
		_, err := c.PrintJobs().FromURL(ctx, req, tc.source, cp.DocumentOptions{Filename: tc.name})
		if tc.valid && err != nil {
			t.Errorf("valid document rejected (%d bytes): %v", len(tc.name), err)
		}
		if !tc.valid && (!errors.Is(err, cp.ErrInvalidArgument) || calls != 0) {
			t.Errorf("invalid document triggered %d requests (%d bytes, %s)", calls, len(tc.name), tc.source)
		}
	}
}

func TestExternalCustomerIDPreservesUnicode(t *testing.T) {
	key, _ := keyPair()
	const customer = "shop\u00a042\u00a0"
	app := must(cp.NewApplication("app", keyID, key, options(func(r *http.Request) (*http.Response, error) {
		body := `{"relationship_id":"` + relationshipID + `","cloudprint_account_id":"` + accountID + `","external_customer_id":"` + customer + `","status":"active","health":{}}`
		if r.Method == http.MethodGet {
			if r.URL.Query().Get("external_customer_id") != customer {
				t.Error("changed customer ID")
			}
			return response(200, `{"data":[`+body+`],"next_cursor":null}`), nil
		}
		return response(201, body), nil
	})))
	accounts := app.ManagedAccounts()
	ctx := t.Context()
	if _, err := accounts.Create(ctx, cp.CreateAccountRequest{ExternalCustomerID: customer, Name: "Shop", Onboarding: cp.Onboarding{ReturnURI: callbackURI, State: "attempt"}, IdempotencyKey: "key"}); err != nil {
		t.Errorf("create: %v", err)
	}
	if _, err := accounts.List(ctx, cp.AccountListOptions{ExternalCustomerID: customer}); err != nil {
		t.Errorf("lookup: %v", err)
	}
}

func TestWrappedBase64Document(t *testing.T) {
	c := account(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/oauth/token" {
			return oauth("token", 3600), nil
		}
		var data struct {
			Base64 string `json:"document_base64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		if data.Base64 != "XlhBXlha" {
			t.Error("wrong label bytes")
		}
		return response(201, `{`+jobFields+`,"document_format":"raw","document_raw_language":"zpl"}`), nil
	})
	req := cp.PrintRequest{PrinterID: printerID}
	doc := cp.DocumentOptions{Language: cp.ZPL, Filename: "label.zpl"}
	if _, err := c.PrintJobs().FromBase64(t.Context(), req, "XlhB\r\nXlha\n", doc); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PrintJobs().FromBase64(t.Context(), req, "\r\n", doc); !errors.Is(err, cp.ErrInvalidArgument) {
		t.Fatal("empty document accepted")
	}
}
