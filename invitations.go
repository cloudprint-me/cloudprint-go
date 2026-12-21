package cloudprint

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// InvitationStatus tracks one enrollment, independent of account health.
type InvitationStatus string

const (
	InvitationPending InvitationStatus = "pending"
	InvitationClaimed InvitationStatus = "claimed"
	InvitationExpired InvitationStatus = "expired"
	InvitationRevoked InvitationStatus = "revoked"
)

// InvitationURL holds an opaque one-time secret. Formatting and JSON encoding
// do not expose the link.
type InvitationURL struct{ raw string }

// Value returns the entire URL including the secret fragment. Do not log,
// cache, parse or rebuild it.
func (u InvitationURL) Value() string    { return u.raw }
func (InvitationURL) String() string     { return "cloudprint.InvitationURL{redacted}" }
func (u InvitationURL) GoString() string { return u.String() }

// UnmarshalJSON accepts a hosted HTTPS invitation.
func (u *InvitationURL) UnmarshalJSON(data []byte) error {
	var raw string
	if json.Unmarshal(data, &raw) != nil {
		return ErrInvalidResponse
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment == "" {
		return ErrInvalidResponse
	}
	u.raw = raw
	return nil
}

// Onboarding specifies a registered HTTPS callback and single-use random state.
type Onboarding struct {
	ReturnURI string `json:"return_uri"`
	State     string `json:"state"`
}

func (Onboarding) String() string     { return "cloudprint.Onboarding{redacted}" }
func (o Onboarding) GoString() string { return o.String() }

func (o Onboarding) validate(key string) error {
	if !validKey(key, 200) {
		return invalid("managed operations require a valid idempotency key")
	}
	if !validState(o.State, 512) {
		return invalid("invalid onboarding state")
	}
	return callbackURL(o.ReturnURI, false, "result", "state", "agent_id")
}

// CreateInvitationRequest creates an additional or replacement invitation.
type CreateInvitationRequest struct {
	Name                 string     `json:"name,omitempty"`
	Onboarding           Onboarding `json:"agent_onboarding"`
	ReplacesEnrollmentID string     `json:"replaces_enrollment_id,omitempty"`
	IdempotencyKey       string     `json:"-"`
}

func (i IssuedInvitation) valid() bool {
	return canonical(i.ID) != "" && i.Status == InvitationPending && !i.ExpiresAt.IsZero() && i.OnboardingURL.Value() != ""
}

func (i Invitation) valid() bool {
	return canonical(i.ID) != "" && i.Status != "" && (i.AgentID == nil || canonical(*i.AgentID) != "") && (i.Status != InvitationClaimed || i.AgentID != nil)
}

// Invitations manages setup attempts for one customer relationship.
type Invitations struct {
	app *Application
	id  string
}

// Invitations scopes invitation operations to a relationship. Each method
// validates the relationship ID before making a request.
func (m ManagedAccounts) Invitations(relationshipID string) Invitations {
	return Invitations{app: m.app, id: canonical(relationshipID)}
}

func (i Invitations) path() string { return accountsPath + "/" + i.id + "/agent-enrollments" }

// Create invites another computer or replaces a pending invitation.
func (i Invitations) Create(ctx context.Context, in CreateInvitationRequest) (*IssuedInvitation, error) {
	if i.id == "" {
		return nil, invalid("invalid relationship ID")
	}
	if err := in.Onboarding.validate(in.IdempotencyKey); err != nil {
		return nil, err
	}
	if in.Name != "" && !validText(in.Name, 255) {
		return nil, invalid("invalid computer name")
	}
	if in.ReplacesEnrollmentID != "" {
		in.ReplacesEnrollmentID = canonical(in.ReplacesEnrollmentID)
		if in.ReplacesEnrollmentID == "" {
			return nil, invalid("invalid replacement enrollment ID")
		}
	}
	r, err := post(i.path(), in, in.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	return fetch[IssuedInvitation](ctx, i.app, r)
}

// List returns a page of invitations without secret links.
func (i Invitations) List(ctx context.Context, opts ListOptions) (*Page[Invitation], error) {
	if i.id == "" {
		return nil, invalid("invalid relationship ID")
	}
	return list[Invitation](ctx, i.app, get(i.path()), "data", opts)
}

// Get checks the enrollment for one specific invitation.
func (i Invitations) Get(ctx context.Context, enrollmentID string) (*Invitation, error) {
	id := canonical(enrollmentID)
	if i.id == "" || id == "" {
		return nil, invalid("invalid relationship or enrollment ID")
	}
	result, err := fetch[Invitation](ctx, i.app, get(i.path()+"/"+id))
	if err == nil && canonical(result.ID) != id {
		return nil, ErrInvalidResponse
	}
	return result, err
}

// Revoke cancels an unclaimed invitation.
func (i Invitations) Revoke(ctx context.Context, enrollmentID string) error {
	id := canonical(enrollmentID)
	if i.id == "" || id == "" {
		return invalid("invalid relationship or enrollment ID")
	}
	return i.app.do(ctx, request{method: http.MethodDelete, path: i.path() + "/" + id}, nil)
}
