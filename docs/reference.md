# Go SDK reference

## Account clients

![Install CloudPrint Agent, link the computer to your account and select a printer.](https://raw.githubusercontent.com/cloudprint-me/.github/main/assets/agent-setup.jpg)

[Connect a printer](https://cloudprint.me/docs/getting-started/) and [configure an Account API Client](https://github.com/cloudprint-me/cloudprint-go/blob/main/README.md#getting-started).

Reuse a client across goroutines. Keep a separate client for each credential, installation and permission set. Pass an explicit least-privilege list when creating it. A nil list requests all granted permissions. An empty non-nil list is invalid.

### Use an existing access token

If another service handles token issuance, pass the token without the `Bearer` prefix. Create a new client when the token changes. This client makes no OAuth calls and returns a 401 immediately. `AccessToken` returns a copy with only `Value()` populated. Use `Me` to check the actual identity against your trusted account mapping.

```go
package integration

import (
	"net/http"
	"time"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func WithToken(token string) (*cp.Client, error) {
	return cp.NewClientWithToken(token, cp.Options{
		HTTPClient: &http.Client{Timeout: 20 * time.Second},
	})
}
```

## Public installer downloads

Select a release and installer for the target system. Keep the context alive and close the returned stream. Write to a temporary file and publish it only after checking size and SHA-256.

```go
package integration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func Download(ctx context.Context, downloads *cp.Downloads, item cp.Installer, dst io.Writer) error {
	src, err := downloads.Download(ctx, item.Filename)
	if err != nil {
		return err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, hash), src)
	closeErr := src.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if n != item.SizeBytes || hex.EncodeToString(hash.Sum(nil)) != item.SHA256 {
		return errors.New("installer verification failed")
	}
	return nil
}

func Catalog(ctx context.Context) (*cp.ReleaseCatalog, error) {
	downloads, err := cp.NewDownloads(cp.Options{})
	if err != nil {
		return nil, err
	}
	return downloads.Releases(ctx)
}
```

## Resource guide

| Receiver | Methods |
| --- | --- |
| `*Client` | `Me`, `AccessToken`, `ListAgents`, `AllAgents`, `ListPrinters`, `AllPrinters`, `Upload`, `PrintJobs` |
| `client.PrintJobs()` | `Create`, `FromBase64`, `FromFile`, `FromURL`, `Get`, `List`, `All` |
| `*Application` | `AuthorizationURL`, `Installation`, `ManagedAccounts`, `Usage` (YYYY-MM or empty for current month) |
| `app.ManagedAccounts()` | `Create`, `Get`, `List`, `All`, `Suspend`, `Resume`, `Close` (permanent), `Invitations`, `ListAgents`, `AllAgents`, `RevokeAgent` |
| `accounts.Invitations(relationshipID)` | `Create`, `Get`, `List`, `All`, `Revoke` |
| `*Downloads` | `Releases`, `Download` |

## API and account URLs

The SDK sends requests to `https://public-api.cloudprint.me` by default. You can point `Options.APIBaseURL` at an HTTPS gateway with a custom port. The Developer Application JWT audience (`aud`) still uses the default origin. `Options.AccountBaseURL` controls browser consent only.

For an independent environment, set `Options.AudienceOrigin` to its HTTPS origin and use that environment's signing keys. The SDK appends the Partner API or installation token path.

Load these addresses only from trusted configuration. Never accept them from end users. The gateway receives signed JWTs and access tokens.

## Timeouts and errors

Set a context deadline for the whole operation, including token acquisition and streams. `Options{}` uses a 60-second timeout per HTTP exchange. `Options.HTTPClient` supplies your own timeout and trusted transport. The SDK copies the client, disables cookies and redirects, and shares the transport. Use a transport that respects context cancellation, never logs credentials and never retries writes on its own.

Uploads check cancellation and the HTTP timeout after seeking and between reads. Installer downloads check both between reads. A context cannot interrupt an arbitrary blocking `Read` or `Seek`. Use a source that observes the same context or arrange for its owner to unblock it. JSON responses are limited to 16 MiB. Installer downloads stream directly.

```go
package integration

import (
	"context"
	"errors"
	"log"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func CheckJob(ctx context.Context, client *cp.Client, requestID, jobID string) (*cp.PrintJob, error) {
	job, err := client.PrintJobs().Get(cp.WithRequestID(ctx, requestID), jobID)
	var apiErr *cp.APIError
	switch {
	case errors.As(err, &apiErr):
		log.Printf("CloudPrint HTTP %d code=%s request=%s", apiErr.StatusCode, apiErr.Code, apiErr.RequestID)
		if apiErr.RetryAfter != nil {
			log.Printf("Wait at least %s", *apiErr.RetryAfter)
		}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		log.Print("CloudPrint request interrupted")
	}
	return job, err
}
```

- OAuth and installation clients cache their own tokens, refreshing within 30 seconds of expiry. Concurrent requests share an in-flight exchange. The SDK checks installation, account and requested permissions before using a token. If no expected account ID is supplied, the first installation token pins it for later refreshes.
- A Print API HTTP 401 invalidates a refreshable token. The SDK retries once with a fresh token and the same key and payload when the body is reproducible. Upload replay requires a successful seek to the original position. Fixed tokens, OAuth, management and token issuance calls have no SDK retries.
- `errors.Is` distinguishes `ErrInvalidArgument`, `ErrInvalidResponse` and `ErrTransport`. After a timeout, cancellation, unreadable response or transport failure, a write may already have succeeded. Recover with the stored key and identical payload. Never automatically resubmit an unkeyed print.
- Investigate 409 conflicts. Correct 422 inputs. Respect `RetryAfter` for 429 and use bounded backoff for retryable reads. Keep caller request IDs nonsecret. Avoid logging raw requests, unwrapped transport errors, tokens, private URLs, callback parameters and document contents.

## Offline examples

Run the [offline demo](https://github.com/cloudprint-me/cloudprint-go/blob/main/examples/main.go) from a Go module that has the SDK installed.

```sh
go run github.com/cloudprint-me/cloudprint-go/examples
```

The demo lists printers, submits a [sample invoice](https://github.com/cloudprint-me/cloudprint-go/blob/main/examples/invoice.pdf), a ZPL label and a URL, checks a job, handles a rate limit and accesses a managed account. The [in-memory transport](https://github.com/cloudprint-me/cloudprint-go/blob/main/examples/offline.go) has no network fallback. The demo reads no credentials and never sends a real print. The first build may download Go dependencies.

## Send a PDF from the command line

**This command submits a real print job.** Follow the [account setup](https://github.com/cloudprint-me/cloudprint-go/blob/main/README.md#getting-started) with `documents:write` and `print_jobs:write`. Set `CLOUDPRINT_PRINTER_ID` to the intended printer ID, `CLOUDPRINT_FILE` to the absolute path of a PDF and `CLOUDPRINT_IDEMPOTENCY_KEY` to a unique key saved for this job.

Check the printer and document before running the [print command](https://github.com/cloudprint-me/cloudprint-go/blob/main/examples/print/main.go).

```sh
go run github.com/cloudprint-me/cloudprint-go/examples/print --send
```

Save the returned job ID. Use it to [check job status](https://github.com/cloudprint-me/cloudprint-go/blob/main/README.md#check-job-status) with `print_jobs:read`.
