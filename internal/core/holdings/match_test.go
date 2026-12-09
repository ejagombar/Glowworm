package holdings

import (
	"testing"

	"github.com/ejagombar/Glowworm/internal/store"
)

// A dividend is matched to its investment by ISIN, ticker, an earlier
// linked dividend with its description, the investment's name or an
// abbreviation of it that fits only one; otherwise not at all. An
// investment with nothing left (its holding undone) isn't matched.
func TestMatchDividend(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at) VALUES
			('a1','ISA','savings','#000','GBP','` + ts + `','` + ts + `'), ('a2','GIA','savings','#000','GBP','` + ts + `','` + ts + `')`,
		`INSERT INTO instruments (id, name, isin, ticker, created_at, updated_at) VALUES
			('murray','Murray International Trust','GB0006111123','MYI','` + ts + `','` + ts + `'),
			('fc','F&C Investment Trust','','FCIT','` + ts + `','` + ts + `'),
			('gg','Global Growth Fund','','','` + ts + `','` + ts + `'),
			('gi','Global Index Fund','','','` + ts + `','` + ts + `'),
			('ukc','UK Smaller Companies Fund','','','` + ts + `','` + ts + `'),
			('gone','Gone Holdings Plc','GB0000000001','GONE','` + ts + `','` + ts + `')`,
		`INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity, source, created_at, updated_at, deleted_at) VALUES
			('e1','a1','murray','2026-01-01','holding',1,'manual','` + ts + `','` + ts + `',NULL),
			('e2','a1','fc','2026-01-01','holding',1,'manual','` + ts + `','` + ts + `',NULL),
			('e3','a1','gg','2026-01-01','holding',1,'manual','` + ts + `','` + ts + `',NULL),
			('e4','a1','gi','2026-01-01','holding',1,'manual','` + ts + `','` + ts + `',NULL),
			('e5','a1','gone','2026-01-01','holding',1,'manual','` + ts + `','` + ts + `','` + ts + `')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, instrument_id, dedupe_hash, created_at, updated_at) VALUES
			('t1','a2','2026-03-01','UK Small Companies',100,'GBP','return','dividend','ukc','h1','` + ts + `','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		id   Ident
		desc string
		want string
	}{
		{Ident{ISIN: "GB0006111123"}, "Anything", "murray"},
		{Ident{Ticker: "fcit"}, "Anything", "fc"},
		{Ident{}, "uk small companies", "ukc"}, // linked before, in another account
		{Ident{}, "Global Growth Fund", "gg"},
		{Ident{}, "Murray Int", "murray"},
		{Ident{}, "DIV F&C Trust", "fc"},
		{Ident{}, "Global Growth", "gg"},
		{Ident{}, "Global", ""}, // two fit
		{Ident{}, "Interest", ""},
		{Ident{ISIN: "GB0000000000"}, "Unknown Plc", ""},
		{Ident{ISIN: "GB0000000001"}, "Gone Holdings Plc", ""},
		{Ident{Ticker: "GONE"}, "Gone Holdings", ""},
	} {
		got, ok, err := MatchDividend(db, "a1", c.id, c.desc)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			got = ""
		}
		if got != c.want {
			t.Errorf("MatchDividend(%+v, %q) = %q, want %q", c.id, c.desc, got, c.want)
		}
	}
	// Suggested investments are those in use: each with a holding left, or
	// a linked dividend (ukc).
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM instruments WHERE ` + InUse).Scan(&n); err != nil || n != 5 {
		t.Errorf("in use = %d, %v; want all but the one undone", n, err)
	}
}
