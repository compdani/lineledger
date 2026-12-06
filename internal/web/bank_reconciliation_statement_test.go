package web

import (
	"bytes"
	"mime/multipart"
	"strings"
	"testing"
)

func TestValidateBankRecStatementBytesRejectsRenamedFiles(t *testing.T) {
	cases := []struct {
		extension string
		data      []byte
		ok        bool
	}{
		{"pdf", []byte("%PDF-1.7\n"), true},
		{"pdf", []byte("<html>not a pdf</html>"), false},
		{"ofx", []byte("OFXHEADER:100\n<OFX>..."), true},
		{"qfx", []byte("<?xml version=\"1.0\"?>\n<OFX>..."), true},
		{"ofx", []byte("<html>not ofx</html>"), false},
		{"ofx", []byte{0xFF, 0xFE, '<', 0, 'O', 0, 'F', 0, 'X', 0, '>', 0}, true},
		{"pdf", []byte("%PDF-1.7\x00"), true},
	}
	for _, c := range cases {
		err := validateBankRecStatementBytes(c.extension, c.data)
		if c.ok && err != nil {
			t.Errorf("%s accepted fixture rejected: %v", c.extension, err)
		}
		if !c.ok && err == nil {
			t.Errorf("%s hostile fixture accepted", c.extension)
		}
	}
}

func TestReadBankRecStatementHeaderEnforcesExtensionAndSize(t *testing.T) {
	if _, err := readBankRecStatementHeader(&multipart.FileHeader{
		Filename: "statement.csv", Size: 10,
	}); err == nil {
		t.Fatal("CSV statement accepted, want unsupported extension")
	}
	if _, err := readBankRecStatementHeader(&multipart.FileHeader{
		Filename: "statement.pdf", Size: bankRecStatementMaxBytes + 1,
	}); err == nil || !strings.Contains(err.Error(), "20480") {
		t.Fatalf("oversized statement error = %v, want size refusal", err)
	}

	// A renamed HTML page is caught while reading the header, not only by the
	// byte validator in isolation.
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "statement.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("<html><script>alert(1)</script></html>")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	reader := multipart.NewReader(&body, writer.Boundary())
	form, err := reader.ReadForm(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	defer form.RemoveAll()
	if _, err := readBankRecStatementHeader(form.File["file"][0]); err == nil {
		t.Fatal("renamed HTML statement accepted, want content rejection")
	}
}
