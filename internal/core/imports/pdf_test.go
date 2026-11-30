package imports

import (
	"context"
	"errors"
	"testing"

	"github.com/ejagombar/Glowworm/internal/ai"
)

func pdfFile(name string) NamedFile {
	return NamedFile{Name: name, Data: []byte("%PDF-1.4\n" + name)}
}

// Several PDFs go in one import: each is read by the model and their rows
// are staged together for review, as a CSV's are.
func TestPDFImport(t *testing.T) {
	s := newTestService(t)
	seedImportFixtures(t, s)
	s.DocProvider, s.DocReadsPDF = &ai.Mock{}, true
	acc := "acc-main"
	b, err := s.UploadPDFs([]NamedFile{pdfFile("May.pdf"), pdfFile("June.pdf")}, &acc)
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != "detecting" || b.Filename != "2 PDF statements" || b.Mime != "pdf" {
		t.Fatalf("after upload: status=%q filename=%q mime=%q", b.Status, b.Filename, b.Mime)
	}
	var phases []string
	b, err = s.ExtractPDFs(context.Background(), b.ID, func(p Progress) { phases = append(phases, p.Phase) })
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != "awaiting_review" || b.Rows != 6 {
		t.Fatalf("after reading: status=%q rows=%d parse_error=%v", b.Status, b.Rows, b.ParseError)
	}
	if len(phases) != 4 {
		t.Errorf("progress = %v, want a start and a finish for each PDF", phases)
	}
	sts := b.Detection.Statements
	if len(sts) != 2 || sts[0].File != "May.pdf" || sts[0].Rows != 3 || sts[0].Mismatch || sts[0].Closing != "-40.00" {
		t.Fatalf("statements = %+v", sts)
	}
	rows, _, _, _, err := s.Review(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	var cafe *StagedRow
	for _, r := range rows {
		if r.Description == "Cafe Lumen" {
			cafe = r
		}
	}
	if cafe == nil || cafe.AmountMinor != -823 || cafe.Date != "2026-05-03" || cafe.OriginalCurrency != "EUR" ||
		cafe.OriginalAmountMinor == nil || *cafe.OriginalAmountMinor != -950 {
		t.Fatalf("cafe row = %+v orig=%v", cafe, *cafe.OriginalAmountMinor)
	}
	// Read once: a second call (a reload) just returns the batch.
	if again, err := s.ExtractPDFs(context.Background(), b.ID, nil); err != nil || again.Rows != 6 {
		t.Fatalf("again: %v rows=%d", err, again.Rows)
	}
}

func TestPDFUploadRefusals(t *testing.T) {
	s := newTestService(t)
	if _, err := s.UploadPDFs([]NamedFile{pdfFile("May.pdf")}, nil); !errors.Is(err, ErrNoPDFModel) {
		t.Fatalf("no PDF model: err = %v", err)
	}
	s.DocProvider, s.DocReadsPDF = &ai.Mock{}, true
	if _, err := s.UploadPDFs([]NamedFile{pdfFile("May.pdf"), {Name: "a.csv", Data: []byte("Date,Amount\n")}}, nil); err == nil {
		t.Fatal("a CSV went in with the PDFs")
	}
}

func TestParsePDFReply(t *testing.T) {
	rows, st, err := parsePDFReply(`{"statement":{"currency":"gbp","opening_balance":-3.35,"closing_balance":"-104.05"},
		"transactions":[["2026-05-26","Prekala",-8.23,9.5,"EUR"],["2026-05-27","Payment","3.35","",""],["2026-05-28","Shop","-95.82",null,null]]}`, "May.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0][2] != "-8.23" || rows[0][3] != "GBP" || rows[0][4] != "9.5" || rows[0][5] != "EUR" || rows[2][4] != "" {
		t.Fatalf("rows = %v", rows)
	}
	if st.Mismatch || st.Sum != "-100.70" || st.Opening != "-3.35" {
		t.Fatalf("statement = %+v", st)
	}
	// A line missed: the rows no longer add up.
	_, st, err = parsePDFReply(`{"statement":{"opening_balance":"0","closing_balance":"-20.00"},"transactions":[["2026-05-01","A","-5.00","",""]]}`, "x.pdf")
	if err != nil || !st.Mismatch || st.Difference != "-15.00" {
		t.Fatalf("mismatch: %+v %v", st, err)
	}
	// No balances shown: nothing to check.
	_, st, _ = parsePDFReply(`{"statement":{"opening_balance":null},"transactions":[["2026-05-01","A","-5.00"]]}`, "x.pdf")
	if st.Mismatch || st.Opening != "" {
		t.Fatalf("no balances: %+v", st)
	}
	if _, _, err := parsePDFReply(`{"transactions":[["26 May","A","-5"]]}`, "x.pdf"); err == nil {
		t.Fatal("a date that isn't YYYY-MM-DD was taken")
	}
}
