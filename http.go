// Package cloudprint is the official Go SDK for remote printing with CloudPrint.
// Send PDFs, ZPL shipping labels and receipts to local printers from Go services.
//
// Use [NewClient] with an Account API Client to list printers with
// [Client.AllPrinters] and submit jobs with [Client.PrintJobs]. For customer
// accounts, use [NewApplication] and [Application.Installation].
//
// Reuse a client across goroutines for the same credentials, installation and
// permissions. Pass a context with a deadline to each network call. Save a
// unique [PrintRequest.IdempotencyKey] before submitting a job and reuse it
// only when retrying the same request.
package cloudprint

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Options configures a client. The zero value uses production HTTPS origins
// and a 60-second timeout per HTTP exchange, including response body reads.
type Options struct {
	// HTTPClient supplies the transport and timeout. Redirects and cookies are disabled
	// on a private copy. The transport must be trusted and safe for concurrent use.
	HTTPClient     *http.Client
	APIBaseURL     string
	AccountBaseURL string

	// AudienceOrigin overrides the HTTPS origin used in Developer Application
	// JWT audiences. It defaults to https://public-api.cloudprint.me regardless
	// of APIBaseURL. The SDK appends the path. HTTP routing is unaffected.
	AudienceOrigin string
}

const productionAPI = "https://public-api.cloudprint.me"

type api struct {
	http            http.Client
	origin, account string
	audienceOrigin  string
}

func newAPI(opts Options) (*api, error) {
	a := &api{origin: productionAPI, account: "https://my.cloudprint.me", audienceOrigin: productionAPI}
	if opts.APIBaseURL != "" {
		a.origin = strings.TrimSuffix(opts.APIBaseURL, "/")
	}
	if opts.AccountBaseURL != "" {
		a.account = strings.TrimSuffix(opts.AccountBaseURL, "/")
	}
	if opts.AudienceOrigin != "" {
		a.audienceOrigin = strings.TrimSuffix(opts.AudienceOrigin, "/")
	}
	for _, origin := range []string{a.origin, a.account, a.audienceOrigin} {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || strings.ContainsAny(origin, "?#*") {
			return nil, invalid("expected an HTTPS origin without credentials, path, query or fragment")
		}
		if u.Port() != "" || strings.HasSuffix(u.Host, ":") {
			if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
				return nil, invalid("expected an HTTPS port between 1 and 65535")
			}
		}
	}
	if opts.HTTPClient != nil {
		a.http = *opts.HTTPClient
	} else {
		a.http.Timeout = time.Minute
	}
	a.http.Jar = nil
	a.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return a, nil
}

// Errors that can be checked with errors.Is.
var (
	ErrInvalidArgument = errors.New("cloudprint: invalid argument")
	ErrInvalidResponse = errors.New("cloudprint: invalid response")
	ErrTransport       = errors.New("cloudprint: transport failure")
)

func invalid(reason string) error { return fmt.Errorf("%w: %s", ErrInvalidArgument, reason) }

// APIError reports an unsuccessful HTTP response. Code is error_code with
// fallback to the OAuth error field. RetryAfter is nil when absent or invalid.
// Response text is deliberately excluded because it can contain credentials.
type APIError struct {
	StatusCode int
	Code       string
	RequestID  string
	RetryAfter *time.Duration
}

func (e *APIError) Error() string { return fmt.Sprintf("cloudprint: HTTP %d", e.StatusCode) }

// Keep transport and file errors inspectable without printing URLs or payloads.
type failure struct{ kind, cause error }

func (e *failure) Error() string        { return e.kind.Error() }
func (e *failure) GoString() string     { return e.Error() }
func (e *failure) Unwrap() error        { return e.cause }
func (e *failure) Is(target error) bool { return target == e.kind }

var safeID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

type requestIDKey struct{}

// WithRequestID sets X-Request-Id for requests made with ctx. Use a nonsecret
// correlation ID with up to 128 ASCII letters, digits or . _ : - characters.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

