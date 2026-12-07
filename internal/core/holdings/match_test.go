package holdings

import (
	"testing"

	"github.com/ejagombar/Glowworm/internal/store"
)

// A dividend is matched to its investment by ISIN, ticker, an earlier
// linked dividend with its description, the investment's name or an
// abbreviation of it that fits only one; otherwise not at all.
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
			('ukc','UK Smaller Companies Fund','','','` + ts + `','` + ts + `')`,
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
}
