<a href="https://cloudprint.me/"><img src="https://raw.githubusercontent.com/cloudprint-me/.github/main/assets/logo.svg" alt="CloudPrint" width="56" height="56"></a>

# CloudPrint Go SDK

[![CI](https://github.com/cloudprint-me/cloudprint-go/actions/workflows/ci.yml/badge.svg?branch=main&event=push)](https://github.com/cloudprint-me/cloudprint-go/actions/workflows/ci.yml?query=branch%3Amain)
[![Coverage 91.4%](https://img.shields.io/badge/coverage-91.4%25-blue)](https://github.com/cloudprint-me/cloudprint-go/actions/workflows/ci.yml?query=branch%3Amain)
[![Go 1.26+](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/dl/)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](https://github.com/cloudprint-me/cloudprint-go/blob/main/LICENSE)

Print PDFs, labels and receipts on a local printer from a Go server. CloudPrint Agent runs on the computer connected to the printer.

[Documentation](https://cloudprint.me/docs/) · [API reference](https://cloudprint.me/docs/api/v1/) · [Account](https://my.cloudprint.me/) · [Examples](https://github.com/cloudprint-me/cloudprint-go/tree/main/examples)

![Your Go app sends a job to the CloudPrint API. CloudPrint Agent delivers it to the printer.](https://raw.githubusercontent.com/cloudprint-me/.github/main/assets/print-flow.jpg)

## Install

Use Go 1.26 or later. Run this command in your application's module directory, next to `go.mod`.

```sh
go get github.com/cloudprint-me/cloudprint-go@main
```

To try the [offline demo](https://github.com/cloudprint-me/cloudprint-go/blob/main/examples/main.go) without credentials or a printer, run `go run github.com/cloudprint-me/cloudprint-go/examples`. It simulates every API request.

## List your printers

1. [Connect CloudPrint Agent](https://cloudprint.me/docs/getting-started/) on a computer that can already print to your printer.
2. [Create an Account API Client](https://cloudprint.me/docs/api/authentication/) with `printers:read`. Set `CLOUDPRINT_CLIENT_ID` and `CLOUDPRINT_CLIENT_SECRET` on your server. Keep credentials out of source control and logs.
3. Save this as `printers.go` in a new directory within your module and run `go run printers.go` there. It only lists printers.

![Install CloudPrint Agent, link the computer to your account and select a printer.](https://raw.githubusercontent.com/cloudprint-me/.github/main/assets/agent-setup.jpg)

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
		[]cp.Permission{cp.PrintersRead},
		cp.Options{},
	)
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for printer, err := range client.AllPrinters(ctx, cp.ListOptions{Limit: 50}) {
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(printer.ID, printer.Name, printer.Status)
	}
}
```

## Print a PDF

Grant `documents:write` and `print_jobs:write`. Set `CLOUDPRINT_PRINTER_ID` to an ID from the list and `CLOUDPRINT_FILE` to the absolute path of a small PDF. Generate and save a unique `CLOUDPRINT_IDEMPOTENCY_KEY` for this job.

**Check the printer and file before using `--send`.** This [example](https://github.com/cloudprint-me/cloudprint-go/blob/main/examples/print/main.go) submits one real print job.

```sh
go run github.com/cloudprint-me/cloudprint-go/examples/print --send
```

Save the returned job ID. With `print_jobs:read`, [check the job status](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/reference.md#timeouts-and-errors). A `printed` status means the operating system accepted the job. It cannot confirm physical output.

After a timeout, retry with the **same key, printer, file and options**. Use a new key only for a new job. On HTTP 429, respect `Retry-After`.

## More examples

- [Print large PDFs, ZPL labels and documents from URLs](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/printing.md#submit-and-track-a-job).
- [Connect existing customer accounts](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/platform.md#connect-an-existing-account) through the [Developer Platform](https://cloudprint.me/docs/developer-platform/).
- [Provision Managed Accounts and invite computers](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/platform.md#managed-accounts).
- [Explore authentication, installer downloads and error handling](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/reference.md).

[Issues](https://github.com/cloudprint-me/cloudprint-go/issues) · [Security](https://github.com/cloudprint-me/.github/blob/main/SECURITY.md) · [MIT license](https://github.com/cloudprint-me/cloudprint-go/blob/main/LICENSE)
