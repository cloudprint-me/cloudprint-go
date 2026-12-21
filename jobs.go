package cloudprint

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Document identifies an uploaded document.
type Document struct {
	ID               string         `json:"document_id"`
	OriginalFilename string         `json:"original_filename"`
	MIMEType         string         `json:"mime_type"`
	DocumentFormat   DocumentFormat `json:"document_format"`
	RawLanguage      *RawLanguage   `json:"document_raw_language"`
	SizeBytes        int64          `json:"size_bytes"`
}

// PrintOptions controls print settings. Zero values select server defaults.
type PrintOptions struct {
	Copies         int         `json:"copies,omitempty"`
	Intent         PrintIntent `json:"intent,omitempty"`
	ColorMode      ColorMode   `json:"color_mode,omitempty"`
	DuplexMode     DuplexMode  `json:"duplex_mode,omitempty"`
	MediaWidthMM   *float64    `json:"media_width_mm,omitempty"`
	MediaHeightMM  *float64    `json:"media_height_mm,omitempty"`
	DPI            *int        `json:"dpi,omitempty"`
	ScaleMode      ScaleMode   `json:"scale_mode,omitempty"`
	Orientation    Orientation `json:"orientation,omitempty"`
	OffsetXMM      float64     `json:"offset_x_mm,omitempty"`
	OffsetYMM      float64     `json:"offset_y_mm,omitempty"`
	MarginTopMM    float64     `json:"margin_top_mm,omitempty"`
	MarginRightMM  float64     `json:"margin_right_mm,omitempty"`
	MarginBottomMM float64     `json:"margin_bottom_mm,omitempty"`
	MarginLeftMM   float64     `json:"margin_left_mm,omitempty"`
}

// PrintJob reports the current job status and print settings.
type PrintJob struct {
	ID               string         `json:"print_job_id"`
	DocumentID       string         `json:"document_id"`
	DocumentMIMEType string         `json:"document_mime_type"`
	DocumentFormat   DocumentFormat `json:"document_format"`
	RawLanguage      *RawLanguage   `json:"document_raw_language"`
	PrinterID        string         `json:"printer_id"`
	Status           PrintJobStatus `json:"status"`
	CreatedAt        time.Time      `json:"created_at"`
	ReservedAt       *time.Time     `json:"reserved_at"`
	StartedAt        *time.Time     `json:"started_at"`
	CompletedAt      *time.Time     `json:"completed_at"`
	FailureReason    *string        `json:"failure_reason"`
	PrintOptions
}

// PrintJobStatus is the server-reported lifecycle state of a print job.
type PrintJobStatus string

const (
	JobPending   PrintJobStatus = "pending"
	JobReserved  PrintJobStatus = "reserved"
	JobPrinting  PrintJobStatus = "printing"
	JobPrinted   PrintJobStatus = "printed"
	JobFailed    PrintJobStatus = "failed"
	JobCancelled PrintJobStatus = "cancelled"
)

// Terminal reports whether the job is finished. Printed means handoff to
// the operating system's print queue, not proof of physical output.
func (s PrintJobStatus) Terminal() bool {
	return s == JobPrinted || s == JobFailed || s == JobCancelled
}

// PrintRequest identifies one intended print. Persist a unique IdempotencyKey
// before submission and reuse it only for an exact retry. Empty omits the header.
type PrintRequest struct {
	PrinterID      string
	IdempotencyKey string
	Options        PrintOptions
}

// DocumentOptions describes an inline or uploaded document. Omit Language
// for PDF. Filename is required for multipart uploads.
type DocumentOptions struct {
	Filename string
	Language RawLanguage
}

type jobPayload struct {
	PrinterID  string         `json:"printer_id"`
	DocumentID string         `json:"document_id,omitempty"`
	Base64     string         `json:"document_base64,omitempty"`
	URL        string         `json:"document_url,omitempty"`
	Filename   string         `json:"document_filename,omitempty"`
	Format     DocumentFormat `json:"document_format,omitempty"`
	Language   RawLanguage    `json:"document_raw_language,omitempty"`
	PrintOptions
}

// PrintJobs submits and tracks jobs in one account.
type PrintJobs struct{ client *Client }

// PrintJobs returns the job operations for this client.
func (c *Client) PrintJobs() PrintJobs { return PrintJobs{client: c} }

const jobsPath = "/api/v1/print-jobs"

func (j PrintJob) valid() bool {
	return canonical(j.ID) != "" && canonical(j.PrinterID) != "" && canonical(j.DocumentID) != "" && j.Status != ""
}

func (in PrintRequest) validate() error {
	if canonical(in.PrinterID) == "" {
		return invalid("invalid printer ID")
	}
	if in.IdempotencyKey != "" && !validKey(in.IdempotencyKey, 128) {
		return invalid("invalid print idempotency key")
	}
	return in.Options.validate()
}

