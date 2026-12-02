package store

import (
	"database/sql"
	"testing"
)

// openAt builds a database at schema version upTo, the way a release that
// shipped with only those migrations left it.
func openAt(t *testing.T, path string, upTo int) {
	t.Helper()
	raw, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err := raw.Exec(createMigrationsTable); err != nil {
		t.Fatal(err)
	}
	all, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range all {
		if m.version > upTo {
			break
		}
		tx, err := raw.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := applyMigration(tx, m); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
}

// v2.0.x databases (migration 1) gain a kind on every transaction and
// staged row, ” for all that were there, and keep everything else.
func TestMigration2KindKeepsExistingRows(t *testing.T) {
	path := t.TempDir() + "/old.db"
	openAt(t, path, 1)
	raw, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at) VALUES ('a1','ISA','savings','#000','GBP','t','t')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, dedupe_hash, created_at, updated_at)
			VALUES ('t1','a1','2026-06-01','Dividend',1234,'GBP','income','h','t','t')`,
		`INSERT INTO import_batches (id, filename, size_bytes, sha256, mime, status, created_at)
			VALUES ('b1','f.csv',1,'x','csv','awaiting_review','t')`,
		`INSERT INTO import_staging (id, batch_id, line_no, date, description, amount_minor, currency, created_at)
			VALUES ('s1','b1',2,'2026-06-01','Top up',500,'GBP','t')`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("%.40s: %v", q, err)
		}
	}
	_ = raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var kind, desc string
	var amount int64
	if err := db.QueryRow(`SELECT kind, description, amount_minor FROM transactions WHERE id = 't1'`).Scan(&kind, &desc, &amount); err != nil {
		t.Fatal(err)
	}
	if kind != "" || desc != "Dividend" || amount != 1234 {
		t.Errorf("transaction after upgrade: kind %q, %q, %d", kind, desc, amount)
	}
	if err := db.QueryRow(`SELECT kind FROM import_staging WHERE id = 's1'`).Scan(&kind); err != nil || kind != "" {
		t.Errorf("staged row after upgrade: kind %q, %v", kind, err)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_tx_account_date_kind'`).Scan(&n)
	if n != 1 {
		t.Error("the ledger's covering index is missing")
	}
	if _, err := db.Exec(`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, dedupe_hash, created_at, updated_at)
		VALUES ('t2','a1','2026-06-02','Interest',5,'GBP','income','interest','h2','t','t')`); err != nil {
		t.Fatal(err)
	}
}

// Databases at migration 2 gain the holdings tables; their transactions
// and staged rows keep everything, with no investment.
func TestMigration3HoldingsKeepsExistingRows(t *testing.T) {
	path := t.TempDir() + "/old.db"
	openAt(t, path, 2)
	raw, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at) VALUES ('a1','ISA','savings','#000','GBP','t','t')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, dedupe_hash, created_at, updated_at)
			VALUES ('t1','a1','2026-06-01','Trust',1234,'GBP','income','dividend','h','t','t')`,
		`INSERT INTO import_batches (id, filename, size_bytes, sha256, mime, status, created_at)
			VALUES ('b1','f.csv',1,'x','csv','awaiting_review','t')`,
		`INSERT INTO import_staging (id, batch_id, line_no, date, description, amount_minor, currency, kind, created_at)
			VALUES ('s1','b1',2,'2026-06-01','Top up',500,'GBP','deposit','t')`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("%.40s: %v", q, err)
		}
	}
	_ = raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var kind string
	var inst sql.NullString
	if err := db.QueryRow(`SELECT kind, instrument_id FROM transactions WHERE id = 't1'`).Scan(&kind, &inst); err != nil {
		t.Fatal(err)
	}
	if kind != "dividend" || inst.Valid {
		t.Errorf("transaction after upgrade: kind %q, instrument %v", kind, inst)
	}
	var holding string
	if err := db.QueryRow(`SELECT kind, holding FROM import_staging WHERE id = 's1'`).Scan(&kind, &holding); err != nil || kind != "deposit" || holding != "" {
		t.Errorf("staged row after upgrade: %q %q %v", kind, holding, err)
	}
	var before, after int
	_ = db.QueryRow(`SELECT n FROM ledger_version`).Scan(&before)
	for _, q := range []string{
		`INSERT INTO instruments (id, name, created_at, updated_at) VALUES ('i1','Trust','t','t')`,
		`INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity, amount_minor, source, created_at, updated_at)
			VALUES ('h1','a1','i1','2026-06-01','holding',1000000000,50000,'manual','t','t')`,
		`INSERT INTO instrument_prices (id, instrument_id, date, price, currency, source, created_at)
			VALUES ('p1','i1','2026-06-01','5.10','GBP','manual','t')`,
		`UPDATE transactions SET instrument_id = 'i1' WHERE id = 't1'`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%.40s: %v", q, err)
		}
	}
	_ = db.QueryRow(`SELECT n FROM ledger_version`).Scan(&after)
	if after-before != 4 {
		t.Errorf("ledger version moved %d times, want 4", after-before)
	}
}
