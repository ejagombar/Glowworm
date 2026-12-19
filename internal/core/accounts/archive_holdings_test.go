package accounts

import (
	"testing"

	"github.com/ejagombar/Glowworm/internal/core"
)

// A savings account's holdings and the investment its dividends came from
// survive deleting and restoring it, even if the investment went too.
func TestArchiveKeepsHoldings(t *testing.T) {
	f := newFixture(t)
	db := f.s.DB
	ts := "2026-06-01T00:00:00Z"
	for _, q := range []string{
		`INSERT INTO instruments (id, name, isin, ticker, created_at, updated_at) VALUES ('i1','Fund','GB0000000001','FND','` + ts + `','` + ts + `')`,
		`INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity, amount_minor, price, source, import_batch_id, dedupe_hash, created_at, updated_at)
			VALUES ('h1','` + f.savings + `','i1','2026-06-01','buy',150000000,-3000,'20','import','batch-1','dh','` + ts + `','` + ts + `'),
			('h2','` + f.savings + `','i1','2026-06-05','holding',200000000,NULL,'','manual',NULL,'','` + ts + `','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	iid := "i1"
	div := &core.Transaction{AccountID: f.savings, Date: "2026-06-10", Description: "Fund dividend", AmountMinor: 120, Currency: "GBP",
		Type: core.TypeIncome, Kind: core.KindDividend, InstrumentID: &iid, CategorySource: core.CategorySourceNone}
	if err := f.s.Txs.Create(nil, div); err != nil {
		t.Fatal(err)
	}
	arc, err := f.s.Delete(f.savings)
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM holding_events WHERE account_id = ?`, f.savings); n != 0 {
		t.Fatalf("%d holding events left after the delete", n)
	}
	if _, err := db.Exec(`DELETE FROM instruments`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.RestoreArchive(arc.ID); err != nil {
		t.Fatal(err)
	}
	var name, isin string
	if err := db.QueryRow(`SELECT name, isin FROM instruments WHERE id = 'i1'`).Scan(&name, &isin); err != nil || name != "Fund" || isin != "GB0000000001" {
		t.Errorf("investment = %q %q %v", name, isin, err)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM holding_events WHERE account_id = ? AND instrument_id = 'i1'
		AND ((type = 'buy' AND quantity = 150000000 AND amount_minor = -3000 AND import_batch_id = 'batch-1')
		  OR (type = 'holding' AND quantity = 200000000 AND amount_minor IS NULL))`, f.savings); n != 2 {
		t.Errorf("restored %d of 2 holding events", n)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM transactions WHERE account_id = ? AND kind = 'dividend' AND instrument_id = 'i1'`, f.savings); n != 1 {
		t.Errorf("dividend lost its investment")
	}
}
