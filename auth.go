package cloudprint

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Permission is an OAuth scope or installation permission.
type Permission string

// Supported Print API permissions.
const (
	AgentsRead     Permission = "agents:read"
	PrintersRead   Permission = "printers:read"
	DocumentsWrite Permission = "documents:write"
	PrintJobsRead  Permission = "print_jobs:read"
	PrintJobsWrite Permission = "print_jobs:write"
)

func permissions(p []Permission) ([]Permission, error) {
	if p == nil {
		return nil, nil
	}
	if len(p) == 0 {
		return nil, invalid("empty permission list")
	}
	p = slices.Clone(p)
	slices.Sort(p)
	for i, v := range p {
		switch v {
		case AgentsRead, PrintersRead, DocumentsWrite, PrintJobsRead, PrintJobsWrite:
		default:
			return nil, invalid("unknown permission")
		}
		if i > 0 && v == p[i-1] {
			return nil, invalid("duplicate permission")
		}
	}
	return p, nil
}

func scopeString(p []Permission) string {
	values := make([]string, len(p))
	for i, v := range p {
		values[i] = string(v)
	}
	return strings.Join(values, " ")
}

// AccessToken describes an issued bearer token. Only installation tokens
// carry AccountID and InstallationID. Use Value explicitly to obtain the secret.
type AccessToken struct {
	value                     string
	ExpiresAt                 time.Time
	Permissions               []Permission
	InstallationID, AccountID string
}

// Value returns the bearer credential. Never log this value.
func (t AccessToken) Value() string    { return t.value }
func (AccessToken) String() string     { return "cloudprint.AccessToken{redacted}" }
func (t AccessToken) GoString() string { return t.String() }

type tokenResponse struct {
	Value          string       `json:"access_token"`
	Type           string       `json:"token_type"`
	Seconds        int64        `json:"expires_in"`
	Scope          string       `json:"scope"`
	Permissions    []Permission `json:"permissions"`
	InstallationID string       `json:"installation_id"`
	AccountID      string       `json:"account_id"`
}

type refresh struct {
	done      chan struct{}
	cancelled bool
	token     *AccessToken
	err       error
}

// Client provides Print API access for one account. It is safe for concurrent
// use. Reuse the pointer returned by the constructor.
type Client struct {
	api            *api
	fixed          *AccessToken
	issue          func(context.Context, *tokenResponse) error
	installationID string
	requested      []Permission
	mu             sync.Mutex
	current        *AccessToken
	pending        *refresh
	accountID      string
}

var bearerToken = regexp.MustCompile(`^[a-zA-Z0-9._~+/-]+=*$`)

// NewClientWithToken uses an existing Print API access token without the Bearer
// prefix. It never refreshes the token or retries a rejected request. Create a
// new client when the token changes.
func NewClientWithToken(token string, opts Options) (*Client, error) {
	if !bearerToken.MatchString(token) {
		return nil, invalid("invalid bearer token")
	}
	a, err := newAPI(opts)
	if err != nil {
		return nil, err
	}
	return &Client{api: a, fixed: &AccessToken{value: token}}, nil
}

// NewClient creates an Account API client. Pass nil scopes for all granted
// scopes. Supplying an empty, non-nil slice is an error.
func NewClient(clientID, clientSecret string, scopes []Permission, opts Options) (*Client, error) {
	if strings.TrimSpace(clientID) == "" || strings.TrimSpace(clientSecret) == "" {
		return nil, invalid("missing account credentials")
	}
	p, err := permissions(scopes)
	if err != nil {
		return nil, err
	}
	a, err := newAPI(opts)
	if err != nil {
		return nil, err
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID}, "client_secret": {clientSecret}}
	if p != nil {
		form.Set("scope", scopeString(p))
	}
	r := request{method: http.MethodPost, path: "/oauth/token", data: []byte(form.Encode()), contentType: "application/x-www-form-urlencoded"}
	issue := func(ctx context.Context, dst *tokenResponse) error {
		resp, err := a.send(ctx, r, "")
		if err != nil {
			return err
		}
		return decode(resp, dst)
	}
	return &Client{api: a, issue: issue, requested: p}, nil
}

