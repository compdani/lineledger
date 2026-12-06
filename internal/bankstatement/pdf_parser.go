package bankstatement

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultPDFTimeout matches PdfTextExtractor::viaPdftotext's 60-second
	// process timeout.
	DefaultPDFTimeout = 60 * time.Second

	// DefaultMaxPDFTextBytes bounds extracted text before structuring. A
	// 20 MiB statement PDF cannot legitimately expand beyond this.
	DefaultMaxPDFTextBytes int64 = 16 << 20

	// DefaultMaxPDFPages bounds the pages pdftotext renders. A hostile PDF
	// with a million empty pages would otherwise spend the whole process
	// timeout before extraction fails; 200 pages is far beyond a bank
	// statement and keeps the reconciliation metadata call responsive.
	DefaultMaxPDFPages = 200
)

// PDFTextExtractor turns a statement PDF into its plain-text layer. The
// production implementation shells out to poppler's pdftotext; tests can
// substitute a fake so they never require poppler.
type PDFTextExtractor interface {
	Extract(ctx context.Context, path string) (string, error)
}

// PdftotextExtractor runs `pdftotext -layout -nopgbrk <path> -` without a
// shell, with a timeout and a bounded output buffer. It mirrors
// App\Services\Banking\Import\Support\PdfTextExtractor::viaPdftotext.
type PdftotextExtractor struct {
	// Binary overrides the resolved executable when non-empty (for example
	// from an operator-controlled setting). It is never taken from a request.
	Binary         string
	Timeout        time.Duration
	MaxOutputBytes int64
	MaxPages       int
}

// Available reports whether a pdftotext executable can be resolved.
func (x PdftotextExtractor) Available() bool {
	_, err := x.resolveBinary()
	return err == nil
}

func (x PdftotextExtractor) resolveBinary() (string, error) {
	if strings.TrimSpace(x.Binary) != "" {
		if isExecutableFile(x.Binary) {
			return x.Binary, nil
		}
		return "", ErrPDFExtractorMissing
	}
	// PHP-FPM often runs with a minimal PATH that omits Homebrew, so probe the
	// usual install locations before falling back to exec.LookPath.
	for _, candidate := range []string{
		"/opt/homebrew/bin/pdftotext",
		"/usr/local/bin/pdftotext",
		"/usr/bin/pdftotext",
	} {
		if isExecutableFile(candidate) {
			return candidate, nil
		}
	}
	if path, err := exec.LookPath("pdftotext"); err == nil && isExecutableFile(path) {
		return path, nil
	}
	return "", ErrPDFExtractorMissing
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// Extract returns the PDF's text layer. It never interpolates a shell: the
// executable is the argv[0] and the statement path is a single argument.
func (x PdftotextExtractor) Extract(ctx context.Context, path string) (string, error) {
	binary, err := x.resolveBinary()
	if err != nil {
		return "", err
	}
	timeout := x.Timeout
	if timeout <= 0 {
		timeout = DefaultPDFTimeout
	}
	maxOutput := x.MaxOutputBytes
	if maxOutput <= 0 {
		maxOutput = DefaultMaxPDFTextBytes
	}
	maxPages := x.MaxPages
	if maxPages <= 0 {
		maxPages = DefaultMaxPDFPages
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, binary, "-layout", "-nopgbrk",
		"-l", strconv.Itoa(maxPages), path, "-")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrPDFUnreadable, err)
	}
	stderr := &limitedTextBuffer{limit: 8 << 10}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: start pdftotext: %v", ErrPDFUnreadable, err)
	}

	output, readErr := io.ReadAll(io.LimitReader(stdout, maxOutput+1))
	if int64(len(output)) > maxOutput {
		_ = cmd.Process.Kill()
		_, _ = io.Copy(io.Discard, stdout)
		_ = cmd.Wait()
		return "", fmt.Errorf("%w: extracted text exceeds %d bytes", ErrPDFTextTooLarge, maxOutput)
	}
	waitErr := cmd.Wait()

	if runCtx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("%w: pdftotext timed out after %s", ErrPDFUnreadable, timeout)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if readErr != nil {
		return "", fmt.Errorf("%w: read pdftotext output: %v", ErrPDFUnreadable, readErr)
	}
	if waitErr != nil {
		return "", fmt.Errorf("%w: pdftotext exited unsuccessfully", ErrPDFUnreadable)
	}
	return string(output), nil
}

