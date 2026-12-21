package cloudprint

import (
	"context"
	"time"
)

// AccountContext describes the authenticated account and its effective access.
type AccountContext struct {
	AccountID         string       `json:"account_id"`
	AccountName       string       `json:"account_name"`
	ClientAppID       *string      `json:"client_app_id"`
	ClientAppName     *string      `json:"client_app_name"`
	ApplicationID     *string      `json:"application_id"`
	ApplicationName   *string      `json:"application_name"`
	AuthorizationMode string       `json:"authorization_mode"`
	InstallationID    *string      `json:"installation_id"`
	Scopes            []Permission `json:"scopes"`
	Permissions       []Permission `json:"permissions"`
}

// Agent is a computer connected to the account.
type Agent struct {
	ID              string      `json:"agent_id"`
	Name            string      `json:"name"`
	Status          AgentStatus `json:"status"`
	AgentInstanceID *string     `json:"agent_instance_id"`
	Hostname        *string     `json:"hostname"`
	Version         *string     `json:"version"`
	BuildFlavor     string      `json:"build_flavor"`
	Update          AgentUpdate `json:"update"`
	LastSeenAt      *time.Time  `json:"last_seen_at"`
}

// AgentUpdate describes software updates available for an agent.
type AgentUpdate struct {
	Status                  string  `json:"status"`
	CurrentVersion          *string `json:"current_version"`
	LatestVersion           *string `json:"latest_version"`
	LatestUpdateVersion     *string `json:"latest_update_version"`
	LatestCommit            *string `json:"latest_commit"`
	MinimumSupportedVersion *string `json:"minimum_supported_version"`
	Channel                 string  `json:"channel"`
	Required                bool    `json:"required"`
}

// Printer is a printer reported by an agent.
type Printer struct {
	ID              string                `json:"printer_id"`
	AgentID         string                `json:"agent_id"`
	LocalIdentifier string                `json:"local_identifier"`
	Name            string                `json:"name"`
	Status          PrinterStatus         `json:"status"`
	LastSeenAt      *time.Time            `json:"last_seen_at"`
	AgentName       *string               `json:"agent_name"`
	AgentHostname   *string               `json:"agent_hostname"`
	AgentStatus     *AgentStatus          `json:"agent_status"`
	AgentLastSeenAt *time.Time            `json:"agent_last_seen_at"`
	Capabilities    PrinterCapabilities   `json:"capabilities"`
	Endpoint        PrinterEndpoint       `json:"endpoint"`
	StatusEvidence  PrinterStatusEvidence `json:"status_evidence"`
}

// PrinterCapabilities describes supported print features and media.
type PrinterCapabilities struct {
	Backend               string            `json:"backend"`
	LanguageProfiles      []LanguageProfile `json:"language_profiles"`
	SupportsCustomMedia   bool              `json:"supports_custom_media"`
	SupportsOrientation   bool              `json:"supports_orientation"`
	SupportsCopies        bool              `json:"supports_copies"`
	SupportsDuplex        bool              `json:"supports_duplex"`
	SupportsColor         bool              `json:"supports_color"`
	SupportsScaling       bool              `json:"supports_scaling"`
	SupportsOffsets       bool              `json:"supports_offsets"`
	SupportsPrintableArea bool              `json:"supports_printable_area"`
	SupportedDPI          []int             `json:"supported_dpi"`
	SupportedMediaSizes   []MediaSize       `json:"supported_media_sizes"`
	SupportedFeedTypes    []string          `json:"supported_feed_types"`
	DarknessMin           *int              `json:"darkness_min"`
	DarknessMax           *int              `json:"darkness_max"`
	SpeedMin              *int              `json:"speed_min"`
	SpeedMax              *int              `json:"speed_max"`
}

