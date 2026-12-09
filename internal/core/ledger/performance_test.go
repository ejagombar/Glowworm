package ledger

import (
	"context"
	"math"
	"strconv"
	"testing"

	"github.com/ejagombar/Glowworm/internal/store"
)

// A savings account's return over a window is weighted by how long each
// pound was in: money paid in halfway through earns over half the time.
// An investment's counts its buys, sells and dividends the same way.
func TestPerformance(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	const unit = quantityScale
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, opening_balance_minor, opening_balance_date, created_at, updated_at) VALUES
			('flat','Flat ISA','savings','#000','GBP',1000000,'2026-01-01','` + ts + `','` + ts + `'),
			('topped','Topped ISA','savings','#000','GBP',1000000,'2026-01-01','` + ts + `','` + ts + `'),
			('empty','Empty','savings','#000','GBP',0,'2026-01-01','` + ts + `','` + ts + `')`,
		`INSERT INTO instruments (id, name, isin, ticker, created_at, updated_at) VALUES ('fund','Fund','','','` + ts + `','` + ts + `'),
			('nocost','No Cost','','','` + ts + `','` + ts + `')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, instrument_id, dedupe_hash, created_at, updated_at) VALUES
			('t1','topped','2026-07-02','Top up',1000000,'GBP','transfer','',NULL,'h1','` + ts + `','` + ts + `'),
			('t2','flat','2026-07-01','Fund',2000,'GBP','return','dividend','fund','h2','` + ts + `','` + ts + `')`,
		`INSERT INTO valuations (id, account_id, value_minor, date, source, created_at, updated_at) VALUES
			('v1','flat',1100000,'2026-12-31','manual','` + ts + `','` + ts + `'),
			('v2','topped',2100000,'2026-12-31','manual','` + ts + `','` + ts + `')`,
		`INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity, amount_minor, price, source, created_at, updated_at) VALUES
			('e1','flat','fund','2026-01-01','buy',` + strconv.FormatInt(10*unit, 10) + `,100000,'100','import','` + ts + `','` + ts + `'),
			('e2','flat','nocost','2026-06-01','holding',` + strconv.FormatInt(5*unit, 10) + `,NULL,'','manual','` + ts + `','` + ts + `')`,
		`INSERT INTO instrument_prices (id, instrument_id, date, price, currency, source, created_at) VALUES
			('p1','fund','2026-07-01','105','GBP','manual','` + ts + `'),
			('p2','fund','2026-12-31','110','GBP','manual','` + ts + `'),
			('p3','nocost','2026-12-31','2','GBP','manual','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b, err := Load(context.Background(), db, "2026-12-31")
	if err != nil {
		t.Fatal(err)
	}
	near := func(got, want, tol float64) bool { return math.Abs(got-want) <= tol }

	// £10,000 for the year, £11,000 at the end (the dividend's in the
	// balance, so it's part of the growth): 10%.
	p, ok := b.AccountPerformance(b.Account("flat"), "", "")
	if !ok || p.Start != "2026-01-01" || p.End != "2026-12-31" || p.Opening != 1000000 || p.Closing != 1100000 ||
		p.PaidIn != 0 || p.Returns != 100000 || !p.RateKnown || !near(p.Rate, 0.10, 1e-9) || !near(p.AnnualRate, 0.10, 1e-3) {
		t.Errorf("flat = %+v", p)
	}
	// Another £10,000 halfway: £1,000 on about £15,000 for the year.
	p, _ = b.AccountPerformance(b.Account("topped"), "2026-01-01", "2026-12-31")
	if p.PaidIn != 1000000 || p.Returns != 100000 || !near(p.Rate, 0.0669, 0.001) {
		t.Errorf("topped = %+v", p)
	}
	// Clamped to the account's start and today.
	if p, _ = b.AccountPerformance(b.Account("topped"), "0000-01-01", "9999-12-31"); p.Start != "2026-01-01" || p.End != "2026-12-31" {
		t.Errorf("clamped = %+v", p)
	}
	// Nothing in it: no rate.
	if p, ok = b.AccountPerformance(b.Account("empty"), "", ""); !ok || p.RateKnown {
		t.Errorf("empty = %+v", p)
	}

	// The fund: £1,000 in, £20 paid out midway, worth £1,100: just over 12%.
	p, ok = b.HoldingPerformance(b.Account("flat"), "fund", "", "")
	if !ok || p.Opening != 0 || p.PaidIn != 100000 || p.Dividends != 2000 || p.Closing != 110000 || p.Returns != 12000 ||
		!near(p.Rate, 0.1205, 0.001) {
		t.Errorf("fund = %+v", p)
	}
	// From July: worth £1,050 the day before, £1,100 at the end.
	p, _ = b.HoldingPerformance(b.Account("flat"), "fund", "2026-07-02", "")
	if p.Opening != 105000 || p.PaidIn != 0 || p.Dividends != 0 || p.Returns != 5000 || !near(p.Rate, 5000.0/105000, 1e-6) {
		t.Errorf("fund from July = %+v", p)
	}
	// Before its first recorded price, the buy's prices it: no change.
	if p, ok = b.HoldingPerformance(b.Account("flat"), "fund", "2026-03-01", "2026-03-31"); !ok || !p.RateKnown || !near(p.Rate, 0, 1e-9) {
		t.Errorf("fund in March = %+v", p)
	}
	// Recorded without a cost: worth £10, but what went in isn't known.
	if p, ok = b.HoldingPerformance(b.Account("flat"), "nocost", "", ""); !ok || p.Closing != 1000 || !p.ValuesKnown || p.PaidInKnown || p.RateKnown {
		t.Errorf("no cost = %+v", p)
	}
	// Before it was bought: nothing.
	if _, ok = b.HoldingPerformance(b.Account("flat"), "fund", "2025-01-01", "2025-12-31"); ok {
		t.Error("a holding before its first buy")
	}
}