// AccessToken returns a snapshot of the cached token, refreshing if needed.
// For NewClientWithToken only Value is known. All metadata has its zero value.
func (c *Client) AccessToken(ctx context.Context) (*AccessToken, error) {
	t, err := c.token(ctx)
	if err != nil {
		return nil, err
	}
	snapshot := *t
	snapshot.Permissions = slices.Clone(t.Permissions)
	return &snapshot, nil
}

func (c *Client) token(ctx context.Context) (*AccessToken, error) {
	for {
		if err := checkContext(ctx); err != nil {
			return nil, err
		}
		if c.fixed != nil {
			return c.fixed, nil
		}
		c.mu.Lock()
		if t := c.current; t != nil && time.Until(t.ExpiresAt) > 30*time.Second {
			c.mu.Unlock()
			return t, nil
		}
		if f := c.pending; f != nil {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-f.done:
				// The initiating caller may have cancelled its own exchange.
				if f.cancelled {
					continue
				}
				return f.token, f.err
			}
		}
		f := &refresh{done: make(chan struct{})}
		c.pending = f
		c.mu.Unlock()
		f.token, f.err = c.issueToken(ctx)
		f.cancelled = ctx.Err() != nil && errors.Is(f.err, ctx.Err())
		c.mu.Lock()
		if f.err == nil {
			c.current = f.token
			c.accountID = f.token.AccountID
		}
		c.pending = nil
		close(f.done)
		c.mu.Unlock()
		return f.token, f.err
	}
}

func (c *Client) issueToken(ctx context.Context) (*AccessToken, error) {
	now := time.Now()
	var data tokenResponse
	if err := c.issue(ctx, &data); err != nil {
		return nil, err
	}
	if !strings.EqualFold(data.Type, "Bearer") || !bearerToken.MatchString(data.Value) || data.Seconds < 1 || data.Seconds > 1<<33 {
		return nil, ErrInvalidResponse
	}
	t := &AccessToken{value: data.Value, ExpiresAt: now.Add(time.Duration(data.Seconds) * time.Second)}
	if !time.Now().Before(t.ExpiresAt) {
		return nil, ErrInvalidResponse
	}
	if c.installationID != "" {
		t.InstallationID = canonical(data.InstallationID)
		t.AccountID = canonical(data.AccountID)
		if t.InstallationID != c.installationID || t.AccountID == "" || (c.accountID != "" && t.AccountID != c.accountID) {
			return nil, ErrInvalidResponse
		}
		t.Permissions = data.Permissions
	} else {
		for _, s := range strings.Fields(data.Scope) {
			t.Permissions = append(t.Permissions, Permission(s))
		}
	}
	granted, err := permissions(t.Permissions)
	if err != nil || granted == nil || (c.requested != nil && !slices.Equal(c.requested, granted)) {
		return nil, ErrInvalidResponse
	}
	t.Permissions = granted
	return t, nil
}

func (c *Client) do(ctx context.Context, r request, dst any) error {
	for attempt := 0; ; attempt++ {
		t, err := c.token(ctx)
		if err != nil {
			return err
		}
		resp, err := c.api.send(ctx, r, t.value)
		if err == nil {
			return decode(resp, dst)
		}
		// Only an actual HTTP response can establish rejection. The error
		// chain of a custom transport may contain an unrelated APIError.
		apiErr, ok := err.(*APIError)
		if c.fixed != nil || !ok || apiErr.StatusCode != http.StatusUnauthorized {
			return err
		}
		c.mu.Lock()
		if c.current == t {
			c.current = nil
		}
		c.mu.Unlock()
		if attempt > 0 || (r.upload != nil && r.upload.seeker == nil) {
			return err
		}
	}
}
