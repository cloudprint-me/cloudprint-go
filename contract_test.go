package cloudprint_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"iter"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	cp "github.com/cloudprint-me/cloudprint-go"
	"github.com/golang-jwt/jwt/v5"
)

const (
	keyID          = "0198b5c4-5ca1-7000-8000-000000000009"
	origin         = "https://api.example.test"
	canonicalAPI   = "https://public-api.cloudprint.me"
	callbackURI    = "https://shop.example.test/callback"
	printerID      = "0198b5c4-5ca1-7000-8000-000000000001"
	documentID     = "0198b5c4-5ca1-7000-8000-000000000002"
	jobID          = "0198b5c4-5ca1-7000-8000-000000000003"
	accountID      = "0198b5c4-5ca1-7000-8000-000000000004"
	installationID = "0198b5c4-5ca1-7000-8000-000000000005"
	relationshipID = "0198b5c4-5ca1-7000-8000-000000000006"
	enrollmentID   = "0198b5c4-5ca1-7000-8000-000000000007"
	agentID        = "0198b5c4-5ca1-7000-8000-000000000008"
	link           = "https://connect.example.test/setup#token=private-test-value"
	filename       = "CloudPrint Setup.exe"
	accountScope   = "agents:read documents:write print_jobs:read print_jobs:write printers:read"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (rt roundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer mustCleanup(r.Body.Close)
	}
	return rt(r)
}

func options(rt roundTrip) cp.Options {
	return cp.Options{APIBaseURL: origin, HTTPClient: &http.Client{Transport: rt}}
}

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func mustCleanup(cleanup func() error) {
	if err := cleanup(); err != nil {
		panic(err)
	}
}

func keyPair() ([]byte, *rsa.PublicKey) {
	key := must(rsa.GenerateKey(rand.Reader, 2048))
	data := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: must(x509.MarshalPKCS8PrivateKey(key))})
	return data, &key.PublicKey
}

type schema struct {
	Ref        string `json:"$ref"`
	Type       any
	Format     string
	Enum       []string
	Items      *schema
	Required   []string
	Properties map[string]schema
	AllOf      []schema
}
type content struct {
	Content map[string]struct{ Schema schema }
}
type operation struct {
	OperationID    string
	RequiredScopes []string `json:"x-required-scopes"`
	Parameters     []struct {
		Name, In string
		Schema   schema
	}
	Security    []map[string][]string
	RequestBody content
	Responses   map[string]content
}
type spec struct {
	Paths      map[string]map[string]operation
	Components struct{ Schemas map[string]schema }
}

func (s spec) resolve(node schema) schema {
	if node.Ref != "" {
		return s.Components.Schemas[strings.TrimPrefix(node.Ref, "#/components/schemas/")]
	}
	return node
}

// Build a non-empty response recursively from the operation's response schema,
// exercising nested objects, allOf, arrays, nullable fields and timestamps.
func (s spec) sample(node schema, name string) any {
	node = s.resolve(node)
	if len(node.AllOf) > 0 {
		v := map[string]any{}
		for _, part := range node.AllOf {
			maps.Copy(v, s.sample(part, "").(map[string]any))
		}
		return v
	}
	if node.Properties != nil {
		obj := map[string]any{}
		for k, prop := range node.Properties {
			obj[k] = s.sample(prop, k)
		}
		return obj
	}
	if node.Items != nil {
		return []any{s.sample(*node.Items, "")}
	}
	if v, ok := map[string]any{
		"agent_id": agentID, "agent_enrollment_id": enrollmentID, "printer_id": printerID, "document_id": documentID,
		"account_id": accountID, "cloudprint_account_id": accountID, "print_job_id": jobID, "relationship_id": relationshipID,
		"installation_id": installationID, "external_customer_id": "customer+42", "access_token": "issued", "token_type": "Bearer",
		"expires_in": 3600, "scope": accountScope, "agent_onboarding_url": link, "period": "2026-10", "filename": filename,
		"next_cursor": "next", "sha256": strings.Repeat("a", 64), "document_raw_language": nil, "completed_at": nil,
	}[name]; ok {
		return v
	}
	if len(node.Enum) > 0 {
		return node.Enum[0]
	}
	if node.Format == "date-time" {
		return "2026-10-01T10:00:00+03:00"
	}
	if node.Format == "uuid" {
		return accountID
	}
	typ := node.Type
	if types, ok := typ.([]any); ok {
		typ = types[0]
	}
	switch typ {
	case "integer", "number":
		return 1
	case "boolean":
		return true
	}
	return "sample"
}