func checkContext(ctx context.Context) error {
	if ctx == nil {
		return invalid("missing context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if id, ok := ctx.Value(requestIDKey{}).(string); ok && !safeID.MatchString(id) {
		return invalid("invalid request ID")
	}
	return nil
}

func responseError(resp *http.Response) *APIError {
	e := &APIError{StatusCode: resp.StatusCode}
	if id := resp.Header.Get("X-Request-Id"); safeID.MatchString(id) {
		e.RequestID = id
	}
	if raw := resp.Header.Get("Retry-After"); raw != "" {
		if s, err := strconv.ParseUint(raw, 10, 33); err == nil {
			d := time.Duration(s) * time.Second
			e.RetryAfter = &d
		} else if date, err := http.ParseTime(raw); err == nil {
			d := max(time.Duration(0), time.Until(date))
			e.RetryAfter = &d
		}
	}
	var body struct {
		Code  string `json:"error_code"`
		Error string `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body) == nil {
		if body.Code == "" {
			body.Code = body.Error
		}
		if safeID.MatchString(body.Code) {
			e.Code = body.Code
		}
	}
	return e
}

type request struct {
	method, path     string
	query            url.Values
	key, contentType string
	data             []byte
	upload           *multipartUpload
	download         bool
}

func get(path string) request { return request{method: http.MethodGet, path: path} }

// The HTTP client applies its timeout to the transport. Check it between
// reads too, including reads from a borrowed source or a buffered response.
type contextReader struct {
	ctx      context.Context
	src      io.Reader
	deadline time.Time
}

func (r contextReader) check() error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if !r.deadline.IsZero() && !time.Now().Before(r.deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.check(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

func post(path string, body any, key string) (request, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return request{}, invalid("invalid JSON input")
	}
	return request{method: http.MethodPost, path: path, key: key, contentType: "application/json", data: data}, nil
}

// A late cleanup failure must not turn a confirmed print into a failed
// submission or mask a 401. Transport errors can contain private URLs.
func closeBody(body io.Closer) {
	if err := body.Close(); err != nil {
		slog.Debug("cloudprint: failed to close HTTP body")
	}
}

// send transfers ownership of a successful response body to its caller.
func (a *api) send(ctx context.Context, r request, bearer string) (*http.Response, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, r.method, a.origin+r.path, nil)
	if err != nil {
		return nil, invalid("invalid endpoint")
	}
	req.URL.RawQuery = r.query.Encode()
	req.Header.Set("Accept", "application/json")
	if r.download {
		req.Header.Set("Accept", "application/octet-stream")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if id, ok := ctx.Value(requestIDKey{}).(string); ok {
		req.Header.Set("X-Request-Id", id)
	}
	if r.key != "" {
		req.Header.Set("Idempotency-Key", r.key)
	}
	if r.contentType != "" {
		req.Header.Set("Content-Type", r.contentType)
	}
	var deadline time.Time
	if (r.upload != nil || r.download) && a.http.Timeout > 0 {
		deadline = time.Now().Add(a.http.Timeout)
	}
	if r.upload != nil {
		body, err := r.upload.open(ctx, deadline)
		if err != nil {
			return nil, err
		}
		// A transport can finish a request asynchronously. Stop all reads from
		// the borrowed input before returning it to the caller or seeking it.
		defer closeBody(body)
		req.Body = body
	} else if r.data != nil {
		// Leave GetBody nil. net/http may otherwise retry writes carrying an
		// Idempotency-Key on a reused connection after an ambiguous failure.
		req.Body = io.NopCloser(bytes.NewReader(r.data))
		req.ContentLength = int64(len(r.data))
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, &failure{ErrTransport, err}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer closeBody(resp.Body)
		return nil, responseError(resp)
	}
	if r.download {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{contextReader{ctx: ctx, src: resp.Body, deadline: deadline}, resp.Body}
	}
	return resp, nil
}

func decode(resp *http.Response, dst any) error {
	defer closeBody(resp.Body)
	if dst == nil {
		if resp.StatusCode != http.StatusNoContent {
			return ErrInvalidResponse
		}
		return nil
	}
	const maxSize = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return &failure{ErrTransport, err}
	}
	if len(data) > maxSize {
		return ErrInvalidResponse
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' || json.Unmarshal(data, dst) != nil {
		return ErrInvalidResponse
	}
	return nil
}

type endpoint interface {
	do(context.Context, request, any) error
}

func fetch[T interface{ valid() bool }](ctx context.Context, e endpoint, r request) (*T, error) {
	var result T
	if err := e.do(ctx, r, &result); err != nil {
		return nil, err
	}
	if !result.valid() {
		return nil, ErrInvalidResponse
	}
	return &result, nil
}
