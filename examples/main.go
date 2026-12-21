// Run with go run ./examples. All calls use the in-memory service in offline.go.
package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	cp "github.com/cloudprint-me/cloudprint-go"
)

//go:embed invoice.pdf
var invoicePDF string

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := demo(ctx); err != nil {
		log.Fatal(err)
	}
}

func demo(ctx context.Context) error {
	opts := cp.Options{APIBaseURL: "https://api.example.test", HTTPClient: &http.Client{Transport: offline{}}}
	client, err := cp.NewClientWithToken("demo-token", opts)
	if err != nil {
		return err
	}
	for printer, err := range client.AllPrinters(ctx, cp.ListOptions{Limit: 10}) {
		if err != nil {
			return err
		}
		fmt.Println("Printer", printer.Name, printer.Status)
	}
	// The printer and keys come from the simulated order, never the first list item.
	if err := printOrder(ctx, client); err != nil {
		return err
	}
	if err := checkStatus(ctx, client); err != nil {
		return err
	}
	return developer(ctx, opts)
}

func printOrder(ctx context.Context, client *cp.Client) error {
	doc, err := client.Upload(ctx, strings.NewReader(invoicePDF), cp.DocumentOptions{Filename: "invoice.pdf"})
	if err != nil {
		return err
	}
	jobs := client.PrintJobs()
	req := cp.PrintRequest{PrinterID: printerID, IdempotencyKey: "order-42-invoice"}
	invoice, err := jobs.Create(ctx, req, doc.ID)
	if err != nil {
		return err
	}
	fmt.Println("PDF", invoice.ID)
	status, err := jobs.Get(ctx, invoice.ID)
	if err != nil {
		return err
	}
	fmt.Println("Status", status.Status)

	req.IdempotencyKey = "order-42-label"
	data := base64.StdEncoding.EncodeToString([]byte("^XA^FO30,30^FDOrder 42^FS^XZ"))
	label, err := jobs.FromBase64(ctx, req, data, cp.DocumentOptions{Filename: "label.zpl", Language: cp.ZPL})
	if err != nil {
		return err
	}
	fmt.Println("ZPL", label.ID)

	req.IdempotencyKey = "order-42-receipt"
	receipt, err := jobs.FromURL(ctx, req, "https://files.example.test/42.pdf", cp.DocumentOptions{Filename: "receipt.pdf"})
	if err != nil {
		return err
	}
	fmt.Println("URL", receipt.ID)
	return nil
}

// The mock returns HTTP 429 for this lookup.
func checkStatus(ctx context.Context, client *cp.Client) error {
	_, err := client.PrintJobs().Get(ctx, busyJobID)
	var apiErr *cp.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests && apiErr.RetryAfter != nil {
		fmt.Println("Rate limited. Retry the lookup after", *apiErr.RetryAfter)
		return nil
	}
	return err
}

func developer(ctx context.Context, opts cp.Options) error {
	// Only the mock accepts an ephemeral signing key.
	signer, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	app, err := cp.NewApplicationWithSigner("shop", keyID, signer, opts)
	if err != nil {
		return err
	}
	accounts := app.ManagedAccounts()
	account, err := accounts.Get(ctx, relationshipID)
	if err != nil {
		return err
	}
	if account.InstallationID == nil {
		return errors.New("missing installation")
	}
	customer, err := app.Installation(cp.Installation{ID: *account.InstallationID, AccountID: account.CloudPrintAccountID, Permissions: []cp.Permission{cp.PrintersRead}})
	if err != nil {
		return err
	}
	page, err := customer.ListPrinters(ctx, cp.ListOptions{})
	if err != nil {
		return err
	}
	fmt.Printf("Managed account %s, printers on this page %d\n", account.Name, len(page.Items))
	return nil
}
