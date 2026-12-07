package holdings

import (
	"database/sql"
	"testing"

	"github.com/ejagombar/Glowworm/internal/store"
)

// Two alike trades in one statement are both kept; importing the
// statement again adds neither.
func TestInsertTradeAlikeInOneStatement(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at) VALUES ('a1','ISA','savings','#000','GBP','` + ts + `','` + ts + `')`,
		`INSERT INTO instruments (id, name, created_at, updated_at) VALUES ('i1','Fund','` + ts + `','` + ts + `')`,
		`INSERT INTO import_batches (id, filename, size_bytes, sha256, mime, status, created_at) VALUES
			('b1','a.csv',1,'x','csv','confirmed','` + ts + `'), ('b2','a.csv',1,'y','csv','confirmed','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	trade := func(batch string) Trade {
		return Trade{AccountID: "a1", InstrumentID: "i1", Date: "2026-06-01", Side: "buy", Quantity: 1000000000, AmountMinor: -10000, ImportBatchID: batch}
	}
	count := func() (n int) {
		_ = db.QueryRow(`SELECT COUNT(*) FROM holding_events`).Scan(&n)
		return n
	}
	insert := func(batch string) bool {
		var ok bool
		err := db.WithTx(func(tx *sql.Tx) error {
			var err error
			ok, err = InsertTrade(tx, trade(batch))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	first, second := insert("b1"), insert("b1")
	if !first || !second || count() != 2 {
		t.Errorf("two alike buys in one statement: %d kept", count())
	}
	if insert("b2") || count() != 2 {
		t.Errorf("the statement again added one: %d", count())
	}
}