type limitedTextBuffer struct {
	limit int
	buf   bytes.Buffer
}

func (b *limitedTextBuffer) Write(p []byte) (int, error) {
	written := len(p)
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		b.buf.Write(p)
	}
	return written, nil
}

// PDFParser parses text-layer statement PDFs. It extracts with the configured
// PDFTextExtractor and structures the text with Laravel's PDF rules. Scanned
// image PDFs and true user-password PDFs fail with Laravel's guidance message;
// owner-password "protected" PDFs read normally because poppler ignores the
// advisory permission flag.
type PDFParser struct {
	Extractor PDFTextExtractor
	Limits    Limits
}

// Supports reports true only for FormatPDF.
func (p PDFParser) Supports(format Format) bool {
	return format == FormatPDF
}

// Sniff extracts bounded text and returns a probe that never needs a column
// mapping. Matches PdfStatementParser::sniff's raw-text preview in spirit; the
// Go probe does not persist the text.
func (p PDFParser) Sniff(r io.Reader, format Format) (StatementProbe, error) {
	if !p.Supports(format) {
		return StatementProbe{}, fmt.Errorf("%w: %s", ErrUnsupportedFormat, format.Label())
	}
	limits := p.Limits.effective()
	raw, err := readBounded(r, limits.MaxBytes)
	if err != nil {
		return StatementProbe{}, err
	}
	if !looksLikePDF(raw) {
		return StatementProbe{}, ErrMalformedPDF
	}
	if _, err := p.extractText(context.Background(), raw); err != nil {
		return StatementProbe{}, err
	}
	return StatementProbe{Format: format, NeedsMapping: false}, nil
}

// Parse extracts the PDF text layer and structures it into normalized
// transactions with exact cents, ISO dates, running balances, and Laravel's
// balance-delta sign rule.
func (p PDFParser) Parse(r io.Reader, format Format, opts ParseOptions) (ParsedStatement, error) {
	if !p.Supports(format) {
		return ParsedStatement{}, fmt.Errorf("%w: %s", ErrUnsupportedFormat, format.Label())
	}
	limits := opts.Limits
	if limits == (Limits{}) {
		limits = p.Limits
	}
	limits = limits.effective()

	raw, err := readBounded(r, limits.MaxBytes)
	if err != nil {
		return ParsedStatement{}, err
	}
	if !looksLikePDF(raw) {
		return ParsedStatement{}, ErrMalformedPDF
	}

	text, err := p.extractText(opts.Context, raw)
	if err != nil {
		return ParsedStatement{}, err
	}
	if len(strings.TrimSpace(text)) < 20 {
		return ParsedStatement{}, ErrPDFNoText
	}

	structured := structurePDFText(text)
	if len(structured.transactions) == 0 {
		return ParsedStatement{}, ErrPDFNoTransactions
	}

	statement := ParsedStatement{
		Transactions:    structured.transactions,
		BeginDate:       structured.beginDate,
		EndDate:         structured.endDate,
		EndBalanceCents: structured.endBalance,
		Meta: ParseMeta{
			Parser:      "pdf",
			Format:      FormatPDF,
			RowsSkipped: structured.skipped,
			AIUsed:      false,
		},
	}
	return statement, nil
}

func (p PDFParser) extractText(ctx context.Context, raw []byte) (string, error) {
	extractor := p.Extractor
	if extractor == nil {
		extractor = PdftotextExtractor{}
	}
	tmp, err := os.CreateTemp("", "lineledger-statement-*.pdf")
	if err != nil {
		return "", fmt.Errorf("%w: create scratch PDF: %v", ErrPDFUnreadable, err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("%w: write scratch PDF: %v", ErrPDFUnreadable, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("%w: close scratch PDF: %v", ErrPDFUnreadable, err)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	return extractor.Extract(ctx, name)
}

func looksLikePDF(raw []byte) bool {
	head := bytes.TrimSpace(raw)
	if len(head) > 1024 {
		head = head[:1024]
	}
	return bytes.HasPrefix(head, []byte("%PDF-"))
}