// PrinterEndpoint describes the local print queue and its configuration.
type PrinterEndpoint struct {
	SystemPrintAvailable    bool          `json:"system_print_available"`
	RawPassthroughAvailable bool          `json:"raw_passthrough_available"`
	ConfigurationIssue      *string       `json:"configuration_issue"`
	OS                      *string       `json:"os"`
	DriverName              *string       `json:"driver_name"`
	PortName                *string       `json:"port_name"`
	PrintProcessor          *string       `json:"print_processor"`
	DataType                *string       `json:"data_type"`
	ConnectionType          *string       `json:"connection_type"`
	DefaultMediaProfileID   *string       `json:"default_media_profile_id"`
	DefaultMediaProfile     *MediaProfile `json:"default_media_profile"`
}

// PrinterStatusEvidence explains the reported printer status.
type PrinterStatusEvidence struct {
	Source        string   `json:"source"`
	Reasons       []string `json:"reasons"`
	AcceptingJobs *bool    `json:"accepting_jobs"`
	QueuedJobs    *int     `json:"queued_jobs"`
}

// LanguageProfile describes the supported subset of a RAW language.
type LanguageProfile struct {
	Language            RawLanguage `json:"language"`
	Version             *string     `json:"version"`
	SupportedCommands   []string    `json:"supported_commands"`
	MaxBitmapWidthDots  *int        `json:"max_bitmap_width_dots"`
	MaxBitmapHeightDots *int        `json:"max_bitmap_height_dots"`
	CompressionModes    []string    `json:"compression_modes"`
	Codepage            *string     `json:"codepage"`
}

// MediaSize is a paper or label size in millimeters.
type MediaSize struct {
	WidthMM  float64 `json:"width_mm"`
	HeightMM float64 `json:"height_mm"`
}

// MediaProfile describes the default printer media and settings.
type MediaProfile struct {
	WidthMM     float64     `json:"width_mm"`
	HeightMM    float64     `json:"height_mm"`
	DPI         int         `json:"dpi"`
	Orientation Orientation `json:"orientation"`
	FeedType    *string     `json:"feed_type"`
	Darkness    *int        `json:"darkness"`
	Speed       *int        `json:"speed"`
}

// PrinterStatus reports printer availability.
type PrinterStatus string

const (
	PrinterOnline  PrinterStatus = "online"
	PrinterOffline PrinterStatus = "offline"
	PrinterUnknown PrinterStatus = "unknown"
)

// AgentStatus reports agent availability.
type AgentStatus string

const (
	AgentOnline  AgentStatus = "online"
	AgentOffline AgentStatus = "offline"
	AgentRevoked AgentStatus = "revoked"
)

func (a Agent) valid() bool   { return canonical(a.ID) != "" && a.Status != "" }
func (p Printer) valid() bool { return canonical(p.ID) != "" && p.Status != "" }

func (a AccountContext) valid() bool {
	return canonical(a.AccountID) != "" && a.AuthorizationMode != ""
}

// Me returns the identity and access granted to this client.
func (c *Client) Me(ctx context.Context) (*AccountContext, error) {
	result, err := fetch[AccountContext](ctx, c, get("/api/v1/me"))
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	accountID := c.accountID
	c.mu.Unlock()
	if accountID != "" && accountID != canonical(result.AccountID) {
		return nil, ErrInvalidResponse
	}
	switch result.AuthorizationMode {
	case "app_installation":
		if result.InstallationID == nil || canonical(*result.InstallationID) == "" || (c.fixed == nil && canonical(*result.InstallationID) != c.installationID) {
			return nil, ErrInvalidResponse
		}
	case "client_credentials":
		if c.installationID != "" || result.InstallationID != nil {
			return nil, ErrInvalidResponse
		}
	default:
		return nil, ErrInvalidResponse
	}
	return result, nil
}

// ListAgents returns one page of account agents.
func (c *Client) ListAgents(ctx context.Context, opts ListOptions) (*Page[Agent], error) {
	return list[Agent](ctx, c, get("/api/v1/agents"), "agents", opts)
}

// ListPrinters returns one page of printers with capabilities and status evidence.
func (c *Client) ListPrinters(ctx context.Context, opts ListOptions) (*Page[Printer], error) {
	return list[Printer](ctx, c, get("/api/v1/printers"), "printers", opts)
}
