package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSyncAndCheck(t *testing.T) {
	dir := t.TempDir()
	input, spec, output := filepath.Join(dir, "input.json"), filepath.Join(dir, "api.json"), filepath.Join(dir, "limits.go")
	original, err := os.ReadFile("../../" + snapshot)
	if err != nil {
		t.Fatal(err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(input, original)
	if err := run([]string{"sync", input}, spec, output); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"check"}, spec, output); err != nil {
		t.Fatal(err)
	}
	write(output, []byte("stale"))
	if err := run([]string{"check"}, spec, output); err == nil {
		t.Fatal("stale generated file accepted")
	}
	if err := run([]string{"sync"}, spec, output); err != nil {
		t.Fatal(err)
	}
	var api schema
	if err := json.Unmarshal(original, &api); err != nil {
		t.Fatal(err)
	}
	encode := func() []byte {
		data, err := json.Marshal(api)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	for _, name := range []string{"CreatePrintJobRequest", "CreatePrintJobFromBase64Request", "CreatePrintJobFromUrlRequest"} {
		*api.Components.Schemas[name].Properties["copies"].Maximum = 98
	}
	changed := encode()
	write(input, changed)
	if err := run([]string{"check", input}, spec, output); err == nil {
		t.Fatal("stale snapshot accepted")
	}
	if err := run([]string{"sync", input}, spec, output); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(output)
	if err != nil || !bytes.Contains(bytes.Join(bytes.Fields(actual), []byte(" ")), []byte("maxCopies = 98")) {
		t.Fatal("new limit missing")
	}
	*api.Components.Schemas["CreatePrintJobRequest"].Properties["copies"].Maximum = 97
	conflict := encode()
	*api.Components.Schemas["CreatePrintJobRequest"].Properties["copies"].Maximum = 98
	delete(api.Paths, "/api/v1/printers")
	for _, bad := range [][]byte{[]byte("{"), []byte("{}"), conflict, encode(), bytes.Replace(original, []byte("listPrinters"), []byte("listAgents"), 1)} {
		write(input, bad)
		if err := run([]string{"sync", input}, spec, output); err == nil {
			t.Error("accepted incompatible schema")
		}
		if err := run([]string{"check"}, spec, output); err != nil {
			t.Fatal("failed sync changed files", err)
		}
	}
}
