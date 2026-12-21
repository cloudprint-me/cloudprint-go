package cloudprint_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	cp "github.com/cloudprint-me/cloudprint-go"
)

type seekable struct {
	*strings.Reader
	closed bool
}

func (s *seekable) Close() error { s.closed = true; return nil }

type hookedSeeker struct {
	*strings.Reader
	onSeek func()
}

func (s hookedSeeker) Seek(offset int64, whence int) (int64, error) {
	s.onSeek()
	return s.Reader.Seek(offset, whence)
}

func TestUploadCancelledDuringSeek(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var sent bool
	c := must(cp.NewClientWithToken("token", options(func(*http.Request) (*http.Response, error) {
		sent = true
		return response(403, ""), nil
	})))
	_, err := c.Upload(ctx, hookedSeeker{strings.NewReader("pdf"), cancel}, cp.DocumentOptions{Filename: "bill.pdf"})
	if sent || !errors.Is(err, context.Canceled) {
		t.Fatalf("sent=%v, err=%v", sent, err)
	}
}

func TestUploadTimeoutDuringSeek(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sent bool
		opts := options(func(*http.Request) (*http.Response, error) {
			sent = true
			return response(403, ""), nil
		})
		opts.HTTPClient.Timeout = time.Second
		c := must(cp.NewClientWithToken("token", opts))
		src := hookedSeeker{strings.NewReader("pdf"), func() { time.Sleep(2 * time.Second) }}
		_, err := c.Upload(t.Context(), src, cp.DocumentOptions{Filename: "bill.pdf"})
		if sent || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("sent=%v, err=%v", sent, err)
		}
	})
}

func TestUploadReplayAndOwnership(t *testing.T) {
	for _, replay := range []bool{false, true} {
		src := &seekable{Reader: strings.NewReader("skipPDF bytes")}
		must(src.Seek(4, io.SeekStart))
		nonseek := &trackedBody{Reader: src}
		var input io.Reader = nonseek
		if replay {
			input = src
		}
		var calls, tokens int
		var raw string
		c := account(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/oauth/token" {
				tokens++
				return oauth(tokenName(tokens), 3600), nil
			}
			calls++
			if r.GetBody != nil {
				t.Fatal("automatic replay allowed")
			}
			if calls == 1 && src.Len() != len("PDF bytes") {
				t.Fatal("upload was prebuffered")
			}
			body := string(must(io.ReadAll(r.Body)))
			if !strings.Contains(body, "PDF bytes") || strings.Contains(body, "skip") || !strings.Contains(body, "document_format") || strings.Contains(body, "document_raw_language") {
				t.Error("wrong PDF upload")
			}
			if calls == 1 {
				raw = body
				return response(401, ""), nil
			}
			if raw != body {
				t.Error("multipart changed between attempts")
			}
			return response(201, `{"document_id":"`+documentID+`","size_bytes":9,"document_format":"pdf","document_raw_language":null}`), nil
		})
		doc, err := c.Upload(t.Context(), input, cp.DocumentOptions{Filename: "bill.pdf"})
		if replay {
			if err != nil || calls != 2 || doc.ID != documentID || doc.RawLanguage != nil {
				t.Fatalf("replay failed: %v", err)
			}
		} else {
			var e *cp.APIError
			if !errors.As(err, &e) || e.StatusCode != 401 || calls != 1 || tokens != 1 {
				t.Fatalf("wrong nonseekable replay: %v", err)
			}
			must(c.AccessToken(t.Context()))
			if tokens != 2 {
				t.Error("rejected token remained cached")
			}
		}
		if src.closed || nonseek.closed {
			t.Fatal("SDK closed borrowed reader")
		}
	}
}

type readFunc func([]byte) (int, error)

func (read readFunc) Read(p []byte) (int, error) { return read(p) }

func TestCancelledBeforeIO(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rt := roundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("sent a request after cancellation")
		return nil, nil
	})
	src := readFunc(func([]byte) (int, error) { t.Fatal("read after cancellation"); return 0, nil })
	c := account(rt)
	key, _ := keyPair()
	app := must(cp.NewApplication("app", keyID, key, options(rt)))
	downloads := must(cp.NewDownloads(options(rt)))
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, context.Canceled) {
			t.Errorf("want cancellation, got %v", err)
		}
	}
	_, err := c.Upload(ctx, src, cp.DocumentOptions{Filename: "bill.pdf"})
	check(err)
	_, err = c.PrintJobs().FromFile(ctx, cp.PrintRequest{PrinterID: printerID}, "missing.pdf", "")
	check(err)
	_, err = app.Usage(ctx, "")
	check(err)
	_, err = downloads.Download(ctx, filename)
	check(err)
}

func TestCancelUploadBetweenReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		reads := 0
		src := readFunc(func(p []byte) (int, error) {
			reads++
			if reads > 1 {
				t.Fatal("continued to consume cancelled input")
			}
			cancel()
			return copy(p, "chunk"), nil
		})
		c := account(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/oauth/token" {
				return oauth("token", 3600), nil
			}
			_, err := io.Copy(io.Discard, r.Body)
			return nil, err
		})
		if _, err := c.Upload(ctx, src, cp.DocumentOptions{Filename: "bill.pdf"}); !errors.Is(err, context.Canceled) || reads != 1 {
			t.Fatalf("cancelled stream: %v", err)
		}
	})
}

func TestDownloadStreamLifetime(t *testing.T) {
	body := &trackedBody{Reader: strings.NewReader("binary")}
	opts := options(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" {
			t.Error("credentials on download")
		}
		resp := response(200, "")
		resp.Header.Set("Content-Type", "application/vnd.microsoft.portable-executable")
		resp.Body = body
		return resp, nil
	})
	stream := must(must(cp.NewDownloads(opts)).Download(t.Context(), filename))
	if body.closed || string(must(io.ReadAll(stream))) != "binary" {
		t.Fatal("download closed early")
	}
	if err := stream.Close(); err != nil || !body.closed {
		t.Fatal("caller could not close download")
	}
}

func TestHTTPDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		opts := options(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		opts.HTTPClient.Timeout = 3 * time.Second
		c := must(cp.NewClient("id", "secret", nil, opts))
		if _, err := c.AccessToken(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("deadline not preserved: %v", err)
		}
	})
}

func TestNoReadsAfterReturn(t *testing.T) {
	var body io.Reader
	c := account(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/oauth/token" {
			return oauth("token", 3600), nil
		}
		body = r.Body
		return response(413, ""), nil
	})
	src := readFunc(func([]byte) (int, error) { t.Fatal("read beyond borrowed input lifetime"); return 0, nil })
	if _, err := c.Upload(t.Context(), src, cp.DocumentOptions{Filename: "bill.pdf"}); err == nil {
		t.Fatal("missing error")
	}
	if _, err := io.ReadAll(body); !errors.Is(err, io.ErrClosedPipe) {
		t.Error("body still available")
	}
}

func TestUploadHTTPTimeoutStopsReading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reads := 0
		src := readFunc(func(p []byte) (int, error) {
			reads++
			if reads > 1 {
				return 0, errors.New("source read after timeout")
			}
			time.Sleep(2 * time.Second)
			return copy(p, "data"), nil
		})
		opts := options(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/oauth/token" {
				return oauth("token", 3600), nil
			}
			_, err := io.Copy(io.Discard, r.Body)
			return nil, err
		})
		opts.HTTPClient.Timeout = time.Second
		c := must(cp.NewClient("id", "secret", nil, opts))
		_, err := c.Upload(t.Context(), src, cp.DocumentOptions{Filename: "bill.pdf"})
		if !errors.Is(err, context.DeadlineExceeded) || reads != 1 {
			t.Fatalf("source reads %d after a one-second deadline, error %v", reads, err)
		}
	})
}

func TestDownloadStopsOnCancellation(t *testing.T) {
	body := &trackedBody{Reader: strings.NewReader("buffered")}
	opts := options(func(*http.Request) (*http.Response, error) {
		resp := response(200, "")
		resp.Header.Set("Content-Type", "application/zip")
		resp.Body = body
		return resp, nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	stream := must(must(cp.NewDownloads(opts)).Download(ctx, filename))
	cancel()
	data, err := io.ReadAll(stream)
	if !errors.Is(err, context.Canceled) || len(data) != 0 {
		t.Errorf("read %d bytes after cancellation, error %v", len(data), err)
	}
	if err := stream.Close(); err != nil || !body.closed {
		t.Fatal("cancelled stream did not close")
	}
}

func TestDownloadRejectsErrorPages(t *testing.T) {
	for _, typ := range []string{"text/html; charset=UTF-8", "application/json", "application/problem+json"} {
		body := &trackedBody{Reader: strings.NewReader("error page")}
		opts := options(func(*http.Request) (*http.Response, error) {
			resp := response(200, "")
			resp.Header.Set("Content-Type", typ)
			resp.Body = body
			return resp, nil
		})
		stream, err := must(cp.NewDownloads(opts)).Download(t.Context(), filename)
		if !errors.Is(err, cp.ErrInvalidResponse) || stream != nil || !body.closed {
			t.Errorf("accepted %s as an installer or left it open", typ)
		}
	}
}
