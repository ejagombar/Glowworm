package query

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ejagombar/Glowworm/internal/core/balances"
)

func seedPeriodsData(t *testing.T) *Service {
	t.Helper()
	db := newAgentTestDB(t)
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	ts := "2024-01-01T00:00:00Z"
	must(`INSERT INTO accounts (id, name, type, color, currency, opening_balance_minor, opening_balance_date, created_at, updated_at) VALUES
		('cur','Current','debit','#000','GBP',50000,'2024-01-01',?,?),
		('sav','ISA','savings','#000','GBP',0,NULL,?,?)`, ts, ts, ts, ts)
	tx := func(id, acct, date, typ string, amount int64) {
		must(`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, dedupe_hash, created_at, updated_at)
			VALUES (?,?,?,?,?,'GBP',?,?,?,?)`, id, acct, date, id, amount, typ, id, ts, ts)
	}
	val := func(id, acct, date string, v int64, created string) {
		must(`INSERT INTO valuations (id, account_id, value_minor, date, source, created_at, updated_at)
			VALUES (?,?,?,?,'manual',?,?)`, id, acct, v, date, created, created)
	}
	// Before the opening balance date: not counted.
	tx("old", "cur", "2023-12-20", "expense", -999)
	tx("pay", "cur", "2024-01-25", "income", 200000)
	tx("shop", "cur", "2024-02-02", "expense", -3000)
	tx("out", "cur", "2024-02-05", "transfer", -20000)
	tx("in", "sav", "2024-02-05", "transfer", 20000)
	// The first value is where the ISA started; a later one shows interest.
	val("v1", "sav", "2024-01-10", 100000, ts)
	val("v2", "sav", "2024-03-01", 120500, ts)
	val("v3", "sav", "2024-03-01", 121000, "2024-03-02T00:00:00Z") // same day, later: wins
	return &Service{DB: db, Clock: periodsClock{}}
}

type periodsClock struct{}

func (periodsClock) Today() string { return "2024-03-15" }

