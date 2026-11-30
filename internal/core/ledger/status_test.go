package ledger

import (
	"context"
	"testing"

	"github.com/ejagombar/Glowworm/internal/store"
)

// A savings account's opening balance counts as a recorded balance on its
// date: a new account isn't due until the reminder interval has passed
// since it opened, and a balance recorded on the opening day takes over.
func TestStatusCountsOpeningBalance(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, opening_balance_minor, opening_balance_date, created_at, updated_at) VALUES
			('new','New ISA','savings','#000','GBP',100000,'2026-11-27','` + ts + `','` + ts + `'),
			('old','Old ISA','savings','#000','GBP',100000,'2026-09-01','` + ts + `','` + ts + `'),
			('nodate','Undated','savings','#000','GBP',100000,NULL,'` + ts + `','` + ts + `'),
			('future','Future','savings','#000','GBP',100000,'2026-12-25','` + ts + `','` + ts + `'),
			('same','Same day','savings','#000','GBP',100000,'2026-09-01','` + ts + `','` + ts + `')`,
		`INSERT INTO valuations (id, account_id, value_minor, date, source, created_at, updated_at) VALUES
			('v1','same',100500,'2026-09-01','manual','` + ts + `','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	b, err := Load(context.Background(), tx, "2026-11-30")
	if err != nil {
		t.Fatal(err)
	}
	b.ReminderDays = 30
	want := map[string]struct {
		due    bool
		days   int
		opened bool
	}{
		"new":    {false, 3, true},
		"old":    {true, 90, true},
		"nodate": {true, -1, false},
		"future": {true, -1, false},
		"same":   {true, 90, false},
	}
	for id, w := range want {
		st := b.Status(b.Account(id))
		if st.Due != w.due || st.DaysSince != w.days || st.Opened != w.opened {
			t.Errorf("%s: due %v days %d opened %v, want %+v", id, st.Due, st.DaysSince, st.Opened, w)
		}
	}
}
