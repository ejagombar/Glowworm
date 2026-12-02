package auditexec_test

import (
	"testing"

	"github.com/ejagombar/Glowworm/internal/clock"
	"github.com/ejagombar/Glowworm/internal/core/audit"
	"github.com/ejagombar/Glowworm/internal/core/auditexec"
	"github.com/ejagombar/Glowworm/internal/core/holdings"
	"github.com/ejagombar/Glowworm/internal/store"
	"github.com/ejagombar/Glowworm/internal/store/repos"
)

// A holding and a price set by hand are undone and redone by their own ids.
func TestUndoHoldingAndPrice(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at)
		VALUES ('a1','ISA','savings','#000','GBP','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	writer := &audit.Writer{DB: db}
	svc := &holdings.Service{DB: db, Audit: writer, Clock: clock.New("Europe/London")}
	engine := audit.NewEngine(db, writer)
	x := &auditexec.Executor{DB: db, Txs: &repos.Transactions{DB: db}, Accounts: &repos.Accounts{DB: db}, Categories: &repos.Categories{DB: db}}

	hid, err := svc.RecordHolding("a1", holdings.HoldingInput{Ident: holdings.Ident{Name: "World Fund"}, Date: "2026-06-01", Quantity: "12.5", Cost: "1000"})
	if err != nil {
		t.Fatal(err)
	}
	var inst string
	_ = db.QueryRow(`SELECT instrument_id FROM holding_events WHERE id = ?`, hid).Scan(&inst)
	pid, err := svc.RecordPrice("a1", inst, holdings.PriceInput{Date: "2026-06-02", Price: "£84.50"})
	if err != nil {
		t.Fatal(err)
	}
	var price string
	_ = db.QueryRow(`SELECT price FROM instrument_prices WHERE id = ?`, pid).Scan(&price)
	if price != "84.5" {
		t.Errorf("price stored as %q", price)
	}
	live := func(table, id string) bool {
		var n int
		_ = db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE id = ? AND deleted_at IS NULL`, id).Scan(&n)
		return n == 1
	}
	entry := func(action string) int64 {
		var id int64
		if err := db.QueryRow(`SELECT id FROM audit_entries WHERE action = ?`, action).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	for _, c := range []struct{ action, table, id string }{
		{"price.recorded", "instrument_prices", pid}, {"holding.recorded", "holding_events", hid},
	} {
		e := entry(c.action)
		if _, err := engine.Undo(e, x.Apply); err != nil {
			t.Fatalf("undo %s: %v", c.action, err)
		}
		if live(c.table, c.id) {
			t.Errorf("%s still there after undo", c.action)
		}
		if _, err := engine.Redo([]int64{e}, x.Apply); err != nil {
			t.Fatalf("redo %s: %v", c.action, err)
		}
		if !live(c.table, c.id) {
			t.Errorf("%s not back after redo", c.action)
		}
	}

	if _, err := svc.RecordHolding("a1", holdings.HoldingInput{Ident: holdings.Ident{Name: "X"}, Quantity: "lots"}); err == nil {
		t.Error("a quantity of lots was taken")
	}
}
