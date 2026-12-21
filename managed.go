package cloudprint

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ManagedAccount describes a customer relationship. Health is populated on get and list.
type ManagedAccount struct {
	RelationshipID      string               `json:"relationship_id"`
	DeveloperAccountID  string               `json:"developer_account_id"`
	CloudPrintAccountID string               `json:"cloudprint_account_id"`
	ExternalCustomerID  string               `json:"external_customer_id"`
	Name                string               `json:"name"`
	ApplicationID       string               `json:"application_id"`
	InstallationID      *string              `json:"installation_id"`
	EnrollmentID        *string              `json:"agent_enrollment_id"`
	OnboardingExpiresAt *time.Time           `json:"agent_onboarding_expires_at"`
	OnboardingURL       *InvitationURL       `json:"agent_onboarding_url"`
	OnboardingStatus    OnboardingStatus     `json:"onboarding_status"`
	Status              ManagedAccountStatus `json:"status"`
	CreatedAt           time.Time            `json:"created_at"`
	UpdatedAt           time.Time            `json:"updated_at"`
	Health              *AccountHealth       `json:"health,omitempty"`
}

// AccountHealth describes the connected devices in a managed account.
type AccountHealth struct {
	AgentCount         int        `json:"agent_count"`
	OnlineAgentCount   int        `json:"online_agent_count"`
	PrinterCount       int        `json:"printer_count"`
	OnlinePrinterCount int        `json:"online_printer_count"`
	LastSeenAt         *time.Time `json:"last_seen_at"`
}

// ManagedAgent is a computer in a managed account.
type ManagedAgent struct {
	ID              string      `json:"agent_id"`
	Name            string      `json:"name"`
	Status          AgentStatus `json:"status"`
	AgentInstanceID *string     `json:"agent_instance_id"`
	Hostname        *string     `json:"hostname"`
	Version         *string     `json:"version"`
	LastSeenAt      *time.Time  `json:"last_seen_at"`
	CreatedAt       *time.Time  `json:"created_at"`
	RevokedAt       *time.Time  `json:"revoked_at"`
}

// IssuedInvitation contains a one-time link for connecting a computer.
type IssuedInvitation struct {
	ID            string           `json:"agent_enrollment_id"`
	ExpiresAt     time.Time        `json:"expires_at"`
	OnboardingURL InvitationURL    `json:"agent_onboarding_url"`
	Status        InvitationStatus `json:"status"`
}

// Invitation reports the status of an individual setup attempt.
type Invitation struct {
	ID        string           `json:"agent_enrollment_id"`
	Name      string           `json:"name"`
	Status    InvitationStatus `json:"status"`
	ExpiresAt time.Time        `json:"expires_at"`
	CreatedAt time.Time        `json:"created_at"`
	AgentID   *string          `json:"agent_id"`
	ClaimedAt *time.Time       `json:"claimed_at"`
	RevokedAt *time.Time       `json:"revoked_at"`
}

// Usage reports aggregate application activity for a month.
type Usage struct {
	Period          string    `json:"period"`
	StartsAt        time.Time `json:"starts_at"`
	EndsAt          time.Time `json:"ends_at"`
	ManagedAccounts int       `json:"managed_accounts"`
	ActiveAgents    int       `json:"active_agents"`
	PrintJobs       int       `json:"print_jobs"`
}

// ManagedAccountStatus describes the customer relationship lifecycle.
type ManagedAccountStatus string

const (
	AccountProvisioning ManagedAccountStatus = "provisioning"
	AccountActive       ManagedAccountStatus = "active"
	AccountSuspended    ManagedAccountStatus = "suspended"
	AccountClosed       ManagedAccountStatus = "closed"
)

// OnboardingStatus tracks account setup separately from printer availability.
type OnboardingStatus string

const (
	OnboardingProvisioning OnboardingStatus = "provisioning"
	OnboardingWaiting      OnboardingStatus = "waiting_for_agent"
	OnboardingReady        OnboardingStatus = "ready"
	OnboardingFailed       OnboardingStatus = "failed"
)

// ReadyToPrint checks account health. Get or list the account to refresh it,
// then check the selected printer before submitting a job.
func (m ManagedAccount) ReadyToPrint() bool {
	return m.Status == AccountActive && m.Health != nil && m.Health.OnlineAgentCount > 0 && m.Health.OnlinePrinterCount > 0
}

func (m ManagedAccount) valid() bool {
	return canonical(m.RelationshipID) != "" && canonical(m.CloudPrintAccountID) != "" && m.ExternalCustomerID != "" && m.Status != "" &&
		(m.InstallationID == nil || canonical(*m.InstallationID) != "") && (m.EnrollmentID == nil || canonical(*m.EnrollmentID) != "")
}

func (m ManagedAgent) valid() bool { return canonical(m.ID) != "" && m.Status != "" }

// ManagedAccounts manages customer relationships for an application.
type ManagedAccounts struct{ app *Application }

const accountsPath = partnerPath + "/accounts"

// ManagedAccounts returns the management operations for this application.
func (a *Application) ManagedAccounts() ManagedAccounts { return ManagedAccounts{app: a} }

func (u Usage) valid() bool { return u.Period != "" && !u.StartsAt.IsZero() && !u.EndsAt.IsZero() }

// Usage returns monthly operational counters. Use YYYY-MM or an empty string
// for the current period.
func (a *Application) Usage(ctx context.Context, period string) (*Usage, error) {
	r := get(partnerPath + "/usage")
	if period != "" {
		if _, err := time.Parse("2006-01", period); err != nil {
			return nil, invalid("expected usage period YYYY-MM")
		}
		r.query = url.Values{"period": {period}}
	}
	usage, err := fetch[Usage](ctx, a, r)
	if err != nil {
		return nil, err
	}
	if period != "" && usage.Period != period {
		return nil, ErrInvalidResponse
	}
	return usage, nil
}

