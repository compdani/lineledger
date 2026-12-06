package bankstatement

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPdftotextExtractorCapsPages proves a hostile multi-thousand-page PDF
// cannot make pdftotext render every page: the extractor passes the page cap
// on every invocation.
func TestPdftotextExtractorCapsPages(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	script := filepath.Join(dir, "pdftotext")
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\nprintf 'statement text'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "statement.pdf")
	if err := os.WriteFile(input, []byte("%PDF-1.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := (PdftotextExtractor{Binary: script}).Extract(context.Background(), input)
	if err != nil || out != "statement text" {
		t.Fatalf("Extract() = %q, %v", out, err)
	}
	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := string(raw)
	if !strings.Contains(args, "-l\n"+itoa(DefaultMaxPDFPages)+"\n") {
		t.Fatalf("pdftotext args = %q, want -l %d", args, DefaultMaxPDFPages)
	}

	// A caller may lower the cap for the reconciliation metadata read.
	_ = os.Remove(argsFile)
	if _, err := (PdftotextExtractor{Binary: script, MaxPages: 7}).Extract(context.Background(), input); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(argsFile)
	if !strings.Contains(string(raw), "-l\n7\n") {
		t.Fatalf("custom pdftotext args = %q", raw)
	}
}

// TestPdftotextExtractorHonorsTimeout proves the process time bound is real:
// a hung converter is killed and reported, not waited on forever.
func TestPdftotextExtractorHonorsTimeout(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "pdftotext")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "statement.pdf")
	if err := os.WriteFile(input, []byte("%PDF-1.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := (PdftotextExtractor{Binary: script, Timeout: 20 * time.Millisecond}).Extract(context.Background(), input)
	if err == nil {
		t.Fatal("Extract() succeeded, want timeout")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Extract() took %s, want the 20ms timeout", elapsed)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

type contextExtractor struct{ err error }

func (c *contextExtractor) Extract(ctx context.Context, _ string) (string, error) {
	c.err = ctx.Err()
	return "", ctx.Err()
}

// A caller's deadline reaches the converter.
func TestPDFParserPassesTheCallersContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	extractor := &contextExtractor{}
	if _, err := (PDFParser{Extractor: extractor}).Parse(strings.NewReader("%PDF-1.7\n"), FormatPDF, ParseOptions{Context: ctx}); err == nil || extractor.err != context.Canceled {
		t.Fatalf("Parse() = %v, extractor saw %v", err, extractor.err)
	}
}
