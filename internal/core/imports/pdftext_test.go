package imports

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ejagombar/Glowworm/internal/ai"
)

// textPDF builds a small PDF with each line of text on its own row of one
// page, as a bank's statement PDF lays out its text.
func textPDF(lines ...string) []byte {
	var content strings.Builder
	for i, l := range lines {
		l = strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`).Replace(l)
		fmt.Fprintf(&content, "BT /F1 11 Tf 1 0 0 1 50 %d Tm (%s) Tj ET\n", 780-i*16, l)
	}
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", content.Len(), content.String()),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
	}
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return []byte(b.String())
}

func TestPDFText(t *testing.T) {
	text, err := pdfText(textPDF("Statement period: 03 May 2026 - 02 Jun 2026", "26 May 2026 Prekala 8.23", "27 May 2026 Repayment +3.35"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Statement period: 03 May 2026 - 02 Jun 2026\n", "26 May 2026 Prekala 8.23\n", "27 May 2026 Repayment +3.35\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	// A page with no text (a scan) and a file that isn't a PDF say so.
	if _, err := pdfText(textPDF()); err == nil || !strings.Contains(err.Error(), "scan") {
		t.Errorf("empty page: %v", err)
	}
	if _, err := pdfText([]byte("%PDF-1.4\nnot really")); err == nil {
		t.Error("garbage read without an error")
	}
}

// fakeDocProvider records what each request carried, answering or turning
// down a file as told.
type fakeDocProvider struct {
	refuseFiles bool
	reqs        []*ai.StructuredRequest
}

func (f *fakeDocProvider) Name() string { return "fake" }
func (f *fakeDocProvider) CompleteStructured(r *ai.StructuredRequest) (string, *ai.Usage, error) {
	f.reqs = append(f.reqs, r)
	if f.refuseFiles && len(r.Files) > 0 {
		return "", nil, &ai.ErrUnavailable{Reason: "no files", Status: 400, Body: `{"error":"file input not supported"}`}
	}
	return `{"statement":{"currency":"GBP","period_start":"2026-05-03","period_end":"2026-06-02","opening_balance":"0","closing_balance":"-8.23"},
		"transactions":[["2026-05-26","Prekala","-8.23","9.50","EUR"]]}`, nil, nil
}

// A model that reads PDFs gets the file; any other (a local one, say) gets
// the text read out of it, as does one that turns the file down.
func TestReadPDFSendsFileOrText(t *testing.T) {
	f := NamedFile{Name: "May.pdf", Data: textPDF("26 May 2026 Prekala 8.23", "Purchase EUR 9.50", "Closing balance 8.23")}
	cases := []struct {
		name               string
		readsPDF, refuse   bool
		wantReqs           int
		wantFile, wantText bool // of the last request
	}{
		{"reads PDFs", true, false, 1, true, false},
		{"text only", false, false, 1, false, true},
		{"turns the file down", true, true, 2, false, true},
	}
	for _, c := range cases {
		p := &fakeDocProvider{refuseFiles: c.refuse}
		res := readPDF(p, c.readsPDF, f)
		if res.statement.Error != "" || len(res.rows) != 1 || res.statement.Mismatch {
			t.Errorf("%s: %+v rows=%d", c.name, res.statement, len(res.rows))
			continue
		}
		if len(p.reqs) != c.wantReqs {
			t.Errorf("%s: %d requests, want %d", c.name, len(p.reqs), c.wantReqs)
			continue
		}
		last := p.reqs[len(p.reqs)-1]
		text, _ := last.PromptJSON["statement_text"].(string)
		if (len(last.Files) > 0) != c.wantFile || (text != "") != c.wantText {
			t.Errorf("%s: files=%d text=%q", c.name, len(last.Files), text)
		}
		if c.wantText && !strings.Contains(text, "26 May 2026 Prekala 8.23") {
			t.Errorf("%s: text = %q", c.name, text)
		}
	}
	// A scan sent to a text-only model fails with a reason, not a request.
	p := &fakeDocProvider{}
	res := readPDF(p, false, NamedFile{Name: "scan.pdf", Data: textPDF()})
	if len(p.reqs) != 0 || !strings.Contains(res.statement.Error, "scan") {
		t.Errorf("scan: reqs=%d error=%q", len(p.reqs), res.statement.Error)
	}
}