func (s spec) checkFields(t *testing.T, node schema, data map[string]any) {
	t.Helper()
	node = s.resolve(node)
	for _, key := range node.Required {
		if _, ok := data[key]; !ok {
			t.Errorf("missing required field %s", key)
		}
	}
	for key, val := range data {
		prop, ok := node.Properties[key]
		if !ok {
			t.Errorf("undocumented request field %s", key)
			continue
		}
		if obj, ok := val.(map[string]any); ok {
			s.checkFields(t, prop, obj)
		}
		if len(prop.Enum) > 0 && !slices.Contains(prop.Enum, fmt.Sprint(val)) {
			t.Errorf("unexpected enum for %s", key)
		}
	}
}

func (s spec) checkBody(t *testing.T, r *http.Request, op operation) {
	t.Helper()
	if len(op.RequestBody.Content) == 0 {
		if r.Body != nil {
			t.Errorf("%s unexpected body", op.OperationID)
		}
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	entry, ok := op.RequestBody.Content[media]
	if err != nil || !ok {
		t.Fatalf("%s unexpected content type %q", op.OperationID, media)
	}
	data := map[string]any{}
	switch media {
	case "application/x-www-form-urlencoded":
		form := must(url.ParseQuery(string(must(io.ReadAll(r.Body)))))
		for key := range form {
			data[key] = form.Get(key)
		}
		if form.Get("client_secret") != "a +&=" || form.Get("client_id") != "shop" || form.Get("scope") != accountScope {
			t.Fatal("incorrect OAuth form")
		}
	case "multipart/form-data":
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		defer mustCleanup(r.MultipartForm.RemoveAll)
		file, header, err := r.FormFile("file")
		if err != nil {
			t.Fatal(err)
		}
		defer mustCleanup(file.Close)
		if header.Filename != "label.zpl" || string(must(io.ReadAll(file))) != "^XA^XZ" || r.FormValue("document_raw_language") != "zpl" || r.FormValue("document_format") != "raw" {
			t.Fatal("incorrect file part or metadata")
		}
		data["file"] = header.Filename
		for key := range r.MultipartForm.Value {
			data[key] = r.FormValue(key)
		}
	case "application/json":
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
	}
	s.checkFields(t, entry.Schema, data)
	if strings.HasPrefix(op.OperationID, "createPrintJob") {
		if r.GetBody != nil || data["printer_id"] != printerID || data["copies"] != float64(2) || data["offset_x_mm"] != -0.5 || data["dpi"] != float64(203) || data["margin_right_mm"] != 1.5 || data["media_width_mm"] != 58.0 || data["orientation"] != "portrait" {
			t.Fatal("incorrect job settings or automatic replay enabled")
		}
	}
	switch op.OperationID {
	case "createPrintJob":
		if data["document_id"] != documentID {
			t.Error("wrong document")
		}
	case "createPrintJobFromBase64":
		if data["document_base64"] != "XlhBXlha" || data["document_raw_language"] != "zpl" || data["document_filename"] != "label.zpl" || data["document_format"] != "raw" {
			t.Error("wrong inline body")
		}
	case "createPrintJobFromUrl":
		if data["document_url"] != "https://files.example.test/a.pdf?x=+" || data["document_format"] != "pdf" || data["document_raw_language"] != nil {
			t.Error("wrong URL payload")
		}
	case "createPartnerManagedAccount", "createPartnerAgentEnrollment":
		if data["agent_onboarding"].(map[string]any)["return_uri"] != callbackURI || data["agent_onboarding"].(map[string]any)["state"] != "test-state" {
			t.Error("missing onboarding")
		}
		if op.OperationID == "createPartnerAgentEnrollment" && data["replaces_enrollment_id"] != enrollmentID {
			t.Error("missing enrollment ID")
		}
	case "issueInstallationAccessToken":
		if !reflect.DeepEqual(data["permissions"], []any{"agents:read"}) {
			t.Error("wrong permissions")
		}
	}
}

func first[T any](t *testing.T, items iter.Seq2[T, error]) T {
	t.Helper()
	for item, err := range items {
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	t.Fatal("expected an item")
	var zero T
	return zero
}

func TestOpenAPI(t *testing.T) {
	path := os.Getenv("CLOUDPRINT_OPENAPI")
	if path == "" {
		path = "testdata/openapi.json"
	}
	var s spec
	if err := json.Unmarshal(must(os.ReadFile(path)), &s); err != nil {
		t.Fatal(err)
	}
	routes := map[string]operation{}
	for template, methods := range s.Paths {
		for method, op := range methods {
			actions := []string{""}
			for _, p := range op.Parameters {
				if p.Name == "action" {
					actions = p.Schema.Enum
				}
			}
			for _, action := range actions {
				path := strings.NewReplacer("{installationId}", installationID, "{relationshipId}", relationshipID, "{action}", action, "{agentId}", agentID, "{enrollmentId}", enrollmentID, "{printJobId}", jobID, "{filename}", url.PathEscape(filename)).Replace(template)
				routes[strings.ToUpper(method)+" "+path] = op
			}
		}
	}
	seen := map[string]bool{}
	pemKey, public := keyPair()
	jtis := map[string]bool{}
	grants := map[string][]string{}
	opts := options(func(r *http.Request) (*http.Response, error) {
		key := r.Method + " " + r.URL.EscapedPath()
		op, ok := routes[key]
		if !ok || r.URL.Scheme+"://"+r.URL.Host != origin {
			t.Fatalf("unexpected route %s", key)
		}
		seen[key] = true
		if r.Header.Get("X-Request-Id") != "order-42" {
			t.Fatal("missing correlation ID")
		}
		auth := r.Header.Get("Authorization")
		if len(op.Security) == 0 {
			if auth != "" {
				t.Fatal("unexpected authorization")
			}
		} else if _, ok := op.Security[0]["developerApplicationAssertion"]; ok {
			aud := canonicalAPI + "/partner-api/v1"
			if op.OperationID == "issueInstallationAccessToken" {
				aud = canonicalAPI + r.URL.Path
			}
			token, err := jwt.Parse(strings.TrimPrefix(auth, "Bearer "), func(tok *jwt.Token) (any, error) { return public, nil }, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("app"), jwt.WithSubject("app"), jwt.WithAudience(aud), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
			if !strings.HasPrefix(auth, "Bearer ") || err != nil || !token.Valid || token.Header["kid"] != keyID {
				t.Fatalf("invalid assertion on %s", key)
			}
			claims := token.Claims.(jwt.MapClaims)
			id, _ := claims["jti"].(string)
			now := float64(time.Now().Unix())
			if claims["aud"] != aud || id == "" || jtis[id] || claims["iat"].(float64) < now-5 || claims["exp"].(float64)-claims["iat"].(float64) != 120 {
				t.Fatal("incorrect or reused assertion")
			}
			jtis[id] = true
		} else {
			scopes, ok := grants[auth]
			if !ok {
				t.Fatalf("unknown bearer on %s", key)
			}
			for _, scope := range op.RequiredScopes {
				if !slices.Contains(scopes, scope) {
					t.Fatalf("missing %s on %s", scope, key)
				}
			}
		}
		for _, p := range op.Parameters {
			if p.Name == "Idempotency-Key" && r.Header.Get(p.Name) != "key-"+op.OperationID {
				t.Errorf("incorrect key on %s", key)
			}
			if p.In == "query" {
				want := map[string]string{"limit": "5", "cursor": "a/+ =", "period": "2026-10"}[p.Name]
				if op.OperationID == "listPartnerManagedAccounts" {
					if p.Name == "external_customer_id" {
						want = "customer+42"
					}
					if p.Name == "cursor" {
						want = ""
					}
				}
				if r.URL.Query().Get(p.Name) != want {
					t.Errorf("query %s on %s", p.Name, key)
				}
			}
		}
		s.checkBody(t, r, op)
		for _, status := range []string{"201", "200", "204"} {
			if res, ok := op.Responses[status]; ok {
				if status == "204" {
					return response(204, ""), nil
				}
				if _, ok := res.Content["application/octet-stream"]; ok {
					resp := response(200, "installer")
					resp.Header.Set("Content-Type", "application/octet-stream")
					return resp, nil
				}
				obj := s.sample(res.Content["application/json"].Schema, "").(map[string]any)
				switch op.OperationID {
				case "issueOAuthToken":
					grants["Bearer issued"] = strings.Fields(accountScope)
				case "issueInstallationAccessToken":
					obj["access_token"] = "installation-token"
					obj["permissions"] = []string{"agents:read"}
					grants["Bearer installation-token"] = []string{"agents:read"}
				case "getApiClientContext":
					obj["installation_id"] = nil
					obj["scopes"] = strings.Fields(accountScope)
				case "getPartnerManagedAccount":
					obj["status"] = "active"
					obj["agent_onboarding_url"] = nil
				case "listPartnerManagedAccounts":
					obj["next_cursor"] = nil
					obj["data"].([]any)[0].(map[string]any)["agent_onboarding_url"] = nil
				case "uploadDocument", "createPrintJob", "createPrintJobFromBase64":
					obj["document_format"] = "raw"
					obj["document_raw_language"] = "zpl"
				}
				return response(must(strconv.Atoi(status)), string(must(json.Marshal(obj)))), nil
			}
		}
		t.Fatalf("no response for %s", key)
		return nil, nil
	})
	ctx := cp.WithRequestID(t.Context(), "order-42")
	client := must(cp.NewClient("shop", "a +&=", []cp.Permission{
		cp.AgentsRead, cp.PrintersRead, cp.DocumentsWrite, cp.PrintJobsWrite, cp.PrintJobsRead,
	}, opts))
	if must(client.Me(ctx)).AccountID != accountID {
		t.Error("account identity")
	}
	page := cp.ListOptions{Limit: 5, Cursor: "a/+ ="}
	printers := must(client.ListPrinters(ctx, page))
	printer := printers.Items[0]
	if *printers.NextCursor != "next" || !printer.Endpoint.SystemPrintAvailable || printer.Capabilities.LanguageProfiles[0].Language != cp.TSPL || !*printer.StatusEvidence.AcceptingJobs {
		t.Error("printer details")
	}
	if must(client.ListAgents(ctx, page)).Items[0].Update.Status != "up_to_date" {
		t.Error("agent update")
	}
	doc := cp.DocumentOptions{Filename: "label.zpl", Language: cp.ZPL}
	uploaded := must(client.Upload(ctx, strings.NewReader("^XA^XZ"), doc))
	if *uploaded.RawLanguage != cp.ZPL {
		t.Error("RAW doc")
	}
	jobs := client.PrintJobs()
	in := cp.PrintRequest{PrinterID: printer.ID, IdempotencyKey: "key-createPrintJob", Options: cp.PrintOptions{Copies: 2, Intent: cp.IntentShippingLabel, ColorMode: cp.ColorMonochrome, DuplexMode: cp.DuplexSimplex, MediaWidthMM: new(58.0), MediaHeightMM: new(40.0), DPI: new(203), ScaleMode: cp.ScaleFit, Orientation: cp.Portrait, OffsetXMM: -0.5, OffsetYMM: 1, MarginTopMM: 1, MarginRightMM: 1.5, MarginBottomMM: 2, MarginLeftMM: 3}}
	job := must(jobs.Create(ctx, in, uploaded.ID))
	if job.ID != jobID || job.CompletedAt != nil || job.CreatedAt.Hour() != 10 || must(jobs.Get(ctx, job.ID)).Status.Terminal() || must(jobs.List(ctx, page)).Items[0].ID != jobID {
		t.Error("job response")
	}
	in.IdempotencyKey = "key-createPrintJobFromBase64"
	must(jobs.FromBase64(ctx, in, "XlhBXlha", doc))
	file := filepath.Join(t.TempDir(), doc.Filename)
	if err := os.WriteFile(file, []byte("^XA^XZ"), 0600); err != nil {
		t.Fatal(err)
	}
	must(jobs.FromFile(ctx, in, file, cp.ZPL))
	in.IdempotencyKey = "key-createPrintJobFromUrl"
	must(jobs.FromURL(ctx, in, "https://files.example.test/a.pdf?x=+", cp.DocumentOptions{}))
	app := must(cp.NewApplication("app", strings.ToUpper(keyID), pemKey, opts))
	accounts := app.ManagedAccounts()
	setup := cp.Onboarding{ReturnURI: callbackURI, State: "test-state"}
	created := must(accounts.Create(ctx, cp.CreateAccountRequest{ExternalCustomerID: "customer+42", Name: "Acme", Onboarding: setup, Permissions: []cp.Permission{cp.AgentsRead}, IdempotencyKey: "key-createPartnerManagedAccount"}))
	if created.OnboardingURL.Value() != link || created.ReadyToPrint() {
		t.Fatal("initial account")
	}
	rel := created.RelationshipID
	if !must(accounts.Get(ctx, rel)).ReadyToPrint() || must(accounts.List(ctx, cp.AccountListOptions{Limit: 5, ExternalCustomerID: "customer+42"})).Items[0].RelationshipID != rel {
		t.Fatal("customer lookup")
	}
	invites := accounts.Invitations(rel)
	issued := must(invites.Create(ctx, cp.CreateInvitationRequest{Name: "Desk", ReplacesEnrollmentID: *created.EnrollmentID, Onboarding: setup, IdempotencyKey: "key-createPartnerAgentEnrollment"}))
	if issued.OnboardingURL.Value() != link || must(invites.Get(ctx, issued.ID)).ID != enrollmentID || must(invites.List(ctx, page)).Items[0].ID != issued.ID {
		t.Error("enrollment")
	}
	if err := invites.Revoke(ctx, issued.ID); err != nil {
		t.Fatal(err)
	}
	agent := must(accounts.ListAgents(ctx, rel, page)).Items[0]
	if first(t, client.AllPrinters(ctx, page)).ID != printer.ID ||
		first(t, client.AllAgents(ctx, page)).ID != agentID ||
		first(t, jobs.All(ctx, page)).ID != job.ID ||
		first(t, accounts.All(ctx, cp.AccountListOptions{Limit: 5, ExternalCustomerID: "customer+42"})).RelationshipID != rel ||
		first(t, accounts.AllAgents(ctx, rel, page)).ID != agent.ID ||
		first(t, invites.All(ctx, page)).ID != issued.ID {
		t.Fatal("iterator returned a different resource")
	}
	if err := accounts.RevokeAgent(ctx, rel, agent.ID); err != nil {
		t.Fatal(err)
	}
	installation := must(app.Installation(cp.Installation{ID: strings.ToUpper(*created.InstallationID), AccountID: created.CloudPrintAccountID, Permissions: []cp.Permission{cp.AgentsRead}}))
	if must(installation.AccessToken(ctx)).InstallationID != installationID {
		t.Error("installation token")
	}
	must(installation.ListAgents(ctx, page))
	must(accounts.Suspend(ctx, rel))
	must(accounts.Resume(ctx, rel))
	must(accounts.Close(ctx, rel))
	if must(app.Usage(ctx, "2026-10")).PrintJobs != 1 {
		t.Error("usage")
	}
	downloads := must(cp.NewDownloads(opts))
	catalog := must(downloads.Releases(ctx))
	stream := must(downloads.Download(ctx, catalog.Releases[0].Installers[0].Filename))
	defer mustCleanup(stream.Close)
	if string(must(io.ReadAll(stream))) != "installer" {
		t.Error("download")
	}
	for key := range routes {
		if !seen[key] {
			t.Errorf("missing SDK operation %s", key)
		}
	}
	t.Logf("exercised %d method/path combinations", len(seen))
}
