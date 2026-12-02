package imports

import (
	"os"
	"strings"
	"testing"

	"github.com/ejagombar/Glowworm/internal/importer"
)

// A broker's activity export into a savings account: the detection
// proposes what each type means, staged rows of a known kind are already
// categorised, buys are left out, and confirming keeps each row's kind.
// The saved format brings the kinds back for the next export.
func TestActivityExportKinds(t *testing.T) {
	s := newTestService(t)
	const ts = "2026-01-01T00:00:00Z"
	mustExec(t, s, `INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at)
		VALUES ('isa', 'ISA', 'savings', '#0e6f51', 'GBP', ?, ?)`, ts, ts)
	data, err := os.ReadFile("../../../testdata/broker-activity.csv")
	if err != nil {
		t.Fatal(err)
	}
	acc := "isa"
	b, err := s.Upload("activity.csv", data, &acc)
	if err != nil {
		t.Fatal(err)
	}
	d := b.Detection
	if b.Status != "awaiting_schema" || d == nil {
		t.Fatalf("status %s", b.Status)
	}
	if got := strings.Join(d.Values["Type"], ","); got != "BUY,DIVIDEND,FEE,INTEREST_FROM_CASH,TOP_UP,WITHDRAWAL" {
		t.Errorf("type values = %s", got)
	}
	if d.Kinds["DIVIDEND"] != importer.KindDividend || d.Kinds["BUY"] != importer.KindSkip || d.Kinds["TOP_UP"] != importer.KindDeposit {
		t.Errorf("proposed kinds = %v", d.Kinds)
	}

	m := &importer.Mapping{Kind: importer.KindCSV, HasHeader: true, Delimiter: ",", Columns: d.Columns, Kinds: d.Kinds}
	if b, err = s.ApplySchemaPublic(b.ID, m, data); err != nil {
		t.Fatal(err)
	}
	if b.Status != "awaiting_review" || b.Rows != 5 {
		t.Fatalf("after mapping: %s, %d rows, %v", b.Status, b.Rows, b.ParseError)
	}
	rows, _, _, _, err := s.Review(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	byDesc := map[string]*StagedRow{}
	for _, r := range rows {
		byDesc[r.Description] = r
	}
	for desc, want := range map[string]struct {
		kind, cat string
		amount    int64
	}{
		"Example Trust": {importer.KindDividend, sysIncome, 1234},
		"Interest":      {importer.KindInterest, sysIncome, 50},
		"Top up":        {importer.KindDeposit, sysInternal, 100000},
		"Withdrawal":    {importer.KindWithdrawal, sysInternal, -10000},
		"Plan fee":      {importer.KindFee, "", -499},
	} {
		r := byDesc[desc]
		if r == nil {
			t.Errorf("%s not staged", desc)
			continue
		}
		cat := ""
		if r.CategoryID != nil {
			cat = *r.CategoryID
		}
		if r.Kind != want.kind || cat != want.cat || r.AmountMinor != want.amount {
			t.Errorf("%s: kind %q, category %q, amount %d; want %+v", desc, r.Kind, cat, r.AmountMinor, want)
		}
	}

	if _, err := s.Confirm(b.ID, acc, "Broker activity"); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	rs, err := s.DB.Query(`SELECT description, type, kind FROM transactions WHERE account_id = 'isa'`)
	if err != nil {
		t.Fatal(err)
	}
	for rs.Next() {
		var desc, typ, kind string
		if err := rs.Scan(&desc, &typ, &kind); err != nil {
			t.Fatal(err)
		}
		got[desc] = typ + "/" + kind
	}
	rs.Close()
	want := map[string]string{"Example Trust": "income/dividend", "Interest": "income/interest",
		"Top up": "transfer/", "Withdrawal": "transfer/", "Plan fee": "expense/fee"}
	for desc, w := range want {
		if got[desc] != w {
			t.Errorf("%s = %s, want %s", desc, got[desc], w)
		}
	}

	// The next export, with a type the first didn't have, uses the saved
	// format and its kinds without stopping at the mapping.
	next := strings.NewReplacer("2026-05-", "2026-07-", "2026-06-", "2026-08-").Replace(string(data))
	next = strings.Replace(next, "Plan fee,FEE", "Example Trust,SELL", 1)
	b, err = s.Upload("next.csv", []byte(next), &acc)
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != "awaiting_review" || b.Rows != 4 {
		t.Fatalf("next export: %s, %d rows, %v", b.Status, b.Rows, deref(b.ParseError))
	}
}
