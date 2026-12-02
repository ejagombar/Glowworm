package server

import (
	"context"
	"testing"

	"github.com/ejagombar/Glowworm/internal/core/ledger"
	"github.com/ejagombar/Glowworm/internal/store"
)

// The Savings card lists each holding with its units, price and gain, and
// totals them only when every one has a price.
func TestHoldingsOf(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, opening_balance_minor, opening_balance_date, created_at, updated_at) VALUES
			('isa','ISA','savings','#000','GBP',0,'2026-01-01','` + ts + `','` + ts + `')`,
		`INSERT INTO instruments (id, name, isin, ticker, created_at, updated_at) VALUES
			('i1','Alpha Trust','','ALP','` + ts + `','` + ts + `'), ('i2','Beta Fund','','','` + ts + `','` + ts + `')`,
		`INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity, amount_minor, price, source, created_at, updated_at) VALUES
			('h1','isa','i1','2026-02-01','buy',1000000000,-50000,'','import','` + ts + `','` + ts + `'),
			('h2','isa','i2','2026-02-01','holding',250000000,NULL,'','manual','` + ts + `','` + ts + `')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, instrument_id, dedupe_hash, created_at, updated_at) VALUES
			('t1','isa','2026-03-10','Alpha',1234,'GBP','income','dividend','i1','h1','` + ts + `','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b, err := ledger.Load(context.Background(), db, "2026-11-30")
	if err != nil {
		t.Fatal(err)
	}
	v := holdingsOf(b, b.Account("isa"), "USD")
	if len(v.Rows) != 2 || v.Total != "" {
		t.Fatalf("holdings = %+v", v)
	}
	alpha, beta := v.Rows[0], v.Rows[1]
	if alpha.Name != "Alpha Trust" || alpha.Value != "£500.00" || alpha.Detail != "10 units · £50.00 on 1 Feb 2026 · £12.34 dividends" ||
		alpha.Gain == nil || alpha.Gain.Text != "£0.00" {
		t.Errorf("alpha = %+v %+v", alpha, alpha.Gain)
	}
	if beta.Value != "—" || beta.Detail != "2.5 units · no price yet" || beta.Gain != nil {
		t.Errorf("beta = %+v", beta)
	}
	if len(v.Known) != 2 {
		t.Errorf("known = %v", v.Known)
	}
	if got := fmtPrice("1.2345", "GBP"); got != "£1.2345" {
		t.Errorf("price = %q", got)
	}
}

// The Savings page sums an account's holdings up in a line; the account's
// page lists each, valued once it has a price.
func TestHoldingsLine(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at) VALUES
			('isa','ISA','savings','#000','','` + ts + `','` + ts + `'),
			('cash','Cash','savings','#000','GBP','` + ts + `','` + ts + `')`,
		`INSERT INTO instruments (id, name, created_at, updated_at) VALUES
			('i1','Fund','` + ts + `','` + ts + `'), ('i2','Trust','` + ts + `','` + ts + `')`,
		`INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity, amount_minor, price, source, dedupe_hash, created_at, updated_at) VALUES
			('e1','isa','i1','2026-06-01','buy',1000000000,9900,'9.9','import','h1','` + ts + `','` + ts + `'),
			('e2','isa','i2','2026-06-01','holding',500000000,NULL,'','manual','h2','` + ts + `','` + ts + `')`,
		`INSERT INTO instrument_prices (id, instrument_id, date, price, currency, source, created_at) VALUES
			('p1','i1','2026-07-01','11.5','','manual','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b, err := ledger.Load(context.Background(), db, "2026-11-30")
	if err != nil {
		t.Fatal(err)
	}
	h := holdingsOf(b, b.Account("isa"), "GBP")
	if got := h.Line(); got != "2 investments" {
		t.Errorf("line with one unpriced = %q", got)
	}
	if len(h.Rows) != 2 || h.Rows[0].Value != "£115.00" || h.Rows[0].Gain == nil || h.Rows[0].Gain.Text != "+£16.00" || h.Rows[1].Value != "—" {
		t.Errorf("rows = %+v", h.Rows)
	}
	if _, err := db.Exec(`INSERT INTO instrument_prices (id, instrument_id, date, price, currency, source, created_at) VALUES
		('p2','i2','2026-07-01','2','','manual','` + ts + `')`); err != nil {
		t.Fatal(err)
	}
	b, _ = ledger.Load(context.Background(), db, "2026-11-30")
	if got := holdingsOf(b, b.Account("isa"), "GBP").Line(); got != "2 investments · £125.00" {
		t.Errorf("line = %q", got)
	}
	if got := holdingsOf(b, b.Account("cash"), "GBP").Line(); got != "" {
		t.Errorf("line with none = %q", got)
	}
	for minor, want := range map[int64]string{125000: "1250.00", 5: "0.05", 0: "0.00"} {
		if got := plainAmount(minor, "GBP"); got != want {
			t.Errorf("plainAmount(%d) = %q, want %q", minor, got, want)
		}
	}
}
