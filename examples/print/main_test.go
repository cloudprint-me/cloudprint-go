package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cp "github.com/cloudprint-me/cloudprint-go"
)

const printerID = "0198b5c4-5ca1-7000-8000-000000000001"

type printer struct{ requests int }

func (p *printer) RoundTrip(r *http.Request) (*http.Response, error) {
	p.requests++
	payload, err := io.ReadAll(r.Body)
	if closeErr := r.Body.Close(); closeErr != nil {
		return nil, closeErr
	}
	if err != nil {
		return nil, err
	}
	var body string
	status := http.StatusOK
	switch r.Method + " " + r.URL.Path {
	case "POST /oauth/token":
		body = `{"access_token":"demo","scope":"documents:write print_jobs:write","token_type":"Bearer","expires_in":3600}`
	case "POST /api/v1/print-jobs/from-base64":
		var job struct {
			PrinterID string `json:"printer_id"`
			Format    string `json:"document_format"`
			PDF       []byte `json:"document_base64"`
			Copies    int    `json:"copies"`
		}
		if err := json.Unmarshal(payload, &job); err != nil {
			return nil, err
		}
		if r.Header.Get("Idempotency-Key") != "invoice-42" || job.Copies != 1 ||
			job.PrinterID != printerID || job.Format != "pdf" || len(job.PDF) == 0 {
			return nil, fmt.Errorf("unexpected print request")
		}
		status = http.StatusCreated
		body = fmt.Sprintf(`{"print_job_id":"0198b5c4-5ca1-7000-8000-000000000003","document_id":"0198b5c4-5ca1-7000-8000-000000000002","printer_id":%q,"status":"pending","document_format":"pdf","document_raw_language":null}`, printerID)
	default:
		return nil, fmt.Errorf("unexpected request to %s", r.URL.Path)
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestSendPDFRequiresConfirmationAndKey(t *testing.T) {
	file, err := filepath.Abs("../invoice.pdf")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLOUDPRINT_FILE", file)
	t.Setenv("CLOUDPRINT_CLIENT_ID", "example")
	t.Setenv("CLOUDPRINT_CLIENT_SECRET", "demo")
	t.Setenv("CLOUDPRINT_PRINTER_ID", printerID)
	t.Setenv("CLOUDPRINT_IDEMPOTENCY_KEY", "invoice-42")

	p := &printer{}
	opts := cp.Options{HTTPClient: &http.Client{Transport: p}}
	for _, args := range [][]string{nil, {"--send=false"}, {"--send", "--dry-run"}} {
		if _, err := sendPDF(t.Context(), args, opts); err == nil || p.requests != 0 {
			t.Fatalf("expected no requests for %v", args)
		}
	}
	send := []string{"--send"}
	for _, key := range []string{"CLOUDPRINT_FILE", "CLOUDPRINT_PRINTER_ID", "CLOUDPRINT_IDEMPOTENCY_KEY", "CLOUDPRINT_CLIENT_SECRET"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "")
			if _, err := sendPDF(t.Context(), send, opts); err == nil || p.requests != 0 {
				t.Fatalf("expected no requests without %s", key)
			}
		})
	}
	job, err := sendPDF(t.Context(), send, opts)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != cp.JobPending || p.requests != 2 {
		t.Fatal("expected one token request and one pending job")
	}
}

func TestPrintErrorReportsRetryDelay(t *testing.T) {
	delay := 45 * time.Second
	err := &cp.APIError{StatusCode: http.StatusTooManyRequests, RetryAfter: &delay}
	if msg := printError(err); !strings.Contains(msg, "45s") || !strings.Contains(msg, "same key") {
		t.Fatalf("missing retry instructions: %s", msg)
	}
	err.RetryAfter = nil
	if printError(err) != err.Error() {
		t.Fatal("unexpected retry delay")
	}
}