// CreateAccountRequest provisions a managed account and its first invitation.
// Persist the full request securely for exact retries with the same key.
type CreateAccountRequest struct {
	ExternalCustomerID string       `json:"external_customer_id"`
	Name               string       `json:"name"`
	Permissions        []Permission `json:"permissions,omitempty"`
	Onboarding         Onboarding   `json:"agent_onboarding"`
	IdempotencyKey     string       `json:"-"`
}

// Create provisions a customer and returns the initial invitation when issued.
func (m ManagedAccounts) Create(ctx context.Context, in CreateAccountRequest) (*ManagedAccount, error) {
	if !validText(in.ExternalCustomerID, 160) || !validText(in.Name, 120) {
		return nil, invalid("invalid customer ID or name")
	}
	if err := in.Onboarding.validate(in.IdempotencyKey); err != nil {
		return nil, err
	}
	p, err := permissions(in.Permissions)
	if err != nil {
		return nil, err
	}
	in.Permissions = p
	r, err := post(accountsPath, in, in.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	account, err := fetch[ManagedAccount](ctx, m.app, r)
	if err == nil && account.ExternalCustomerID != strings.Trim(in.ExternalCustomerID, " ") {
		return nil, ErrInvalidResponse
	}
	return account, err
}

// AccountListOptions selects a page or an exact external customer lookup.
// A customer lookup cannot include a cursor.
type AccountListOptions struct {
	Limit              int
	Cursor             string
	ExternalCustomerID string
}

// List retrieves managed accounts with device health.
func (m ManagedAccounts) List(ctx context.Context, opts AccountListOptions) (*Page[ManagedAccount], error) {
	r := get(accountsPath)
	if opts.Cursor != "" && canonical(opts.Cursor) == "" {
		return nil, invalid("invalid relationship cursor")
	}
	if opts.ExternalCustomerID != "" {
		if opts.Cursor != "" || !validText(opts.ExternalCustomerID, 160) {
			return nil, invalid("customer lookup requires a customer ID and no cursor")
		}
		r.query = url.Values{"external_customer_id": {opts.ExternalCustomerID}}
	}
	page, err := list[ManagedAccount](ctx, m.app, r, "data", ListOptions{Limit: opts.Limit, Cursor: opts.Cursor})
	if err != nil {
		return nil, err
	}
	if opts.ExternalCustomerID != "" && (len(page.Items) > 1 || page.NextCursor != nil) {
		return nil, ErrInvalidResponse
	}
	if next := page.NextCursor; next != nil && (canonical(*next) == "" || strings.EqualFold(*next, opts.Cursor)) {
		return nil, ErrInvalidResponse
	}
	for _, item := range page.Items {
		if item.Health == nil || (opts.ExternalCustomerID != "" && item.ExternalCustomerID != strings.Trim(opts.ExternalCustomerID, " ")) {
			return nil, ErrInvalidResponse
		}
	}
	return page, nil
}

// Get refreshes a relationship, including its current device health.
func (m ManagedAccounts) Get(ctx context.Context, relationshipID string) (*ManagedAccount, error) {
	return m.account(ctx, relationshipID, "")
}

// Suspend temporarily disables the customer relationship.
func (m ManagedAccounts) Suspend(ctx context.Context, relationshipID string) (*ManagedAccount, error) {
	return m.account(ctx, relationshipID, "suspend")
}

// Resume reactivates a suspended relationship.
func (m ManagedAccounts) Resume(ctx context.Context, relationshipID string) (*ManagedAccount, error) {
	return m.account(ctx, relationshipID, "resume")
}

// Close permanently closes the customer relationship.
func (m ManagedAccounts) Close(ctx context.Context, relationshipID string) (*ManagedAccount, error) {
	return m.account(ctx, relationshipID, "close")
}

func (m ManagedAccounts) account(ctx context.Context, id, action string) (*ManagedAccount, error) {
	id = canonical(id)
	if id == "" {
		return nil, invalid("invalid relationship ID")
	}
	r := get(accountsPath + "/" + id)
	if action != "" {
		r.method = http.MethodPost
		r.path += "/" + action
	}
	result, err := fetch[ManagedAccount](ctx, m.app, r)
	if err != nil {
		return nil, err
	}
	if canonical(result.RelationshipID) != id || (action == "" && result.Health == nil) {
		return nil, ErrInvalidResponse
	}
	return result, nil
}

// ListAgents returns computers associated with a managed relationship.
func (m ManagedAccounts) ListAgents(ctx context.Context, relationshipID string, opts ListOptions) (*Page[ManagedAgent], error) {
	id := canonical(relationshipID)
	if id == "" {
		return nil, invalid("invalid relationship ID")
	}
	return list[ManagedAgent](ctx, m.app, get(accountsPath+"/"+id+"/agents"), "data", opts)
}

// RevokeAgent revokes a connected computer in the selected relationship.
func (m ManagedAccounts) RevokeAgent(ctx context.Context, relationshipID, agentID string) error {
	id, agent := canonical(relationshipID), canonical(agentID)
	if id == "" || agent == "" {
		return invalid("invalid relationship or agent ID")
	}
	return m.app.do(ctx, request{method: http.MethodDelete, path: accountsPath + "/" + id + "/agents/" + agent}, nil)
}
