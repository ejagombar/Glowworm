package server

import (
	"context"
	"strings"
	"testing"

	"github.com/ejagombar/Glowworm/internal/core/ledger"
	"github.com/ejagombar/Glowworm/internal/store"
)

// An account's returns are for the selected period: dividends, interest
// and fees on the day they're paid, growth on the day a balance is
// recorded, split by kind once the transactions show any.
func TestReturnsOfPeriod(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, opening_balance_minor, opening_balance_date, created_at, updated_at) VALUES
			('isa','ISA','savings','#000','GBP',100000,'2026-01-01','` + ts + `','` + ts + `'),
			('cash','Cash ISA','savings','#000','GBP',100000,'2026-01-01','` + ts + `','` + ts + `')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, dedupe_hash, created_at, updated_at) VALUES
			('t1','isa','2026-02-10','Trust',1000,'GBP','return','dividend','h1','` + ts + `','` + ts + `'),
			('t2','isa','2026-03-10','Trust',2000,'GBP','return','dividend','h2','` + ts + `','` + ts + `'),
			('t3','isa','2026-04-10','Trust',500,'GBP','return','dividend','h3','` + ts + `','` + ts + `')`,
		`INSERT INTO valuations (id, account_id, value_minor, date, source, created_at, updated_at) VALUES
			('v1','isa',105000,'2026-03-01','manual','` + ts + `','` + ts + `'),
			('v2','isa',110000,'2026-04-01','manual','` + ts + `','` + ts + `'),
			('v3','cash',101000,'2026-04-01','manual','` + ts + `','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b, err := ledger.Load(context.Background(), db, "2026-11-30")
	if err != nil {
		t.Fatal(err)
	}
	rows := func(r *savingsReturns) string {
		var got []string
		for _, row := range r.Rows {
			cells := []string{row.Label}
			for _, c := range row.Cells {
				cells = append(cells, c.Text)
			}
			got = append(got, strings.Join(cells, " "))
		}
		return strings.Join(got, "|")
	}
	isa := b.Account("isa")
	// Growth: 105000 - 100000 - 1000 = 4000 on 1 Mar; 110000 - 105000 - 2000 = 3000 on 1 Apr.
	for _, c := range []struct{ from, to, rows, note string }{
		{"", "", "Dividends +£35.00|Growth +£70.00|Returns +£105.00", ""},
		{"2026-03-05", "2026-11-30", "Dividends +£25.00|Growth +£30.00|Returns +£55.00",
			"Growth is measured from the balance on 1 Mar 2026, before the period starts."},
		{"2026-01-01", "2026-03-01", "Dividends +£10.00|Growth +£40.00|Returns +£50.00", ""},
		{"2026-04-05", "2026-11-30", "Dividends +£5.00|Growth £0.00|Returns +£5.00",
			"No balance was recorded in this period, so there's no growth to show."},
	} {
		r := returnsOf(isa, "GBP", c.from, c.to, "Period")
		if r == nil || r.Period != "Period" || rows(r) != c.rows || r.Note != c.note {
			t.Errorf("%s..%s: %+v, rows %q", c.from, c.to, r, rows(r))
		}
	}
	if r := returnsOf(isa, "GBP", "2026-05-01", "2026-11-30", "Period"); r != nil {
		t.Errorf("nothing earned or recorded, yet %+v", r)
	}
	// Nothing but growth: one row.
	if c := returnsOf(b.Account("cash"), "GBP", "", "", "All time"); c == nil || rows(c) != "Returns +£10.00" {
		t.Errorf("cash returns = %+v", c)
	}
	// The period tables widgets use agree.
	var growth int64
	for _, p := range isa.Periods("month", "2026-03-05", "2026-11-30", b.Today) {
		if p.Start >= "2026-03-05" {
			growth += p.Growth
		}
	}
	if growth != 3000 {
		t.Errorf("account_periods growth from April = %d", growth)
	}
}
