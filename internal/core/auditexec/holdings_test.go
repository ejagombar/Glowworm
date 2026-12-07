package auditexec_test

import (
	"fmt"
	"testing"

	"github.com/ejagombar/Glowworm/internal/clock"
	"github.com/ejagombar/Glowworm/internal/core/audit"
	"github.com/ejagombar/Glowworm/internal/core/auditexec"
	"github.com/ejagombar/Glowworm/internal/core/holdings"
	"github.com/ejagombar/Glowworm/internal/importer"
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

// An imported buy can be edited (into a sell, with new units and amount)
// and deleted; both are undone and redone.
func TestEditAndDeleteTrade(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at) VALUES ('a1','ISA','savings','#000','GBP','` + ts + `','` + ts + `')`,
		`INSERT INTO instruments (id, name, created_at, updated_at) VALUES ('i1','Fund','` + ts + `','` + ts + `')`,
		`INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity, amount_minor, price, source, dedupe_hash, created_at, updated_at)
			VALUES ('e1','a1','i1','2026-06-01','buy',100000000000,99000,'9.9','import','h1','` + ts + `','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	writer := &audit.Writer{DB: db}
	svc := &holdings.Service{DB: db, Audit: writer, Clock: clock.New("Europe/London")}
	engine := audit.NewEngine(db, writer)
	x := &auditexec.Executor{DB: db, Txs: &repos.Transactions{DB: db}, Accounts: &repos.Accounts{DB: db}, Categories: &repos.Categories{DB: db}}
	state := func() string {
		var date, typ, price, dh string
		var q, amount int64
		var deleted *string
		_ = db.QueryRow(`SELECT date, type, quantity, amount_minor, price, dedupe_hash, deleted_at FROM holding_events WHERE id = 'e1'`).
			Scan(&date, &typ, &q, &amount, &price, &dh, &deleted)
		s := fmt.Sprintf("%s %s %d %d %q %s", date, typ, q, amount, price, dh)
		if deleted != nil {
			s += " deleted"
		}
		return s
	}
	orig := state()
	if err := svc.UpdateEvent("a1", "e1", holdings.EventInput{Date: "2026-06-03", Type: "sell", Quantity: "40", Amount: "£1,000.00"}); err != nil {
		t.Fatal(err)
	}
	edited := state()
	if edited != `2026-06-03 sell 4000000000 100000 "" h1` {
		t.Errorf("after edit: %s", edited)
	}
	if err := svc.UpdateEvent("a1", "e1", holdings.EventInput{Type: "holding", Quantity: "1"}); err == nil {
		t.Error("a sell became a holding")
	}
	if err := svc.UpdateEvent("a1", "e1", holdings.EventInput{Quantity: "40"}); err == nil {
		t.Error("a sell lost its amount")
	}
	var e int64
	_ = db.QueryRow(`SELECT id FROM audit_entries WHERE action = 'holding_event.edited'`).Scan(&e)
	if _, err := engine.Undo(e, x.Apply); err != nil {
		t.Fatal(err)
	}
	if state() != orig {
		t.Errorf("after undo: %s, want %s", state(), orig)
	}
	if _, err := engine.Redo([]int64{e}, x.Apply); err != nil {
		t.Fatal(err)
	}
	if state() != edited {
		t.Errorf("after redo: %s", state())
	}
	if err := svc.DeleteEvent("a1", "e1"); err != nil {
		t.Fatal(err)
	}
	if state() != edited+" deleted" {
		t.Errorf("after delete: %s", state())
	}
	_ = db.QueryRow(`SELECT id FROM audit_entries WHERE action = 'holding_event.deleted'`).Scan(&e)
	if _, err := engine.Undo(e, x.Apply); err != nil {
		t.Fatal(err)
	}
	if state() != edited {
		t.Errorf("after undoing the delete: %s", state())
	}
	evs, err := svc.Events("a1", "i1")
	if err != nil || len(evs) != 1 || evs[0].Units != "40" || *evs[0].AmountMinor != 100000 {
		t.Errorf("events = %+v %v", evs, err)
	}
}

