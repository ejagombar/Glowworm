package store

import (
	"database/sql"
	"testing"
)

// openAtVersion creates a database migrated only up to version, as an
// earlier release would have left it.
func openAtVersion(t *testing.T, path string, version int) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(createMigrationsTable); err != nil {
		t.Fatal(err)
	}
	all, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range all {
		if m.version > version {
			break
		}
		tx, err := db.Begin()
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
	return db
}

// The plan v2.0 seeded for both spending widgets, byte for byte as stored.
const v20SpendPlan = `{"v":1,"sql":"SELECT COALESCE(c.name, 'Uncategorised') AS category, SUM(-t.amount_minor) AS spend\nFROM transactions t LEFT JOIN categories c ON c.id = t.category_id\nWHERE t.deleted_at IS NULL AND t.type = 'expense'\n  AND t.date BETWEEN date('now', 'start of month') AND date('now')\nGROUP BY t.category_id ORDER BY spend DESC LIMIT 8","columns":{"spend":{"label":"Spend","format":"money"}}}`

const v21SpendPlan = `{"v":1,"sql":"SELECT COALESCE(c.name, 'Uncategorised') AS category, SUM(-t.amount_minor) AS spend\nFROM transactions t LEFT JOIN categories c ON c.id = t.category_id\nWHERE t.deleted_at IS NULL AND t.type = 'expense'\n  AND t.date BETWEEN :from AND :to\nGROUP BY t.category_id ORDER BY spend DESC LIMIT 8","columns":{"spend":{"label":"Spend","format":"money"}}}`

func TestMigration0002SpendWidgetsFollowPeriod(t *testing.T) {
	path := t.TempDir() + "/t.db"
	old := openAtVersion(t, path, 1)
	edited := `{"v":1,"sql":"SELECT 1 AS n WHERE date('now', 'start of month') <> ''"}`
	rows := []struct{ id, title, plan string }{
		{"bar", "Spending by category — this month", v20SpendPlan},
		{"pie", "Spending mix — this month", v20SpendPlan},
		{"renamed", "My month", v20SpendPlan},
		{"edited", "Spending by category — this month", edited},
		{"other", "Top merchants", `{"v":1,"sql":"SELECT 1"}`},
	}
	for i, r := range rows {
		if _, err := old.Exec(`INSERT INTO pinned_widgets (id, position, title, type, data, plan, created_at, updated_at)
			VALUES (?,?,?,'bar','{}',?,'2026-11-24T00:45:10Z','2026-11-24T00:45:10Z')`, r.id, i, r.title, r.plan); err != nil {
			t.Fatal(err)
		}
	}
	// A widget with no plan, which the schema allows.
	if _, err := old.Exec(`INSERT INTO pinned_widgets (id, title, type, data, created_at, updated_at)
		VALUES ('noplan','Old','bar','{}','t','t')`); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	want := map[string][2]string{
		"bar":     {"Spending by category", v21SpendPlan},
		"pie":     {"Spending mix", v21SpendPlan},
		"renamed": {"My month", v21SpendPlan},
		"edited":  {"Spending by category — this month", edited},
		"other":   {"Top merchants", `{"v":1,"sql":"SELECT 1"}`},
	}
	for id, w := range want {
		var title, plan string
		if err := db.QueryRow(`SELECT title, plan FROM pinned_widgets WHERE id = ?`, id).Scan(&title, &plan); err != nil {
			t.Fatal(err)
		}
		if title != w[0] || plan != w[1] {
			t.Errorf("%s: title %q plan %s, want %q %s", id, title, plan, w[0], w[1])
		}
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM pinned_widgets WHERE id = 'noplan' AND plan IS NULL`).Scan(&n)
	if n != 1 {
		t.Error("widget without a plan was changed")
	}
}
