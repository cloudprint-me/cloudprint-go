# Printing with Go

Use an [Account API Client](https://github.com/cloudprint-me/cloudprint-go/blob/main/README.md#getting-started) for your own printers or an [installation client](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/platform.md) for a customer. Pass the client to the functions below.

![Your Go app sends a job to the CloudPrint API. CloudPrint Agent delivers it to the printer.](https://raw.githubusercontent.com/cloudprint-me/.github/main/assets/print-flow.jpg)

## Permissions and pagination

| Task | Permissions |
| --- | --- |
| List printers or computers | `printers:read` or `agents:read` respectively |
| Upload a document | `documents:write` |
| Print an existing document | `print_jobs:write` |
| Print a file, Base64 document or URL | `documents:write` and `print_jobs:write` |
| List or check jobs | `print_jobs:read` |

Use `AllPrinters`, `AllAgents` or a resource's `All` method to range over individual items. The iterator follows cursors on demand. A `break` stops before the next request. An error, cancellation or repeated cursor ends iteration with one error. The limit controls page size. For one page at a time use the corresponding `List` method, pass `*page.NextCursor` unchanged and stop when it is nil.

## Submit and track a job

**The print functions below submit real jobs when called with a live client.** Choose a printer by its stored ID. Check `Status`, `Capabilities`, `Endpoint` and `StatusEvidence` for the selected media and print mode.

**Save a unique idempotency key before each intended print.** Use 1–128 visible ASCII characters without spaces. Reuse that key and the identical payload only to recover the same operation. Give an intentional reprint a new key. Empty print keys omit the header and offer no deduplication.

```go
package integration

import (
	"context"
	"encoding/base64"
	"io"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func Invoice(ctx context.Context, c *cp.Client, printerID, path, key string) (*cp.PrintJob, error) {
	req := cp.PrintRequest{PrinterID: printerID, IdempotencyKey: key,
		Options: cp.PrintOptions{Copies: 1, Intent: cp.IntentInvoice}}
	return c.PrintJobs().FromFile(ctx, req, path, "")
}

func UploadPDF(ctx context.Context, c *cp.Client, src io.Reader) (*cp.Document, error) {
	return c.Upload(ctx, src, cp.DocumentOptions{Filename: "batch.pdf"})
}

func PrintUploaded(ctx context.Context, c *cp.Client, printerID, docID, key string) (*cp.PrintJob, error) {
	req := cp.PrintRequest{PrinterID: printerID, IdempotencyKey: key}
	return c.PrintJobs().Create(ctx, req, docID)
}

func Label(ctx context.Context, c *cp.Client, printerID, key string, zpl []byte) (*cp.PrintJob, error) {
	req := cp.PrintRequest{PrinterID: printerID, IdempotencyKey: key,
		Options: cp.PrintOptions{Intent: cp.IntentShippingLabel, DPI: new(203),
			MediaWidthMM: new(58.0), MediaHeightMM: new(40.0)}}
	doc := cp.DocumentOptions{Filename: "label.zpl", Language: cp.ZPL}
	return c.PrintJobs().FromBase64(ctx, req, base64.StdEncoding.EncodeToString(zpl), doc)
}

func Receipt(ctx context.Context, c *cp.Client, printerID, key, publicURL string) (*cp.PrintJob, error) {
	req := cp.PrintRequest{PrinterID: printerID, IdempotencyKey: key}
	return c.PrintJobs().FromURL(ctx, req, publicURL, cp.DocumentOptions{Filename: "receipt.pdf"})
}

func Finished(ctx context.Context, c *cp.Client, jobID string) (bool, error) {
	job, err := c.PrintJobs().Get(ctx, jobID)
	if err != nil {
		return false, err
	}
	return job.Status.Terminal(), nil
}
```

- `FromFile` closes the local file and sends a single Base64 request. It buffers up to 32 MiB of input. The server may apply lower format-specific limits.
- `Upload` streams multipart from the current reader position. You own the reader and close it after the call. Store the returned document ID before printing, then reuse it for recovery. A retry of the upload itself may create another document.
- Filenames can contain up to 255 UTF-8 bytes. `FromBase64` accepts standard padded Base64 with or without line breaks. `FromURL` asks CloudPrint to retrieve an immutable document over public HTTPS on port 443.
- Omit `Language` for PDF. RAW supports `ZPL`, `TSPL`, `CPCL` and `ESCPOS`.
- If an upload or inline print response reports a different format or RAW language, the SDK returns `ErrInvalidResponse`. The server may already have accepted the job. Keep the original idempotency key for recovery.
- `PrintOptions` also supports color, duplex, scale, orientation, margins and offsets in millimeters. Zero copies selects one. Set both media dimensions together.
- Save the job ID. `printed`, `failed` and `cancelled` are terminal. `printed` confirms handoff to the operating system's print queue. Physical output can still fail.

See [timeouts and errors](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/reference.md#timeouts-and-errors) for a job lookup with error handling.
