package cloudprint

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Application authenticates Developer Platform and Managed Accounts requests.
// It may be used concurrently.
type Application struct {
	api             *api
	clientID, keyID string
	signer          crypto.Signer
	public          *rsa.PublicKey
}

// ErrSigning indicates that the signer failed to produce a valid RS256 assertion.
var ErrSigning = errors.New("cloudprint: application signing failed")

func (Application) String() string     { return "cloudprint.Application{redacted}" }
func (a Application) GoString() string { return a.String() }

// NewApplication loads an unencrypted PKCS#1 or PKCS#8 RSA private key
// in PEM format. Use the key UUID assigned by the Developer Portal as keyID.
func NewApplication(clientID, keyID string, privateKeyPEM []byte, opts Options) (*Application, error) {
	key, err := jwt.ParseRSAPrivateKeyFromPEM(privateKeyPEM)
	if err != nil {
		return nil, invalid("expected an RSA private key in PEM format")
	}
	return NewApplicationWithSigner(clientID, keyID, key, opts)
}

// NewApplicationWithSigner uses an RSA signer, for example a key held in an HSM.
// The signer must be safe for concurrent calls and support SHA-256 with PKCS#1 v1.5.
// Set a timeout on remote signers. Sign is synchronous and takes no context.
func NewApplicationWithSigner(clientID, keyID string, signer crypto.Signer, opts Options) (*Application, error) {
	keyID = canonical(keyID)
	if !visible.MatchString(clientID) || keyID == "" {
		return nil, invalid("missing or invalid application credentials")
	}
	a, err := newAPI(opts)
	if err != nil {
		return nil, err
	}
	if signer == nil || (reflect.ValueOf(signer).Kind() == reflect.Pointer && reflect.ValueOf(signer).IsNil()) {
		return nil, invalid("missing signer")
	}
	pub, ok := signer.Public().(*rsa.PublicKey)
	if !ok || pub == nil || pub.N == nil || pub.N.Sign() <= 0 || pub.N.BitLen() < 2048 || pub.N.Bit(0) == 0 || pub.E < 3 || pub.E%2 == 0 {
		return nil, invalid("expected an RSA signer with at least 2048 bits")
	}
	return &Application{api: a, clientID: clientID, keyID: keyID, signer: signer, public: pub}, nil
}

const partnerPath = "/partner-api/v1"

func (a *Application) do(ctx context.Context, r request, dst any) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	audiencePath := r.path
	if strings.HasPrefix(r.path, partnerPath+"/") {
		audiencePath = partnerPath
	}
	now := time.Now().Unix()
	expires := now + 120
	assertion := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": a.clientID, "sub": a.clientID, "aud": a.api.audienceOrigin + audiencePath,
		"iat": now, "exp": expires, "jti": rand.Text(),
	})
	assertion.Header["kid"] = a.keyID
	input, err := assertion.SigningString()
	if err != nil {
		return ErrSigning
	}
	digest := sha256.Sum256([]byte(input))
	signature, err := a.signer.Sign(rand.Reader, digest[:], crypto.SHA256)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || rsa.VerifyPKCS1v15(a.public, crypto.SHA256, digest[:], signature) != nil || time.Now().Unix() >= expires {
		return ErrSigning
	}
	value := input + "." + assertion.EncodeSegment(signature)
	resp, err := a.api.send(ctx, r, value)
	if err != nil {
		return err
	}
	return decode(resp, dst)
}

// Installation identifies a customer's approved installation. Set AccountID
// from a trusted mapping to check it before caching or using a token. The SDK
// never sends that ID to the issuance endpoint. Nil Permissions requests all grants.
type Installation struct {
	ID          string
	AccountID   string
	Permissions []Permission
}

// Installation creates a reusable Print API client with a private token cache.
// When AccountID is omitted the first valid token pins it for later refreshes.
func (a *Application) Installation(in Installation) (*Client, error) {
	id := canonical(in.ID)
	if id == "" || (in.AccountID != "" && canonical(in.AccountID) == "") {
		return nil, invalid("invalid installation or account ID")
	}
	p, err := permissions(in.Permissions)
	if err != nil {
		return nil, err
	}
	r, err := post("/developer-api/v1/app-installations/"+id+"/access-tokens", struct {
		Permissions []Permission `json:"permissions,omitempty"`
	}{p}, "")
	if err != nil {
		return nil, err
	}
	return &Client{
		api:            a.api,
		installationID: id,
		requested:      p,
		accountID:      canonical(in.AccountID),
		issue:          func(ctx context.Context, dst *tokenResponse) error { return a.do(ctx, r, dst) },
	}, nil
}

// AuthorizationURL builds the browser consent URL for a registered callback.
// Generate a fresh state with crypto/rand.Text and bind it to the user's session.
func (a *Application) AuthorizationURL(redirectURI, state string, requested []Permission) (string, error) {
	if err := callbackURL(redirectURI, true, "setup_action", "state", "installation_id"); err != nil {
		return "", err
	}
	if !validState(state, 1024) || strings.TrimSpace(state) != state {
		return "", invalid("invalid consent state")
	}
	p, err := permissions(requested)
	if err != nil || len(p) == 0 {
		return "", invalid("invalid consent permissions")
	}
	q := url.Values{"client_id": {a.clientID}, "redirect_uri": {redirectURI}, "state": {state}, "permissions": {scopeString(p)}}
	return a.api.account + "/app/installations/new?" + q.Encode(), nil
}

func validState(s string, maxBytes int) bool { return len(s) <= maxBytes && validText(s, maxBytes) }

func callbackURL(raw string, local bool, reserved ...string) error {
	u, err := parseURL(raw, local)
	if err != nil {
		return err
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(raw) > 2048 {
		return invalid("invalid callback URL")
	}
	for name := range q {
		// Match the server's PHP query parsing for array and dotted keys.
		base, _, _ := strings.Cut(strings.TrimLeft(name, " "), "[")
		base = strings.NewReplacer(".", "_", " ", "_").Replace(base)
		if slices.Contains(reserved, base) {
			return invalid("reserved callback parameter")
		}
	}
	return nil
}

// InstallationCallback checks the single-use state and returns the canonical
// installation ID, or an empty string on cancellation. Consume the saved
// state once and verify the account before accepting a new tenant mapping.
func InstallationCallback(query url.Values, expectedState string) (string, error) {
	return callback(query, expectedState, "setup_action", "installation_id")
}

// OnboardingCallback returns the agent ID, or an empty string on expiration.
// Verify the matching invitation and account on the server before printing.
func OnboardingCallback(query url.Values, expectedState string) (string, error) {
	return callback(query, expectedState, "result", "agent_id")
}

func callback(q url.Values, state, action, key string) (string, error) {
	if state == "" || len(q["state"]) != 1 || subtle.ConstantTimeCompare([]byte(state), []byte(q.Get("state"))) != 1 {
		return "", invalid("callback state mismatch")
	}
	if len(q[action]) != 1 {
		return "", invalid("missing or ambiguous callback result")
	}
	switch action + "=" + q.Get(action) {
	case "setup_action=installed", "setup_action=permissions_updated", "result=ready":
		if id := canonical(q.Get(key)); len(q[key]) == 1 && id != "" {
			return id, nil
		}
	case "setup_action=cancelled", "result=expired":
		if !q.Has(key) {
			return "", nil
		}
	}
	return "", invalid("invalid callback result or ID")
}
