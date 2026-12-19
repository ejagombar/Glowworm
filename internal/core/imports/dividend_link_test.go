package imports

import (
	"testing"

	"github.com/ejagombar/Glowworm/internal/importer"
)

// Dividends in a statement that names the investment only in the
// description: the review proposes the investment each abbreviates, a
// choice there carries to the others with the same description, and one
// nothing fits stays unlinked, with no investment made up for it.
func TestDividendLinksAtReview(t *testing.T) {
	s := newTestService(t)
	const ts = "2026-01-01T00:00:00Z"
	mustExec(t, s, `INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at)
		VALUES ('isa', 'ISA', 'savings', '#0e6f51', 'GBP', ?, ?)`, ts, ts)
	mustExec(t, s, `INSERT INTO instruments (id, name, created_at, updated_at) VALUES ('murray', 'Murray International Trust', ?, ?)`, ts, ts)
	mustExec(t, s, `INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity, source, created_at, updated_at)
		VALUES ('e1', 'isa', 'murray', '2026-01-01', 'holding', 1, 'manual', ?, ?)`, ts, ts)
	data := []byte("Date,Type,Description,Amount\n" +
		"2026-05-01,DIVIDEND,Murray Int,12.34\n" +
		"2026-05-02,DIVIDEND,Mystery Holdings,3.00\n" +
		"2026-05-03,DIVIDEND,Mystery Holdings,4.00\n" +
		"2026-05-04,DIVIDEND,Unknown Co,1.00\n")
	acc := "isa"
	b, err := s.Upload("divs.csv", data, &acc)
	if err != nil {
		t.Fatal(err)
	}
	if b.Detection == nil {
		t.Fatalf("status %s", b.Status)
	}
	d := b.Detection
	m := &importer.Mapping{Kind: importer.KindCSV, HasHeader: true, Delimiter: ",", Columns: d.Columns, Kinds: d.Kinds}
	if b, err = s.ApplySchemaPublic(b.ID, m, data); err != nil {
		t.Fatal(err)
	}
	rows, _, _, _, err := s.Review(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	proposed := map[string]string{}
	var mystery string
	for _, r := range rows {
		if !r.Linkable {
			t.Errorf("%s isn't linkable", r.Description)
		}
		proposed[r.Description] = r.Investment
		if r.Description == "Mystery Holdings" {
			mystery = r.ID
		}
	}
	if proposed["Murray Int"] != "Murray International Trust" || proposed["Mystery Holdings"] != "" || proposed["Unknown Co"] != "" {
		t.Errorf("proposed = %v", proposed)
	}
	var p ReviewPatch
	p.SetInvestment = &struct {
		RowIDs []string `json:"row_ids"`
		Name   string   `json:"name"`
	}{RowIDs: []string{mystery}, Name: "Mystery Holdings Plc"}
	if err := s.ApplyReview(b.ID, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Confirm(b.ID, acc, ""); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	rs, err := s.DB.Query(`SELECT t.description, COALESCE(i.name, '') FROM transactions t LEFT JOIN instruments i ON i.id = t.instrument_id`)
	if err != nil {
		t.Fatal(err)
	}
	for rs.Next() {
		var d, n string
		if err := rs.Scan(&d, &n); err != nil {
			t.Fatal(err)
		}
		if prev, ok := got[d]; ok && prev != n {
			t.Errorf("%s linked to both %q and %q", d, prev, n)
		}
		got[d] = n
	}
	rs.Close()
	if got["Murray Int"] != "Murray International Trust" || got["Mystery Holdings"] != "Mystery Holdings Plc" || got["Unknown Co"] != "" {
		t.Errorf("linked = %v", got)
	}
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM instruments`).Scan(&n)
	if n != 2 {
		t.Errorf("%d investments, want Murray and the one named at review", n)
	}
}
