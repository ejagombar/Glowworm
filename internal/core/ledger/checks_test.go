package ledger

import (
	"context"
	"strconv"
	"testing"

	"github.com/ejagombar/Glowworm/internal/store"
)

// Each recorded balance is set against the transactions since the balance
// before: a savings account's difference is its returns, another account's
// a divergence. A first value with no opening balance before it is a start.
func TestChecks(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	tx := func(id, acc, date string, amount int64, typ string) string {
		return `('` + id + `','` + acc + `','` + date + `','x',` + strconv.FormatInt(amount, 10) + `,'GBP','` + typ + `','h` + id + `','` + ts + `','` + ts + `')`
	}
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, opening_balance_minor, opening_balance_date, created_at, updated_at) VALUES
			('isa','ISA','savings','#000','GBP',1000,'2026-01-01','` + ts + `','` + ts + `'),
			('cur','Current','debit','#000','GBP',0,NULL,'` + ts + `','` + ts + `')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, dedupe_hash, created_at, updated_at) VALUES ` +
			tx("t1", "isa", "2026-02-01", 500, "transfer") + `,` + tx("t2", "cur", "2026-01-20", -100, "expense"),
		`INSERT INTO valuations (id, account_id, value_minor, date, source, created_at, updated_at) VALUES
			('v1','isa',1600,'2026-03-01','manual','` + ts + `','` + ts + `'),
			('v2','isa',1650,'2026-04-01','manual','` + ts + `','` + ts + `'),
			('v3','cur',300,'2026-01-10','manual','` + ts + `','` + ts + `'),
			('v4','cur',190,'2026-02-01','manual','` + ts + `','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b, err := Load(context.Background(), db, "2026-11-30")
	if err != nil {
		t.Fatal(err)
	}
	isa := b.Account("isa").Checks()
	if len(isa) != 2 || isa[0] != (Check{Date: "2026-03-01", Value: 1600, Diff: 100, Since: "2026-01-01", Flows: Flows{Deposits: 500}}) ||
		isa[1] != (Check{Date: "2026-04-01", Value: 1650, Diff: 50, Since: "2026-03-01"}) {
		t.Errorf("isa = %+v", isa)
	}
	cur := b.Account("cur")
	cs := cur.Checks()
	if len(cs) != 2 || !cs[0].Start || cs[0].Diff != 0 || cs[1] != (Check{Date: "2026-02-01", Value: 190, Diff: -10, Since: "2026-01-10", Flows: Flows{Spend: 100}}) || cs[1].Expected() != 200 {
		t.Errorf("cur = %+v", cs)
	}
	if c, ok := cur.CheckOn("2026-01-15"); !ok || !c.Start {
		t.Errorf("on 15 Jan: %+v %v", c, ok)
	}
	if _, ok := cur.CheckOn("2026-01-05"); ok {
		t.Error("a check before any balance")
	}
	// A savings account's growth is spread over the days since the balance
	// before (100 over the 59 to 1 Mar: 51 by 31 Jan); another account's
	// divergence stays on the day it's found.
	acc := b.Account("isa")
	if _, g := acc.Between("2026-01-01", "2026-01-31"); g != 51 || acc.BalanceOn("2026-01-31") != 1051 {
		t.Errorf("isa in Jan: growth %d, balance %d", g, acc.BalanceOn("2026-01-31"))
	}
	if _, g := cur.Between("2026-01-11", "2026-01-31"); g != 0 || cur.BalanceOn("2026-01-31") != 200 {
		t.Errorf("cur in Jan: growth %d, balance %d", g, cur.BalanceOn("2026-01-31"))
	}
	if _, g := cur.Between("2026-02-01", "2026-02-01"); g != -10 {
		t.Errorf("cur on 1 Feb: growth %d", g)
	}
}

// A savings account's dividends, interest and fees (returns) are counted
// apart from its income and spending, and with its growth make its
// returns. Dividends after its latest balance wait for the next one.
func TestReturnsByKind(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	tx := func(id, date string, amount int64, typ, kind string) string {
		return `('` + id + `','isa','` + date + `','x',` + strconv.FormatInt(amount, 10) + `,'GBP','` + typ + `','` + kind + `','h` + id + `','` + ts + `','` + ts + `')`
	}
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, opening_balance_minor, opening_balance_date, created_at, updated_at) VALUES
			('isa','ISA','savings','#000','GBP',10000,'2026-01-01','` + ts + `','` + ts + `')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, dedupe_hash, created_at, updated_at) VALUES ` +
			tx("t1", "2026-02-01", 2000, "transfer", "") + `,` +
			tx("t2", "2026-02-10", 300, "return", "dividend") + `,` +
			tx("t3", "2026-02-15", 5, "return", "interest") + `,` +
			tx("t4", "2026-02-20", -25, "return", "fee") + `,` +
			tx("t5", "2026-02-21", 1000, "income", "") + `,` + // an employer's contribution, say
			tx("t6", "2026-03-01", 100, "return", "dividend") + `,` + // on the day of the balance
			tx("t7", "2026-04-01", 200, "return", "dividend"), // after the latest balance
		`INSERT INTO valuations (id, account_id, value_minor, date, source, created_at, updated_at) VALUES
			('v1','isa',14000,'2026-03-01','manual','` + ts + `','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b, err := Load(context.Background(), db, "2026-11-30")
	if err != nil {
		t.Fatal(err)
	}
	a := b.Account("isa")
	cs := a.Checks()
	if len(cs) != 1 {
		t.Fatalf("checks = %+v", cs)
	}
	c := cs[0]
	// 10000 + 2000 + 300 + 5 - 25 + 1000 + 100 = 13380 expected; 14000 recorded.
	want := Flows{Deposits: 2000, Income: 1000, Dividends: 400, Interest: 5, Fees: 25}
	if c.Flows != want || c.Diff != 620 {
		t.Errorf("check = %+v, want flows %+v and growth 620", c, want)
	}
	if r := c.Returns(); r != 400+5-25+620 {
		t.Errorf("returns = %d", r)
	}
	if f := a.FlowsAfter(c.Date); f.Dividends != 200 || f.Income != 0 {
		t.Errorf("after the balance: %+v", f)
	}
	ps := a.Periods("year", "", "", b.Today)
	if len(ps) != 1 || ps[0].Flows.Dividends != 600 || ps[0].Flows.Fees != 25 || ps[0].Growth != 620 {
		t.Errorf("year = %+v", ps)
	}
}
