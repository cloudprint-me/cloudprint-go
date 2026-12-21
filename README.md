<a href="https://cloudprint.me/"><img src="https://raw.githubusercontent.com/cloudprint-me/.github/main/assets/logo.svg" alt="CloudPrint" width="56" height="56"></a>

# CloudPrint SDK for Go

[![Release](https://img.shields.io/github/v/release/cloudprint-me/cloudprint-go)](https://pkg.go.dev/github.com/cloudprint-me/cloudprint-go)
[![Go 1.26+](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/dl/)
[![CI](https://github.com/cloudprint-me/cloudprint-go/actions/workflows/ci.yml/badge.svg?branch=main&event=push)](https://github.com/cloudprint-me/cloudprint-go/actions/workflows/ci.yml?query=branch%3Amain)
[![Coverage 91.4%](https://img.shields.io/badge/coverage-91.4%25-blue)](https://github.com/cloudprint-me/cloudprint-go/actions/workflows/ci.yml?query=branch%3Amain)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](https://github.com/cloudprint-me/cloudprint-go/blob/main/LICENSE)

The official Go SDK for [CloudPrint](https://cloudprint.me/).

Add remote printing to your Go application. Send PDFs, ZPL shipping labels and receipts to local printers through CloudPrint Agent.

[Documentation](https://cloudprint.me/docs/) · [API Reference](https://cloudprint.me/docs/api/v1/) · [Examples](https://github.com/cloudprint-me/cloudprint-go/tree/main/examples)

## Install

Requires Go 1.26 or later. Run this command in your application's module directory.

```sh
go get github.com/cloudprint-me/cloudprint-go
```

## Getting started

[Connect a printer](https://cloudprint.me/docs/getting-started/) with CloudPrint Agent and create an [Account API Client](https://cloudprint.me/docs/api/authentication/) in your CloudPrint account.

Set `CLOUDPRINT_CLIENT_ID` and `CLOUDPRINT_CLIENT_SECRET` on your server. Keep the secret out of source control and logs.

| Scope | Purpose |
| --- | --- |
| `printers:read` | List printers |
| `documents:write` | Submit documents |
| `print_jobs:write` | Send print jobs |
| `print_jobs:read` | Check job status |

Grant and request only the scopes you need. To list printers only, use `[]cp.Permission{cp.PrintersRead}`. The SDK obtains and refreshes access tokens automatically. Reuse the client across goroutines for the same account and permissions.

Each Usage example defines a different `run` function for the same client. Combine the setup below with one example in `main.go` and run `go run main.go`.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func main() {
	client, err := cp.NewClient(
		os.Getenv("CLOUDPRINT_CLIENT_ID"),
		os.Getenv("CLOUDPRINT_CLIENT_SECRET"),
		[]cp.Permission{cp.PrintersRead, cp.DocumentsWrite, cp.PrintJobsWrite, cp.PrintJobsRead},
		cp.Options{},
	)
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	err = run(ctx, client)
	cancel()
	if err != nil {
		log.Fatal(err)
	}
}
```

To explore without credentials or a printer, run `go run github.com/cloudprint-me/cloudprint-go/examples`. This [offline demo](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/reference.md#offline-examples) simulates all API requests.

## Usage

### List your printers

```go
func run(ctx context.Context, client *cp.Client) error {
	for p, err := range client.AllPrinters(ctx, cp.ListOptions{Limit: 50}) {
		if err != nil {
			return err
		}
		agentOnline := p.AgentStatus != nil && *p.AgentStatus == cp.AgentOnline
		fmt.Printf("%s %s %s agent online=%t\n", p.ID, p.Name, p.Status, agentOnline)
	}
	return nil
}
```

Choose an online printer with an online agent. Set `CLOUDPRINT_PRINTER_ID` to its ID.

**Each of the next four examples sends a real print job.** Check the printer and document first. Replace the sample key with a unique key for your job and run only the example you need. Save the returned job ID.

### Print a PDF

Put `invoice.pdf` in your working directory.

```go
func run(ctx context.Context, client *cp.Client) error {
	job, err := client.PrintJobs().FromFile(ctx, cp.PrintRequest{
		PrinterID:      os.Getenv("CLOUDPRINT_PRINTER_ID"),
		IdempotencyKey: "invoice-1042",
	}, "invoice.pdf", "")
	if err != nil {
		return err
	}
	fmt.Println(job.ID)
	return nil
}
```

### Print from a URL

Set `CLOUDPRINT_DOCUMENT_URL` to a public HTTPS URL for a PDF that CloudPrint can fetch over port 443.

```go
func run(ctx context.Context, client *cp.Client) error {
	job, err := client.PrintJobs().FromURL(ctx, cp.PrintRequest{
		PrinterID:      os.Getenv("CLOUDPRINT_PRINTER_ID"),
		IdempotencyKey: "invoice-1043",
	}, os.Getenv("CLOUDPRINT_DOCUMENT_URL"), cp.DocumentOptions{Filename: "invoice.pdf"})
	if err != nil {
		return err
	}
	fmt.Println(job.ID)
	return nil
}
```

### Print a ZPL shipping label

Set `CLOUDPRINT_LABEL_PRINTER_ID` to the ID of a thermal printer that accepts RAW ZPL. Put your carrier's `label.zpl` in your working directory.

```go
func run(ctx context.Context, client *cp.Client) error {
	job, err := client.PrintJobs().FromFile(ctx, cp.PrintRequest{
		PrinterID:      os.Getenv("CLOUDPRINT_LABEL_PRINTER_ID"),
		IdempotencyKey: "label-1042",
	}, "label.zpl", cp.ZPL)
	if err != nil {
		return err
	}
	fmt.Println(job.ID)
	return nil
}
```

CloudPrint supports ZPL, TSPL, CPCL and ESC/POS. Check the printer's `Capabilities.LanguageProfiles` and `Endpoint.RawPassthroughAvailable` before sending RAW data.

### Configure print options

Print two copies of `invoice.pdf` in one job.

```go
func run(ctx context.Context, client *cp.Client) error {
	job, err := client.PrintJobs().FromFile(ctx, cp.PrintRequest{
		PrinterID:      os.Getenv("CLOUDPRINT_PRINTER_ID"),
		IdempotencyKey: "invoice-1044",
		Options:        cp.PrintOptions{Copies: 2},
	}, "invoice.pdf", "")
	if err != nil {
		return err
	}
	fmt.Println(job.ID)
	return nil
}
```

[Print options](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/printing.md#submit-and-track-a-job) include paper size, orientation, resolution, duplex printing, margins and scaling.

### Check job status

Set `CLOUDPRINT_JOB_ID` to the saved job ID. This lookup never resubmits the job.

```go
func run(ctx context.Context, client *cp.Client) error {
	job, err := client.PrintJobs().Get(ctx, os.Getenv("CLOUDPRINT_JOB_ID"))
	if err != nil {
		return err
	}
	fmt.Println(job.Status)
	return nil
}
```

| Status | Meaning |
| --- | --- |
| `pending` | Waiting for CloudPrint Agent |
| `reserved` | An agent has claimed the job |
| `printing` | The agent is processing the job |
| `printed` | The operating system's print queue accepted the job |
| `failed` | Printing failed |
| `cancelled` | The job was cancelled |

A `printed` status does not guarantee physical output.

## Error handling

In your application, use `errors.As` to log the HTTP status and request ID when available. Return the original error to the caller.

```go
package integration

import (
	"context"
	"errors"
	"log"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func CheckJob(ctx context.Context, client *cp.Client, id string) (*cp.PrintJob, error) {
	job, err := client.PrintJobs().Get(ctx, id)
	var apiErr *cp.APIError
	if errors.As(err, &apiErr) {
		log.Printf("CloudPrint HTTP %d request ID %s", apiErr.StatusCode, apiErr.RequestID)
	}
	return job, err
}
```

### Preventing duplicate prints

Store the idempotency key before submitting a job. A timeout can occur after CloudPrint accepts it. Retry with the **same key, printer, document and options**. Keep the file or URL content unchanged. Use a new key for each intentional reprint.

[Errors and retries](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/reference.md#timeouts-and-errors)

## Developer Platform

- [Developer Platform](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/platform.md#connect-an-existing-account) lets customers authorize your application to print through their existing accounts.
- With [Managed Accounts](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/platform.md#managed-accounts), you can create customer accounts and invite customers to connect their computers.

## Documentation

- [Getting started](https://cloudprint.me/docs/getting-started/) · [Authentication](https://cloudprint.me/docs/api/authentication/)
- [Go SDK reference](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/reference.md) · [Printing guide](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/printing.md)
- [API Reference](https://cloudprint.me/docs/api/v1/) · [Runnable examples](https://github.com/cloudprint-me/cloudprint-go/tree/main/examples)

## Support

[Open an issue](https://github.com/cloudprint-me/cloudprint-go/issues) to report a bug or request a feature. Report vulnerabilities privately using our [security policy](https://github.com/cloudprint-me/.github/blob/main/SECURITY.md).

## License

[MIT](https://github.com/cloudprint-me/cloudprint-go/blob/main/LICENSE)