// A holding recorded with what it's worth sets the price that day (worth
// over units); the holding and the price are undone on their own.
func TestHoldingWorthSetsPrice(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at)
		VALUES ('a1','ISA','savings','#000','','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	writer := &audit.Writer{DB: db}
	svc := &holdings.Service{DB: db, Audit: writer, Clock: clock.New("Europe/London")}
	engine := audit.NewEngine(db, writer)
	x := &auditexec.Executor{DB: db, Txs: &repos.Transactions{DB: db}, Accounts: &repos.Accounts{DB: db}, Categories: &repos.Categories{DB: db}}

	if _, err := svc.RecordHolding("a1", holdings.HoldingInput{Ident: holdings.Ident{Name: "Fund"}, Date: "2026-06-01", Quantity: "12.5", Value: "£1,000.00"}); err != nil {
		t.Fatal(err)
	}
	var price, date string
	if err := db.QueryRow(`SELECT price, date FROM instrument_prices WHERE deleted_at IS NULL`).Scan(&price, &date); err != nil || price != "80" || date != "2026-06-01" {
		t.Fatalf("price = %q on %s, %v", price, date, err)
	}
	var e int64
	_ = db.QueryRow(`SELECT id FROM audit_entries WHERE action = 'price.recorded'`).Scan(&e)
	if _, err := engine.Undo(e, x.Apply); err != nil {
		t.Fatal(err)
	}
	var held, prices int
	_ = db.QueryRow(`SELECT COUNT(*) FROM holding_events WHERE deleted_at IS NULL`).Scan(&held)
	_ = db.QueryRow(`SELECT COUNT(*) FROM instrument_prices WHERE deleted_at IS NULL`).Scan(&prices)
	if held != 1 || prices != 0 {
		t.Errorf("after undoing the price: %d holdings, %d prices", held, prices)
	}

	if _, err := svc.RecordHolding("a1", holdings.HoldingInput{Ident: holdings.Ident{Name: "Fund"}, Quantity: "0", Value: "10"}); err == nil {
		t.Error("a worth with no units was taken")
	}
	for in, want := range map[[2]string]string{{"1,234.56", "3"}: "411.52", {"10", "3"}: "3.33333333", {"0.01", "1000"}: "0.00001"} {
		q, _ := importer.ParseQuantity(in[1])
		if got, err := holdings.PriceOfValue(in[0], q, "GBP"); err != nil || got != want {
			t.Errorf("PriceOfValue(%s, %s) = %q, %v; want %s", in[0], in[1], got, err, want)
		}
	}
}

// A dividend linked by hand is undone and redone; only a dividend in a
// savings account can be linked.
func TestLinkDividend(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at) VALUES
			('a1','ISA','savings','#000','GBP','` + ts + `','` + ts + `'), ('c1','Current','debit','#000','GBP','` + ts + `','` + ts + `')`,
		`INSERT INTO instruments (id, name, created_at, updated_at) VALUES ('i1','Murray International Trust','` + ts + `','` + ts + `')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, dedupe_hash, created_at, updated_at) VALUES
			('d1','a1','2026-03-01','Murray Int',100,'GBP','return','dividend','h1','` + ts + `','` + ts + `'),
			('d2','c1','2026-03-01','Murray Int',100,'GBP','return','dividend','h2','` + ts + `','` + ts + `'),
			('n1','a1','2026-03-01','Interest',100,'GBP','return','interest','h3','` + ts + `','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	writer := &audit.Writer{DB: db}
	svc := &holdings.Service{DB: db, Audit: writer, Clock: clock.New("Europe/London")}
	engine := audit.NewEngine(db, writer)
	x := &auditexec.Executor{DB: db, Txs: &repos.Transactions{DB: db}, Accounts: &repos.Accounts{DB: db}, Categories: &repos.Categories{DB: db}}
	linked := func() string {
		var id string
		_ = db.QueryRow(`SELECT COALESCE(instrument_id, '') FROM transactions WHERE id = 'd1'`).Scan(&id)
		return id
	}
	if err := svc.LinkDividend("d1", "murray international trust"); err != nil {
		t.Fatal(err)
	}
	if linked() != "i1" {
		t.Fatalf("linked to %q", linked())
	}
	var e int64
	_ = db.QueryRow(`SELECT id FROM audit_entries WHERE action = 'dividend.linked'`).Scan(&e)
	if _, err := engine.Undo(e, x.Apply); err != nil {
		t.Fatal(err)
	}
	if linked() != "" {
		t.Errorf("after undo: %q", linked())
	}
	if _, err := engine.Redo([]int64{e}, x.Apply); err != nil {
		t.Fatal(err)
	}
	if linked() != "i1" {
		t.Errorf("after redo: %q", linked())
	}
	if err := svc.LinkDividend("d1", ""); err != nil || linked() != "" {
		t.Errorf("unlink: %q, %v", linked(), err)
	}
	if err := svc.LinkDividend("d2", "Murray International Trust"); err == nil {
		t.Error("linked a dividend in a current account")
	}
	if err := svc.LinkDividend("n1", "Murray International Trust"); err == nil {
		t.Error("linked interest")
	}
}
