package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	printerID      = "0198b5c4-5ca1-7000-8000-000000000001"
	documentID     = "0198b5c4-5ca1-7000-8000-000000000002"
	invoiceID      = "0198b5c4-5ca1-7000-8000-000000000003"
	accountID      = "0198b5c4-5ca1-7000-8000-000000000004"
	installationID = "0198b5c4-5ca1-7000-8000-000000000005"
	relationshipID = "0198b5c4-5ca1-7000-8000-000000000006"
	labelID        = "0198b5c4-5ca1-7000-8000-000000000007"
	receiptID      = "0198b5c4-5ca1-7000-8000-000000000008"
	keyID          = "0198b5c4-5ca1-7000-8000-000000000009"
	busyJobID      = "0198b5c4-5ca1-7000-8000-000000000010"
)

// offline deliberately has no network fallback.
type offline struct{}

func (offline) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		_, readErr := io.Copy(io.Discard, r.Body)
		closeErr := r.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
	}
	headers := http.Header{"Content-Type": {"application/json"}}
	status := http.StatusOK
	var body string
	job := func(id, state string) string {
		metadata := `"document_format":"pdf","document_raw_language":null`
		if id == labelID {
			metadata = `"document_format":"raw","document_raw_language":"zpl"`
		}
		return fmt.Sprintf(`{"print_job_id":%q,"document_id":%q,"printer_id":%q,"status":%q,%s}`, id, documentID, printerID, state, metadata)
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/printers":
		body = fmt.Sprintf(`{"printers":[{"printer_id":%q,"name":"Front desk","status":"online"}],"next_cursor":null}`, printerID)
	case "POST /api/v1/documents":
		status = http.StatusCreated
		body = fmt.Sprintf(`{"document_id":%q,"size_bytes":%d,"document_format":"pdf","document_raw_language":null}`, documentID, len(invoicePDF))
	case "POST /api/v1/print-jobs":
		status, body = http.StatusCreated, job(invoiceID, "pending")
	case "GET /api/v1/print-jobs/" + invoiceID:
		body = job(invoiceID, "printed")
	case "POST /api/v1/print-jobs/from-base64":
		status, body = http.StatusCreated, job(labelID, "pending")
	case "POST /api/v1/print-jobs/from-url":
		status, body = http.StatusCreated, job(receiptID, "pending")
	case "GET /api/v1/print-jobs/" + busyJobID:
		headers.Set("Retry-After", "15")
		status, body = http.StatusTooManyRequests, `{"error_code":"rate_limit"}`
	case "GET /partner-api/v1/accounts/" + relationshipID:
		body = fmt.Sprintf(`{"relationship_id":%q,"cloudprint_account_id":%q,"external_customer_id":"42","name":"Shop","installation_id":%q,"status":"active","health":{"online_printer_count":1}}`, relationshipID, accountID, installationID)
	case "POST /developer-api/v1/app-installations/" + installationID + "/access-tokens":
		body = fmt.Sprintf(`{"access_token":"customer","token_type":"Bearer","expires_in":3600,"account_id":%q,"installation_id":%q,"permissions":["printers:read"]}`, accountID, installationID)
	default:
		return nil, fmt.Errorf("unexpected demo request")
	}
	return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body))}, nil
}
