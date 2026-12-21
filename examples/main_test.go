package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func Example() {
	main()
	// Output:
	// Printer Front desk online
	// PDF 0198b5c4-5ca1-7000-8000-000000000003
	// Status printed
	// ZPL 0198b5c4-5ca1-7000-8000-000000000007
	// URL 0198b5c4-5ca1-7000-8000-000000000008
	// Rate limited. Retry the lookup after 15s
	// Managed account Shop, printers on this page 1
}

type interrupted struct {
	path      string
	failed    bool
	continued bool
}

func (s *interrupted) RoundTrip(r *http.Request) (*http.Response, error) {
	if s.failed {
		s.continued = true
	}
	resp, err := (offline{}).RoundTrip(r)
	if err != nil || r.URL.Path != s.path {
		return resp, err
	}
	s.failed = true
	if err := resp.Body.Close(); err != nil {
		return nil, err
	}
	return nil, io.ErrUnexpectedEOF
}

func TestOrderStopsAfterLostResponse(t *testing.T) {
	for _, path := range []string{"/api/v1/documents", "/api/v1/print-jobs", "/api/v1/print-jobs/" + invoiceID, "/api/v1/print-jobs/from-base64", "/api/v1/print-jobs/from-url"} {
		t.Run(path, func(t *testing.T) {
			transport := &interrupted{path: path}
			client, err := cp.NewClientWithToken("demo", cp.Options{HTTPClient: &http.Client{Transport: transport}})
			if err != nil {
				t.Fatal(err)
			}
			if err := printOrder(t.Context(), client); !errors.Is(err, io.ErrUnexpectedEOF) || !transport.failed || transport.continued {
				t.Fatalf("order continued after losing the response from %s", path)
			}
		})
	}
}

func TestCancelledDemo(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := demo(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
