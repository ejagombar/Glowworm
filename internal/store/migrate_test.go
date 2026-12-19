package store

import (
	"database/sql"
	"strconv"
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

// Migration 4 rebuilds transactions for the 'return' type: every row,
// transfer link and reference survives, dividends, interest and fees
// already imported become returns without a category, and the table's
// indexes, triggers and foreign keys work as before.
func TestMigration4ReturnTypeKeepsEverything(t *testing.T) {
	path := t.TempDir() + "/old.db"
	openAt(t, path, 3)
	raw, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	tx := func(id, acc string, amount int, typ, kind, cat string) string {
		c := "NULL"
		if cat != "" {
			c = "'" + cat + "'"
		}
		return `('` + id + `','` + acc + `','2026-06-01','` + id + `',` + strconv.Itoa(amount) + `,'GBP','` + typ + `','` + kind + `',` + c + `,'user','h` + id + `','t','t')`
	}
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at) VALUES
			('cur','Current','debit','#000','GBP','t','t'), ('isa','ISA','savings','#000','GBP','t','t')`,
		`INSERT INTO categories (id, name, color, type, created_at, updated_at) VALUES ('c-food','Food','#000','spend','t','t')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, category_id, category_source, dedupe_hash, created_at, updated_at) VALUES ` +
			tx("out", "cur", -500, "transfer", "", "c-system-internal") + `,` +
			tx("in", "isa", 500, "transfer", "", "c-system-internal") + `,` +
			tx("div", "isa", 120, "income", "dividend", "c-system-income") + `,` +
			tx("int", "isa", 5, "income", "interest", "") + `,` +
			tx("fee", "isa", -25, "expense", "fee", "c-food") + `,` +
			tx("shop", "cur", -999, "expense", "", "c-food"),
		`UPDATE transactions SET transfer_id = 'tr1' WHERE id IN ('out','in')`,
		`INSERT INTO transfers (id, source_transaction_id, destination_transaction_id, detected, created_at) VALUES ('tr1','out','in','manual','t')`,
		`INSERT INTO import_batches (id, filename, size_bytes, sha256, mime, status, created_at) VALUES ('b1','f.csv',1,'x','csv','awaiting_review','t')`,
		`INSERT INTO import_staging (id, batch_id, line_no, date, description, amount_minor, currency, duplicate_of, created_at)
			VALUES ('s1','b1',2,'2026-06-01','shop',-999,'GBP','shop','t')`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("%.60s: %v", q, err)
		}
	}
	_ = raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	got := map[string]string{}
	rows, err := db.Query(`SELECT id, type, COALESCE(category_id, ''), category_source, COALESCE(transfer_id, '') FROM transactions`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, typ, cat, src, tr string
		if err := rows.Scan(&id, &typ, &cat, &src, &tr); err != nil {
			t.Fatal(err)
		}
		got[id] = typ + " " + cat + " " + src + " " + tr
	}
	rows.Close()
	want := map[string]string{
		"out":  "transfer c-system-internal user tr1",
		"in":   "transfer c-system-internal user tr1",
		"div":  "return  none ",
		"int":  "return  none ",
		"fee":  "return  none ",
		"shop": "expense c-food user ",
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s = %q, want %q", id, got[id], w)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM transfers WHERE id = 'tr1' AND source_transaction_id = 'out'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("transfer link lost: %d %v", n, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM import_staging WHERE duplicate_of = 'shop'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("staged duplicate lost its transaction: %d %v", n, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE tbl_name = 'transactions' AND type IN ('index','trigger') AND sql IS NOT NULL`).Scan(&n); err != nil || n != 9 {
		t.Errorf("%d indexes and triggers on transactions, want 9 (%v)", n, err)
	}
	var before, after int
	_ = db.QueryRow(`SELECT n FROM ledger_version`).Scan(&before)
	if _, err := db.Exec(`UPDATE transactions SET description = 'x' WHERE id = 'shop'`); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow(`SELECT n FROM ledger_version`).Scan(&after)
	if after != before+1 {
		t.Error("the ledger trigger didn't fire after the rebuild")
	}
	// Foreign keys are back on and enforced.
	if _, err := db.Exec(`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, dedupe_hash, created_at, updated_at)
		VALUES ('bad','nope','2026-06-01','x',1,'GBP','return','h','t','t')`); err == nil {
		t.Error("a transaction for a missing account was accepted")
	}
	if _, err := db.Exec(`DELETE FROM transactions WHERE id = 'out'`); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM transfers`).Scan(&n); err != nil || n != 0 {
		t.Errorf("deleting a leg no longer cascades to its transfer: %d", n)
	}
}

// A v2.0.1 database (schema 1) upgrades to the latest even when it already
// holds a row whose foreign key points at nothing: the rebuild in 0004
// only refuses breakage of its own making.
func TestUpgradeFromFirstReleaseWithOldOrphan(t *testing.T) {
	path := t.TempDir() + "/old.db"
	openAt(t, path, 1)
	raw, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	raw.SetMaxOpenConns(1)
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at) VALUES ('cur','Current','debit','#000','GBP','t','t')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, category_source, dedupe_hash, created_at, updated_at)
			VALUES ('t1','cur','2026-06-01','Shop',-999,'GBP','expense','none','h1','t','t')`,
		`PRAGMA foreign_keys = OFF`,
		`INSERT INTO import_batches (id, filename, size_bytes, sha256, mime, status, created_at) VALUES ('b1','f.csv',1,'x','csv','awaiting_review','t')`,
		`INSERT INTO import_staging (id, batch_id, line_no, date, description, amount_minor, currency, duplicate_of, created_at)
			VALUES ('s1','b1',2,'2026-06-01','Shop',-999,'GBP','gone','t')`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("%.60s: %v", q, err)
		}
	}
	_ = raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatalf("upgrade refused: %v", err)
	}
	defer func() { _ = db.Close() }()
	var v int
	_ = db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v)
	var typ, kind string
	if err := db.QueryRow(`SELECT type, kind FROM transactions WHERE id = 't1'`).Scan(&typ, &kind); err != nil || typ != "expense" || kind != "" {
		t.Errorf("t1 = %s/%s, %v", typ, kind, err)
	}
	all, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if v != all[len(all)-1].version {
		t.Errorf("at version %d, latest is %d", v, all[len(all)-1].version)
	}
}

