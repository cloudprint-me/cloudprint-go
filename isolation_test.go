package cloudprint_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func TestPrintResponseMustMatchRequest(t *testing.T) {
	for _, field := range []string{"printer", "document", "job", "missing ID"} {
		t.Run(field, func(t *testing.T) {
			calls := 0
			c := must(cp.NewClientWithToken("secret", options(func(*http.Request) (*http.Response, error) {
				calls++
				body := jobJSON
				switch field {
				case "printer":
					body = strings.Replace(body, printerID, agentID, 1)
				case "document":
					body = strings.Replace(body, documentID, agentID, 1)
				case "job":
					body = strings.Replace(body, jobID, agentID, 1)
				case "missing ID":
					body = strings.Replace(body, jobID, "", 1)
				}
				return response(200, body), nil
			})))
			var job *cp.PrintJob
			var err error
			if field == "job" {
				job, err = c.PrintJobs().Get(t.Context(), jobID)
			} else {
				job, err = c.PrintJobs().Create(t.Context(), cp.PrintRequest{PrinterID: printerID, IdempotencyKey: "invoice-42"}, documentID)
			}
			if !errors.Is(err, cp.ErrInvalidResponse) || job != nil || calls != 1 {
				t.Errorf("accepted mismatched job or retried: calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestDocumentResponseMatchesSubmission(t *testing.T) {
	for _, tc := range []struct {
		name     string
		language cp.RawLanguage
		metadata string
	}{
		{"PDF reported as RAW", "", `"document_format":"raw","document_raw_language":"zpl"`},
		{"PDF with RAW language", "", `"document_format":"pdf","document_raw_language":"zpl"`},
		{"RAW reported as PDF", cp.ZPL, `"document_format":"pdf","document_raw_language":null`},
		{"wrong RAW language", cp.ZPL, `"document_format":"raw","document_raw_language":"tspl"`},
		{"missing RAW language", cp.ZPL, `"document_format":"raw","document_raw_language":null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			c := must(cp.NewClientWithToken("token", options(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Path == "/api/v1/documents" {
					return response(201, `{"document_id":"`+documentID+`","size_bytes":10,`+tc.metadata+`}`), nil
				}
				return response(201, `{`+jobFields+`,`+tc.metadata+`}`), nil
			})))
			opts := cp.DocumentOptions{Filename: "file", Language: tc.language}
			if doc, err := c.Upload(t.Context(), strings.NewReader("document"), opts); doc != nil || !errors.Is(err, cp.ErrInvalidResponse) {
				t.Error("returned an incompatible document for printing")
			}
			job, err := c.PrintJobs().FromURL(t.Context(), cp.PrintRequest{PrinterID: printerID}, "https://files.example.test/file", opts)
			if job != nil || !errors.Is(err, cp.ErrInvalidResponse) || calls != 2 {
				t.Errorf("accepted incompatible job or replayed a write: calls=%d, err=%v", calls, err)
			}
		})
	}
}

func TestManagedResponseIsolation(t *testing.T) {
	ctx := t.Context()
	pem, _ := keyPair()
	var body string
	app := must(cp.NewApplication("app", keyID, pem, options(func(*http.Request) (*http.Response, error) { return response(200, body), nil })))
	accounts := app.ManagedAccounts()
	const other = `{"relationship_id":"` + agentID + `","cloudprint_account_id":"` + accountID + `","status":"active","external_customer_id":"other","health":{}}`
	body = other
	if account, err := accounts.Get(ctx, relationshipID); account != nil || !errors.Is(err, cp.ErrInvalidResponse) {
		t.Error("wrong relationship returned")
	}
	req := cp.CreateAccountRequest{Name: "Shop", ExternalCustomerID: "shop", IdempotencyKey: "shop-1", Onboarding: cp.Onboarding{ReturnURI: callbackURI, State: "one-use"}}
	if account, err := accounts.Create(ctx, req); account != nil || !errors.Is(err, cp.ErrInvalidResponse) {
		t.Error("wrong customer provisioned")
	}
	shop := strings.Replace(other, "other", "shop", 1)
	second := strings.NewReplacer(agentID, relationshipID, accountID, printerID).Replace(shop)
	for _, page := range []string{
		`{"data":[` + other + `],"next_cursor":null}`,
		`{"data":[` + shop + `,` + second + `],"next_cursor":null}`,
		`{"data":[],"next_cursor":"` + relationshipID + `"}`,
		`{"data":null,"next_cursor":null}`,
	} {
		body = page
		if result, err := accounts.List(ctx, cp.AccountListOptions{ExternalCustomerID: "shop"}); result != nil || !errors.Is(err, cp.ErrInvalidResponse) {
			t.Error("accepted incompatible exact lookup")
		}
	}
	body = `{"agent_enrollment_id":"` + agentID + `","status":"claimed","agent_id":"` + agentID + `"}`
	if invite, err := accounts.Invitations(relationshipID).Get(ctx, enrollmentID); invite != nil || !errors.Is(err, cp.ErrInvalidResponse) {
		t.Error("accepted a different enrollment")
	}
	body = `{"period":"2026-03","starts_at":"2026-03-01T00:00:00Z","ends_at":"2026-04-01T00:00:00Z"}`
	if usage, err := app.Usage(ctx, "2026-04"); usage != nil || !errors.Is(err, cp.ErrInvalidResponse) {
		t.Error("accepted usage for another month")
	}
}

func TestInvitationTrustBoundary(t *testing.T) {
	pem, _ := keyPair()
	var raw string
	calls := 0
	app := must(cp.NewApplication("app", keyID, pem, options(func(*http.Request) (*http.Response, error) {
		calls++
		return response(201, fmt.Sprintf(`{"agent_enrollment_id":%q,"status":"pending","expires_at":"2030-01-01T00:00:00Z","agent_onboarding_url":%s}`, enrollmentID, raw)), nil
	})))
	invites := app.ManagedAccounts().Invitations(relationshipID)
	req := cp.CreateInvitationRequest{Onboarding: cp.Onboarding{ReturnURI: callbackURI, State: "secret"}, IdempotencyKey: "invite-shop"}
	// State is required on the JSON wire, but must be absent from log output.
	if strings.Contains(fmt.Sprintf("%v %+v %#v", req, req, req), req.Onboarding.State) {
		t.Fatal("invitation diagnostics exposed the onboarding state")
	}
	withUser := func(user *url.Userinfo) string {
		u := url.URL{Scheme: "https", User: user, Host: "connect.example.test", Path: "/", Fragment: "secret"}
		return fmt.Sprintf("%q", u.String())
	}
	invalid := []string{
		`{"url":"secret"}`,
		`"http://connect.example.test/#secret"`,
		`"https://connect.example.test/"`,
		withUser(url.User("user")),
		withUser(url.UserPassword("user", req.Onboarding.State)),
	}
	for _, value := range invalid {
		raw = value
		invite, err := invites.Create(t.Context(), req)
		if !errors.Is(err, cp.ErrInvalidResponse) || invite != nil {
			t.Fatal("untrusted invitation accepted")
		}
		assertRedacted(t, err)
	}
	if calls != len(invalid) {
		t.Error("replayed invitation creation")
	}
}

func TestConsentValidationBeforeRedirect(t *testing.T) {
	key, _ := keyPair()
	app := must(cp.NewApplication("app", keyID, key, cp.Options{
		AccountBaseURL: "https://accounts.example.test/",
		AudienceOrigin: "https://audience.example.test",
	}))
	grants := []cp.Permission{cp.PrintersRead}
	for _, tc := range []struct {
		uri, state  string
		permissions []cp.Permission
	}{
		{callbackURI, " secret", grants},
		{callbackURI, strings.Repeat("x", 1025), grants},
		{callbackURI, "secret", nil},
		{callbackURI, "secret", []cp.Permission{cp.PrintersRead, cp.PrintersRead}},
		{callbackURI + "?id=%zz", "secret", grants},
	} {
		target, err := app.AuthorizationURL(tc.uri, tc.state, tc.permissions)
		if target != "" || !errors.Is(err, cp.ErrInvalidArgument) {
			t.Fatal("invalid consent parameters accepted")
		}
		assertRedacted(t, err)
	}
	if !strings.HasPrefix(must(app.AuthorizationURL(callbackURI, "state", grants)), "https://accounts.example.test/app/installations/new?") {
		t.Error("wrong consent origin")
	}
	if _, err := app.Installation(cp.Installation{ID: installationID, Permissions: []cp.Permission{"unknown"}}); !errors.Is(err, cp.ErrInvalidArgument) {
		t.Error("invalid permissions accepted")
	}
}
