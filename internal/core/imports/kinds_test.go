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
	if d.Kinds["DIVIDEND"] != importer.KindDividend || d.Kinds["BUY"] != importer.KindTrade || d.Kinds["TOP_UP"] != importer.KindDeposit {
		t.Errorf("proposed kinds = %v", d.Kinds)
	}

	m := &importer.Mapping{Kind: importer.KindCSV, HasHeader: true, Delimiter: ",", Columns: d.Columns, Kinds: d.Kinds}
	if b, err = s.ApplySchemaPublic(b.ID, m, data); err != nil {
		t.Fatal(err)
	}
	if b.Status != "awaiting_review" || b.Rows != 6 {
		t.Fatalf("after mapping: %s, %d rows, %v", b.Status, b.Rows, b.ParseError)
	}
	rows, _, _, _, err := s.Review(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	byDesc := map[string]*StagedRow{}
	for _, r := range rows {
		if r.Kind != importer.KindBuy {
			byDesc[r.Description] = r
		}
	}
	// The buy isn't categorised: it isn't a transaction.
	groups, err := s.loadGroups(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 {
		t.Errorf("%d groups to categorise, want the 2 transfers: trades, dividends, interest and fees take no category", len(groups))
	}
	for desc, want := range map[string]struct {
		kind, cat string
		amount    int64
	}{
		"Example Trust": {importer.KindDividend, "", 1234},
		"Interest":      {importer.KindInterest, "", 50},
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
	want := map[string]string{"Example Trust": "return/dividend", "Interest": "return/interest",
		"Top up": "transfer/", "Withdrawal": "transfer/", "Plan fee": "return/fee"}
	for desc, w := range want {
		if got[desc] != w {
			t.Errorf("%s = %s, want %s", desc, got[desc], w)
		}
	}
	if len(got) != 5 {
		t.Errorf("transactions = %v; the buy isn't one", got)
	}
	var withCategory int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM transactions WHERE type = 'return' AND category_id IS NOT NULL`).Scan(&withCategory)
	if withCategory != 0 {
		t.Errorf("%d returns got a category", withCategory)
	}
	// The buy is a trade in the holdings, and the dividend is from the
	// same investment (matched by ISIN).
	var instID, divInst, typ string
	var qty, amount int64
	if err := s.DB.QueryRow(`SELECT instrument_id, type, quantity, amount_minor FROM holding_events WHERE account_id = 'isa'`).
		Scan(&instID, &typ, &qty, &amount); err != nil {
		t.Fatal(err)
	}
	if typ != "buy" || qty != 100*importer.QuantityScale || amount != 99000 {
		t.Errorf("trade = %s %d %d", typ, qty, amount)
	}
	_ = s.DB.QueryRow(`SELECT COALESCE(instrument_id, '') FROM transactions WHERE kind = 'dividend'`).Scan(&divInst)
	var name, isin, ticker string
	_ = s.DB.QueryRow(`SELECT name, isin, ticker FROM instruments WHERE id = ?`, instID).Scan(&name, &isin, &ticker)
	if divInst != instID || name != "Example Trust" || isin != "GB0000000001" || ticker != "EXT" {
		t.Errorf("dividend's investment %q, trade's %q (%s %s %s)", divInst, instID, name, isin, ticker)
	}

	// The next export, with a type the first didn't have, uses the saved
	// format and its kinds without stopping at the mapping.
	next := strings.NewReplacer("2026-05-", "2026-07-", "2026-06-", "2026-08-").Replace(string(data))
	next = strings.Replace(next, "Plan fee,FEE", "Example Trust,SELL", 1)
	b, err = s.Upload("next.csv", []byte(next), &acc)
	if err != nil {
		t.Fatal(err)
	}
	// The sell has no quantity, so it's left out.
	if b.Status != "awaiting_review" || b.Rows != 5 {
		t.Fatalf("next export: %s, %d rows, %v", b.Status, b.Rows, deref(b.ParseError))
	}
}

// A schema saved before investments were read keeps working as saved,
// and offers the investment columns when its columns are changed.
func TestSavedSchemaSuggestsHoldingColumns(t *testing.T) {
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
	var cols []importer.ColumnMap
	for _, c := range b.Detection.Columns {
		if !importer.IsHoldingRole(c.Role) {
			cols = append(cols, c)
		}
	}
	kinds := map[string]string{"DIVIDEND": importer.KindDividend, "BUY": importer.KindSkip}
	m := &importer.Mapping{Kind: importer.KindCSV, HasHeader: true, Delimiter: ",", Columns: cols, Kinds: kinds}
	if _, err := s.ApplySchemaPublic(b.ID, m, data); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Confirm(b.ID, acc, "Broker activity"); err != nil {
		t.Fatal(err)
	}
	next := strings.NewReplacer("2026-05-", "2026-07-", "2026-06-", "2026-08-").Replace(string(data))
	if b, err = s.Upload("again.csv", []byte(next), &acc); err != nil {
		t.Fatal(err)
	}
	d := b.Detection
	if d.MatchedSchema == "" || b.Status != "awaiting_review" {
		t.Fatalf("not read with the saved schema: %s %q", b.Status, d.MatchedSchema)
	}
	got := map[string]string{}
	for _, c := range d.Suggested {
		got[c.Role] = c.Source
	}
	if got[importer.RoleISIN] != "ISIN" || got[importer.RoleTicker] != "Ticker" || got[importer.RoleQuantity] != "Quantity" {
		t.Errorf("suggested = %v", got)
	}
	if d.Kinds["BUY"] != importer.KindSkip {
		t.Errorf("the saved kinds changed: %v", d.Kinds)
	}
}
