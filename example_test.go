package cloudprint_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cloudprint-me/cloudprint-go"
)

// exampleTransport keeps these examples offline.
type exampleTransport struct{}

func (exampleTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		if err := r.Body.Close(); err != nil {
			return nil, err
		}
	}
	const printer = "0198b5c4-5ca1-7000-8000-000000000001"
	var body string
	status := 200
	switch r.URL.Path {
	case "/oauth/token":
		body = `{"token_type":"Bearer","access_token":"sample","scope":"printers:read print_jobs:write","expires_in":3600}`
	case "/api/v1/printers":
		body = `{"printers":[{"printer_id":"` + printer + `","name":"Front desk","status":"online"}],"next_cursor":null}`
	case "/api/v1/print-jobs":
		status = 201
		body = `{"print_job_id":"0198b5c4-5ca1-7000-8000-000000000003","document_id":"0198b5c4-5ca1-7000-8000-000000000002","printer_id":"` + printer + `","status":"pending"}`
	default:
		return nil, fmt.Errorf("unexpected example endpoint")
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

// List printers with a bearer token. The example uses an in-memory transport.
func Example() {
	opts := cloudprint.Options{HTTPClient: &http.Client{Transport: exampleTransport{}}}
	client, err := cloudprint.NewClientWithToken("sample", opts)
	if err != nil {
		panic(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for printer, err := range client.AllPrinters(ctx, cloudprint.ListOptions{}) {
		if err != nil {
			panic(err)
		}
		fmt.Println(printer.Name, printer.Status)
	}
	// Output: Front desk online
}

// Follow the cursor explicitly when the application needs one page at a time.
func ExampleClient_ListPrinters() {
	opts := cloudprint.Options{HTTPClient: &http.Client{Transport: exampleTransport{}}}
	client, err := cloudprint.NewClient("demo", "example", nil, opts)
	if err != nil {
		panic(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	query := cloudprint.ListOptions{Limit: 50}
	for {
		page, err := client.ListPrinters(ctx, query)
		if err != nil {
			panic(err)
		}
		for _, p := range page.Items {
			fmt.Println(p.Name, p.Status)
		}
		if page.NextCursor == nil {
			break
		}
		query.Cursor = *page.NextCursor
	}
	// Output: Front desk online
}

// Submit two copies of a previously uploaded document as one print job.
func ExamplePrintJobs_Create() {
	opts := cloudprint.Options{HTTPClient: &http.Client{Transport: exampleTransport{}}}
	client, err := cloudprint.NewClient("demo", "example", nil, opts)
	if err != nil {
		panic(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	job, err := client.PrintJobs().Create(ctx, cloudprint.PrintRequest{
		PrinterID:      "0198b5c4-5ca1-7000-8000-000000000001",
		IdempotencyKey: "invoice-1044",
		Options:        cloudprint.PrintOptions{Copies: 2},
	}, "0198b5c4-5ca1-7000-8000-000000000002")
	if err != nil {
		panic(err)
	}
	fmt.Println(job.ID, job.Status)
	// Output: 0198b5c4-5ca1-7000-8000-000000000003 pending
}

func ExampleInstallationCallback() {
	// In a handler, consume the expected state from the signed-in user's session.
	query := url.Values{"state": {"saved-value"}, "setup_action": {"cancelled"}}
	id, err := cloudprint.InstallationCallback(query, "saved-value")
	if err != nil {
		panic(err)
	}
	if id == "" {
		fmt.Println("Consent cancelled")
	}
	// Output: Consent cancelled
}
