package cloudprint_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// Build each standalone snippet without executing it or fetching dependencies.
func TestREADME(t *testing.T) {
	for _, path := range []string{"README.md", "docs/platform.md", "docs/printing.md", "docs/reference.md"} {
		t.Run(path, func(t *testing.T) {
			testSnippets(t, path)
		})
	}
}

func testSnippets(t *testing.T, path string) {
	readme := must(os.ReadFile(path))
	blocks := regexp.MustCompile("(?ms)^```go\\r?\\n(.*?)^```").FindAllSubmatch(readme, -1)
	if len(blocks) == 0 {
		t.Fatal("no Go examples found")
	}
	for i, block := range blocks {
		t.Run(strconv.Itoa(i+1), func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "snippet.go")
			if err := os.WriteFile(file, block[1], 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", filepath.Join(dir, "snippet"), file)
			cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, output)
			}
		})
	}
}
