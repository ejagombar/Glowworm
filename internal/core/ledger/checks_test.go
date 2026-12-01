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
	if len(isa) != 2 || isa[0] != (Check{Date: "2026-03-01", Value: 1600, Diff: 100, Since: "2026-01-01"}) ||
		isa[1] != (Check{Date: "2026-04-01", Value: 1650, Diff: 50, Since: "2026-03-01"}) {
		t.Errorf("isa = %+v", isa)
	}
	cur := b.Account("cur")
	cs := cur.Checks()
	if len(cs) != 2 || !cs[0].Start || cs[0].Diff != 0 || cs[1] != (Check{Date: "2026-02-01", Value: 190, Diff: -10, Since: "2026-01-10"}) || cs[1].Expected() != 200 {
		t.Errorf("cur = %+v", cs)
	}
	if c, ok := cur.CheckOn("2026-01-15"); !ok || !c.Start {
		t.Errorf("on 15 Jan: %+v %v", c, ok)
	}
	if _, ok := cur.CheckOn("2026-01-05"); ok {
		t.Error("a check before any balance")
	}
}