func (j PrintJobs) submit(ctx context.Context, in PrintRequest, path string, payload jobPayload) (*PrintJob, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if err := in.validate(); err != nil {
		return nil, err
	}
	if payload.DocumentID == "" {
		format, err := payload.Language.format()
		if err != nil {
			return nil, err
		}
		payload.Format = format
		if payload.Filename != "" && !validFilename(payload.Filename) {
			return nil, invalid("invalid document filename")
		}
	}
	payload.PrinterID = canonical(in.PrinterID)
	payload.PrintOptions = in.Options
	r, err := post(jobsPath+path, payload, in.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	job, err := fetch[PrintJob](ctx, j.client, r)
	if err != nil {
		return nil, err
	}
	if canonical(job.PrinterID) != payload.PrinterID || (payload.DocumentID != "" && canonical(job.DocumentID) != payload.DocumentID) {
		return nil, ErrInvalidResponse
	}
	if payload.DocumentID == "" && !payload.Language.matches(job.DocumentFormat, job.RawLanguage) {
		return nil, ErrInvalidResponse
	}
	return job, nil
}

// Create prints a previously uploaded document by ID.
func (j PrintJobs) Create(ctx context.Context, in PrintRequest, documentID string) (*PrintJob, error) {
	id := canonical(documentID)
	if id == "" {
		return nil, invalid("invalid document ID")
	}
	return j.submit(ctx, in, "", jobPayload{DocumentID: id})
}

// FromBase64 prints a standard padded Base64 document, ignoring ASCII whitespace.
func (j PrintJobs) FromBase64(ctx context.Context, in PrintRequest, encoded string, doc DocumentOptions) (*PrintJob, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	encoded = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n', '\v', '\f':
			return -1
		}
		return r
	}, encoded)
	if encoded == "" {
		return nil, invalid("invalid Base64 document")
	}
	if _, err := base64.StdEncoding.Strict().DecodeString(encoded); err != nil {
		return nil, invalid("invalid Base64 document")
	}
	return j.submit(ctx, in, "/from-base64", jobPayload{Base64: encoded, Filename: doc.Filename, Language: doc.Language})
}

// FromURL asks CloudPrint to retrieve a document over public HTTPS on port 443.
func (j PrintJobs) FromURL(ctx context.Context, in PrintRequest, documentURL string, doc DocumentOptions) (*PrintJob, error) {
	u, err := parseURL(documentURL, false)
	if err != nil {
		return nil, err
	}
	if port := u.Port(); port != "" && port != "443" {
		return nil, invalid("document URL must use HTTPS port 443")
	}
	return j.submit(ctx, in, "/from-url", jobPayload{URL: documentURL, Filename: doc.Filename, Language: doc.Language})
}

var errFile = errors.New("cloudprint: could not read document")

// FromFile reads a regular file of up to 32 MiB into memory, closes it and
// sends one Base64 request. Use Client.Upload for streaming.
func (j PrintJobs) FromFile(ctx context.Context, in PrintRequest, path string, language RawLanguage) (*PrintJob, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if err := in.validate(); err != nil {
		return nil, err
	}
	if _, err := language.format(); err != nil {
		return nil, err
	}
	const limit = 32 << 20
	info, err := os.Stat(path)
	if err != nil {
		return nil, &failure{errFile, err}
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, invalid("expected a regular file up to 32 MiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, &failure{errFile, err}
	}
	data, err := io.ReadAll(io.LimitReader(contextReader{ctx: ctx, src: f}, limit+1))
	closeErr := f.Close()
	if err != nil {
		return nil, &failure{errFile, err}
	}
	if closeErr != nil {
		return nil, &failure{errFile, closeErr}
	}
	if len(data) == 0 || len(data) > limit {
		return nil, invalid("expected a non-empty document up to 32 MiB")
	}
	return j.submit(ctx, in, "/from-base64", jobPayload{Base64: base64.StdEncoding.EncodeToString(data), Filename: filepath.Base(path), Language: language})
}

// Get looks up one print job.
func (j PrintJobs) Get(ctx context.Context, id string) (*PrintJob, error) {
	id = canonical(id)
	if id == "" {
		return nil, invalid("invalid print job ID")
	}
	result, err := fetch[PrintJob](ctx, j.client, get(jobsPath+"/"+id))
	if err == nil && canonical(result.ID) != id {
		return nil, ErrInvalidResponse
	}
	return result, err
}

// List returns one page of print jobs.
func (j PrintJobs) List(ctx context.Context, opts ListOptions) (*Page[PrintJob], error) {
	return list[PrintJob](ctx, j.client, get(jobsPath), "print_jobs", opts)
}
