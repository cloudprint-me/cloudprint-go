// Command print submits one PDF to a real printer only when run with --send.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	job, err := sendPDF(ctx, os.Args[1:], cp.Options{})
	cancel()
	if err != nil {
		log.Fatal(printError(err))
	}
	fmt.Println(job.ID, job.Status)
}

func printError(err error) string {
	var apiErr *cp.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests && apiErr.RetryAfter != nil {
		return fmt.Sprintf("%s. Wait at least %s before retrying with the same key.", apiErr, *apiErr.RetryAfter)
	}
	return err.Error()
}

func sendPDF(ctx context.Context, args []string, opts cp.Options) (*cp.PrintJob, error) {
	if len(args) != 1 || args[0] != "--send" {
		return nil, errors.New("check the printer and file, then pass --send to print one copy")
	}
	path := os.Getenv("CLOUDPRINT_FILE")
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".pdf") {
		return nil, errors.New("set CLOUDPRINT_FILE to the absolute path of a PDF")
	}
	request := cp.PrintRequest{
		PrinterID:      os.Getenv("CLOUDPRINT_PRINTER_ID"),
		IdempotencyKey: os.Getenv("CLOUDPRINT_IDEMPOTENCY_KEY"),
		Options:        cp.PrintOptions{Copies: 1},
	}
	if request.PrinterID == "" || request.IdempotencyKey == "" {
		return nil, errors.New("set CLOUDPRINT_PRINTER_ID and CLOUDPRINT_IDEMPOTENCY_KEY before printing")
	}
	client, err := cp.NewClient(
		os.Getenv("CLOUDPRINT_CLIENT_ID"),
		os.Getenv("CLOUDPRINT_CLIENT_SECRET"),
		[]cp.Permission{cp.DocumentsWrite, cp.PrintJobsWrite},
		opts,
	)
	if err != nil {
		return nil, err
	}
	return client.PrintJobs().FromFile(ctx, request, path, "")
}
