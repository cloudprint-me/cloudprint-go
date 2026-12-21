package cloudprint

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"sync"
	"time"
)

// Only the framing is buffered. The transport pulls bytes directly from src.
type multipartUpload struct {
	prefix, suffix []byte
	src            io.Reader
	seeker         io.Seeker
	start          int64
	opened         bool
}

func (u *multipartUpload) open(ctx context.Context, deadline time.Time) (*uploadBody, error) {
	if u.opened {
		if u.seeker == nil {
			return nil, invalid("upload cannot be replayed")
		}
		pos, err := u.seeker.Seek(u.start, io.SeekStart)
		if err != nil {
			return nil, &failure{errFile, err}
		}
		if pos != u.start {
			return nil, errFile
		}
	} else if s, ok := u.src.(io.Seeker); ok {
		if pos, err := s.Seek(0, io.SeekCurrent); err == nil {
			u.seeker = s
			u.start = pos
		}
	}
	// Seek may have consumed the upload timeout before the first read.
	stream := io.MultiReader(bytes.NewReader(u.prefix), u.src, bytes.NewReader(u.suffix))
	reader := contextReader{ctx: ctx, src: stream, deadline: deadline}
	if err := reader.check(); err != nil {
		return nil, err
	}
	u.opened = true
	return &uploadBody{reader: reader}, nil
}

type uploadBody struct {
	mu     sync.Mutex
	reader io.Reader
}

func (b *uploadBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reader == nil {
		return 0, io.ErrClosedPipe
	}
	return b.reader.Read(p)
}

func (b *uploadBody) Close() error {
	b.mu.Lock()
	b.reader = nil
	b.mu.Unlock()
	return nil
}

func (d Document) valid() bool {
	return canonical(d.ID) != "" && d.SizeBytes > 0
}

// Upload streams src from its current position. The caller retains ownership
// and must close it if necessary. Only a seekable input can be replayed after
// a 401. Supply a context-aware reader if Read or Seek may block indefinitely.
// Cancellation is checked between reads and cannot interrupt an arbitrary Read.
func (c *Client) Upload(ctx context.Context, src io.Reader, doc DocumentOptions) (*Document, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if src == nil || !validFilename(doc.Filename) {
		return nil, invalid("expected a reader and a document filename")
	}
	format, err := doc.Language.format()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if err := w.WriteField("document_format", string(format)); err != nil {
		return nil, err
	}
	if doc.Language != "" {
		if err := w.WriteField("document_raw_language", string(doc.Language)); err != nil {
			return nil, err
		}
	}
	if _, err := w.CreateFormFile("file", doc.Filename); err != nil {
		return nil, err
	}
	split := buf.Len()
	if err := w.Close(); err != nil {
		return nil, err
	}
	upload := &multipartUpload{prefix: buf.Bytes()[:split], suffix: buf.Bytes()[split:], src: src}
	result, err := fetch[Document](ctx, c, request{method: http.MethodPost, path: "/api/v1/documents", contentType: w.FormDataContentType(), upload: upload})
	if err == nil && !doc.Language.matches(result.DocumentFormat, result.RawLanguage) {
		return nil, ErrInvalidResponse
	}
	return result, err
}