// Accounts from before 0005 gain no wrapper and aren't flexible, keeping
// everything else; the new columns take only the values they allow.
func TestMigration5WrapperKeepsAccounts(t *testing.T) {
	path := t.TempDir() + "/old.db"
	openAt(t, path, 4)
	raw, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO accounts (id, name, type, color, currency, opening_balance_minor, opening_balance_date,
		notes, created_at, updated_at) VALUES ('a1','Stocks and shares ISA','savings','#000','GBP',12345,'2026-04-06','n','t','t'),
		('a2','Current','debit','#111','GBP',0,NULL,'','t','t')`); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var name, wrapper, notes, date string
	var flexible, opening int64
	if err := db.QueryRow(`SELECT name, wrapper, flexible, notes, opening_balance_minor, opening_balance_date FROM accounts WHERE id = 'a1'`).
		Scan(&name, &wrapper, &flexible, &notes, &opening, &date); err != nil {
		t.Fatal(err)
	}
	if name != "Stocks and shares ISA" || wrapper != "" || flexible != 0 || notes != "n" || opening != 12345 || date != "2026-04-06" {
		t.Errorf("after 0005: %q %q %d %q %d %q", name, wrapper, flexible, notes, opening, date)
	}
	if _, err := db.Exec(`UPDATE accounts SET wrapper = 'isa', flexible = 1 WHERE id = 'a1'`); err != nil {
		t.Errorf("marking an ISA flexible: %v", err)
	}
	if _, err := db.Exec(`UPDATE accounts SET wrapper = 'bogus' WHERE id = 'a2'`); err == nil {
		t.Error("an unknown wrapper was stored")
	}
}
