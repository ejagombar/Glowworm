package server

import (
	"context"
	"strings"
	"testing"

	"github.com/ejagombar/Glowworm/internal/core/ledger"
	"github.com/ejagombar/Glowworm/internal/store"
)

// The Savings card splits returns into dividends, interest, fees and
// growth once the transactions show any, at the latest update and in all,
// and notes what's been earned since the latest update.
func TestReturnsOfSplitsByKind(t *testing.T) {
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
	r := returnsOf(b.Account("isa"), "GBP")
	if r == nil || len(r.Heads) != 2 || r.Heads[0].Since != "1 Mar 2026" || r.Heads[1].Since != "1 Jan 2026" {
		t.Fatalf("returns = %+v", r)
	}
	var got []string
	for _, row := range r.Rows {
		cells := []string{row.Label}
		for _, c := range row.Cells {
			cells = append(cells, c.Text)
		}
		got = append(got, strings.Join(cells, " "))
	}
	// Growth: 105000 - 100000 - 1000 = 4000 to March; 110000 - 105000 - 2000 = 3000 to April.
	want := []string{"Dividends +£20.00 +£30.00", "Growth +£30.00 +£70.00", "Returns +£50.00 +£100.00"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("rows = %q, want %q", got, want)
	}
	if r.PendingSince != "1 Apr 2026" || len(r.Pending) != 1 || r.Pending[0].Text != "+£5.00" {
		t.Errorf("pending = %s %+v", r.PendingSince, r.Pending)
	}

	// Nothing but growth: one row, one column, as before.
	c := returnsOf(b.Account("cash"), "GBP")
	if c == nil || len(c.Rows) != 1 || c.Rows[0].Label != "Returns" || c.Rows[0].Cells[0].Text != "+£10.00" || len(c.Pending) != 0 {
		t.Errorf("cash returns = %+v", c)
	}
}