func TestAccountPeriodsMonthly(t *testing.T) {
	svc := seedPeriodsData(t)
	res, err := svc.runQuery(`SELECT account, period, opening_minor, closing_minor, deposits_minor,
		withdrawals_minor, income_minor, spend_minor, growth_minor
		FROM account_periods WHERE grain = 'month' ORDER BY account, period`)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, r := range res.Rows {
		got = append(got, strings.Join(cellsText(r), " "))
	}
	want := []string{
		"Current 2024-01 50000 250000 0 0 200000 0 0",
		"Current 2024-02 250000 227000 0 20000 0 3000 0",
		"Current 2024-03 227000 227000 0 0 0 0 0",
		// The 1000 growth v3 shows is spread over the 51 days since v1.
		"ISA 2024-01 100000 100412 0 0 0 0 412",
		"ISA 2024-02 100412 120980 20000 0 0 0 568",
		"ISA 2024-03 120980 121000 0 0 0 0 20",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Every day's closing balance is what balances.Account says, and the rows
// add up; between a savings account's recorded balances, its growth is
// spread over the days, so it's ahead of the transactions alone.
func TestAccountPeriodsMatchBalances(t *testing.T) {
	svc := seedPeriodsData(t)
	res, err := svc.runQuery(`SELECT account_id, period, closing_minor,
		opening_minor + deposits_minor - withdrawals_minor + income_minor - spend_minor + growth_minor
		FROM account_periods WHERE grain = 'day' AND period >= '2024-01-10'`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) == 0 {
		t.Fatal("no rows")
	}
	for _, r := range res.Rows {
		id, day := cellText(r[0]), cellText(r[1])
		closing, _ := cellNumber(r[2])
		sum, _ := cellNumber(r[3])
		if closing != sum {
			t.Errorf("%s %s: closing %v but parts add to %v", id, day, closing, sum)
		}
		want, err := balances.Account(svc.DB.DB, id, day)
		if err != nil {
			t.Fatal(err)
		}
		if spreading := id == "sav" && day > "2024-01-10" && day < "2024-03-01"; spreading {
			if int64(closing) <= want {
				t.Errorf("%s %s: closing %v, no growth over %d", id, day, closing, want)
			}
		} else if int64(closing) != want {
			t.Errorf("%s %s: closing %v, balances says %d", id, day, closing, want)
		}
	}
}

func TestAccountPeriodsGrains(t *testing.T) {
	svc := seedPeriodsData(t)
	res, err := svc.runQuery(`SELECT grain, MIN(period), MAX(period), COUNT(*) FROM account_periods
		WHERE account_id = 'sav' GROUP BY grain ORDER BY grain`)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, r := range res.Rows {
		got = append(got, strings.Join(cellsText(r), " "))
	}
	want := "day 2024-01-10 2024-03-15 66\nmonth 2024-01 2024-03 3\nweek 2024-01-08 2024-03-11 10\nyear 2024 2024 1"
	if strings.Join(got, "\n") != want {
		t.Fatalf("got\n%s", strings.Join(got, "\n"))
	}
}

// The derived table lives only for its query: the pooled connection is
// left without it, and the query itself still can't write.
func TestAccountPeriodsIsTemporary(t *testing.T) {
	svc := seedPeriodsData(t)
	svc.DB.SetMaxOpenConns(1)
	if _, err := svc.runQuery(`SELECT COUNT(*) FROM account_periods`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := svc.DB.QueryRow(`SELECT COUNT(*) FROM temp.sqlite_master WHERE name = 'account_periods'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("account_periods outlived its query")
	}
	if _, err := svc.DB.Exec(`CREATE TABLE scratch (x)`); err != nil {
		t.Fatalf("connection left read-only: %v", err)
	}
}

func cellsText(r []any) []string {
	out := make([]string, len(r))
	for i, c := range r {
		out[i] = cellText(c)
	}
	return out
}

func (s *Service) runQuery(sql string) (*QueryResult, error) {
	return runReadonlyQuery(s.DB, s.today(), sql)
}

// Filters SQLite pushes into account_periods narrow what it computes, never
// what the query gets: a filtered query matches the same rows picked out of
// the whole table.
func TestAccountPeriodsPushdownMatches(t *testing.T) {
	svc := seedPeriodsData(t)
	where := []string{
		"grain = 'month'",
		"grain = 'week' AND account_id = 'sav'",
		"grain = 'day' AND end_date >= '2024-02-01' AND start_date <= '2024-02-10'",
		"grain = 'month' AND start_date > '2024-01-15' AND end_date < '2024-03-31'",
		"account_type = 'savings' AND grain = 'year'",
		"account = 'Current' AND grain = 'day' AND start_date BETWEEN '2024-01-20' AND '2024-01-30'",
	}
	for _, w := range where {
		direct, err := svc.runQuery(`SELECT * FROM account_periods WHERE ` + w + ` ORDER BY 1,2,5`)
		if err != nil {
			t.Fatal(err)
		}
		// Wrapping in a subquery with OFFSET 0 stops SQLite pushing the
		// filter down.
		whole, err := svc.runQuery(`SELECT * FROM (SELECT * FROM account_periods LIMIT -1 OFFSET 0) WHERE ` + w + ` ORDER BY 1,2,5`)
		if err != nil {
			t.Fatal(err)
		}
		if len(direct.Rows) == 0 || !reflect.DeepEqual(direct.Rows, whole.Rows) {
			t.Errorf("%s: %d rows filtered, %d picked from the whole table", w, len(direct.Rows), len(whole.Rows))
		}
	}
}

func TestAccountStatus(t *testing.T) {
	svc := seedPeriodsData(t)
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := svc.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	ts := "2024-01-01T00:00:00Z"

	res, err := svc.runQuery(`SELECT account, balance_minor, last_valued, days_since, reminder_days, due
		FROM account_status ORDER BY account`)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, r := range res.Rows {
		got = append(got, strings.Join(cellsText(r), " "))
	}
	// Today is 2024-03-15: the ISA was valued 14 days ago, under the
	// 30-day default; the current account has no reminder by default.
	want := "Current 227000   0 0\nISA 121000 2024-03-01 14 30 0"
	if strings.Join(got, "\n") != want {
		t.Fatalf("status got\n%s\nwant\n%s", strings.Join(got, "\n"), want)
	}
	must(`INSERT INTO settings (key, value, updated_at) VALUES ('reminder_default_days', '7', ?)`, ts)
	res, _ = svc.runQuery(`SELECT due FROM account_status WHERE account = 'ISA'`)
	if cellText(res.Rows[0][0]) != "1" {
		t.Error("a 7-day default doesn't make a 14-day-old balance due")
	}
}

// The book behind the derived tables is kept between queries, and any
// change to what it's worked out from shows in the next one.
func TestDerivedTablesSeeChanges(t *testing.T) {
	svc := seedPeriodsData(t)
	balance := func() string {
		t.Helper()
		res, err := svc.runQuery(`SELECT balance_minor FROM account_status WHERE account_id = 'sav'`)
		if err != nil {
			t.Fatal(err)
		}
		return cellText(res.Rows[0][0])
	}
	if got := balance(); got != "121000" {
		t.Fatalf("got %s", got)
	}
	steps := []struct{ sql, want string }{
		{`INSERT INTO valuations (id, account_id, value_minor, date, source, created_at, updated_at)
			VALUES ('v9', 'sav', 130000, '2024-03-10', 'manual', '2024-03-10T00:00:00Z', '2024-03-10T00:00:00Z')`, "130000"},
		{`UPDATE valuations SET deleted_at = '2024-03-11' WHERE id = 'v9'`, "121000"},
		{`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, dedupe_hash, created_at, updated_at)
			VALUES ('in2', 'sav', '2024-03-12', 'in2', 500, 'GBP', 'transfer', 'in2', 'x', 'x')`, "121500"},
		{`DELETE FROM transactions WHERE id = 'in2'`, "121000"},
		{`UPDATE accounts SET opening_balance_minor = 7 WHERE id = 'sav'`, "121000"},
	}
	for _, s := range steps {
		if _, err := svc.DB.Exec(s.sql); err != nil {
			t.Fatal(err)
		}
		if got := balance(); got != s.want {
			t.Errorf("after %.40s…: %s, want %s", s.sql, got, s.want)
		}
	}
}

func TestHoldingsTable(t *testing.T) {
	svc := seedPeriodsData(t)
	ts := "2024-01-01T00:00:00Z"
	for _, q := range []string{
		`INSERT INTO instruments (id, name, isin, ticker, created_at, updated_at) VALUES ('i1','Fund','GB0000000001','FND','` + ts + `','` + ts + `')`,
		`INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity, amount_minor, price, source, created_at, updated_at)
			VALUES ('h1','sav','i1','2024-02-06','buy',250000000,-10000,'40','import','` + ts + `','` + ts + `')`,
		`INSERT INTO instrument_prices (id, instrument_id, date, price, currency, source, created_at)
			VALUES ('p1','i1','2024-03-01','44.5','GBP','manual','` + ts + `')`,
		// One dividend a year and a day before today (2024-03-15), one inside the year.
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, instrument_id, dedupe_hash, created_at, updated_at) VALUES
			('d1','sav','2023-03-15','Fund',111,'GBP','return','dividend','i1','hd1','` + ts + `','` + ts + `'),
			('d2','sav','2024-03-10','Fund',250,'GBP','return','dividend','i1','hd2','` + ts + `','` + ts + `')`,
	} {
		if _, err := svc.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	res, err := svc.runQuery(`SELECT account, instrument, ticker, quantity, cost_minor, value_minor, price, price_date, gain_minor
		FROM holdings WHERE account_id = 'sav'`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("rows = %v", res.Rows)
	}
	if got, want := strings.Join(cellsText(res.Rows[0]), " "), "ISA Fund FND 2.5 10000 11125 44.5 2024-03-01 1125"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	res, err = svc.runQuery(`SELECT dividends_minor, dividends_12m_minor FROM holdings`)
	if err != nil || len(res.Rows) != 1 || strings.Join(cellsText(res.Rows[0]), " ") != "361 250" {
		t.Errorf("dividends: %v %v", res.Rows, err)
	}
	// Bought for 100.00, a 2.50 dividend back before the end, worth 111.25:
	// a little over the simple 13.75%.
	perf := `SELECT instrument, start_date, opening_minor, paid_in_minor, dividends_minor, closing_minor, returns_minor,
		round(rate, 4) FROM holding_performance WHERE start_date >= :from AND end_date <= :to`
	res, err = runReadonlyQuery(svc.DB, svc.today(), perf, svc.queryArgs(perf, nil)...)
	if err != nil || len(res.Rows) != 1 || strings.Join(cellsText(res.Rows[0]), " ") != "Fund 2024-02-06 0 10000 250 11125 1375 0.1399" {
		t.Errorf("holding performance: %v %v", res.Rows, err)
	}
}
