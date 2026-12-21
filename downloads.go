package cloudprint

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ReleaseCatalog lists available agent releases.
type ReleaseCatalog struct {
	Available         bool      `json:"available"`
	Channel           *string   `json:"channel"`
	Releases          []Release `json:"releases"`
	UnavailableReason *string   `json:"unavailable_reason"`
}

// Release groups installers for a version and channel.
type Release struct {
	Version     string      `json:"version"`
	Channel     string      `json:"channel"`
	PublishedAt *time.Time  `json:"published_at"`
	Installers  []Installer `json:"installers"`
}

// Installer describes one downloadable package.
type Installer struct {
	Filename              string `json:"filename"`
	Platform              string `json:"platform"`
	Architecture          string `json:"architecture"`
	Format                string `json:"format"`
	SizeBytes             int64  `json:"size_bytes"`
	SHA256                string `json:"sha256"`
	SupportsBrowserLaunch bool   `json:"supports_browser_launch"`
	CompatibilityAlias    bool   `json:"compatibility_alias"`
	DownloadURL           string `json:"download_url"`
}

// Downloads provides unauthenticated access to the agent release catalog.
type Downloads struct{ api *api }

// NewDownloads creates a public download client.
func NewDownloads(opts Options) (*Downloads, error) {
	a, err := newAPI(opts)
	if err != nil {
		return nil, err
	}
	return &Downloads{api: a}, nil
}

// Releases returns the public catalog, including availability and checksums.
func (d *Downloads) Releases(ctx context.Context) (*ReleaseCatalog, error) {
	resp, err := d.api.send(ctx, get("/agent-download-api/v1/releases"), "")
	if err != nil {
		return nil, err
	}
	var catalog ReleaseCatalog
	if err := decode(resp, &catalog); err != nil {
		return nil, err
	}
	if catalog.Releases == nil {
		return nil, ErrInvalidResponse
	}
	return &catalog, nil
}

// Download opens the catalog filename on the configured origin. Keep ctx alive
// until done reading. The caller must close the stream and verify the checksum.
func (d *Downloads) Download(ctx context.Context, filename string) (io.ReadCloser, error) {
	if !validFilename(filename) || strings.Contains(filename, "%") {
		return nil, invalid("invalid installer filename")
	}
	r := get("/agent-download-api/v1/installers/" + url.PathEscape(filename))
	r.download = true
	resp, err := d.api.send(ctx, r, "")
	if err != nil {
		return nil, err
	}
	// Some proxies serve an error page with HTTP 200. The catalog also
	// contains platform-specific packages and shell scripts.
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK || media == "text/html" || media == "application/json" || strings.HasSuffix(media, "+json") {
		closeBody(resp.Body)
		return nil, ErrInvalidResponse
	}
	return resp.Body, nil
}
