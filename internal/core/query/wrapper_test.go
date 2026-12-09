package query

import (
	"regexp"
	"strings"
	"testing"
)

// The prompt's ISA allowance example picks accounts by their tax wrapper:
// a flexible ISA's withdrawals in the tax year give allowance back (never
// below nothing), an ordinary ISA's don't, and an account without a wrapper
// isn't counted.
func TestISAAllowanceExampleUsesWrapper(t *testing.T) {
	svc := seedPeriodsData(t)
	ts := "2024-01-01T00:00:00Z"
	for _, q := range []string{
		`UPDATE accounts SET wrapper = 'isa' WHERE id = 'sav'`,
		`INSERT INTO accounts (id, name, type, wrapper, flexible, color, currency, opening_balance_minor, opening_balance_date, created_at, updated_at) VALUES
			('flex','Flexible ISA','savings','isa',1,'#000','GBP',0,'2024-01-01','` + ts + `','` + ts + `'),
			('drain','Drained ISA','savings','isa',1,'#000','GBP',100000,'2024-01-01','` + ts + `','` + ts + `'),
			('gia','GIA','savings','',0,'#000','GBP',0,'2024-01-01','` + ts + `','` + ts + `')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, dedupe_hash, created_at, updated_at) VALUES
			('f1','flex','2024-02-01','in',50000,'GBP','transfer','f1','` + ts + `','` + ts + `'),
			('f2','flex','2024-02-10','out',-20000,'GBP','transfer','f2','` + ts + `','` + ts + `'),
			('d1','drain','2024-02-01','out',-60000,'GBP','transfer','d1','` + ts + `','` + ts + `'),
			('d2','drain','2024-02-10','in',10000,'GBP','transfer','d2','` + ts + `','` + ts + `'),
			('g1','gia','2024-02-01','in',70000,'GBP','transfer','g1','` + ts + `','` + ts + `')`,
	} {
		if _, err := svc.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	m := regexp.MustCompile(`"sql":"(SELECT p\.account, CASE WHEN MAX\(a\.flexible\)[^"]*)"`).FindStringSubmatch(svc.agentSystemPrompt(nil))
	if m == nil {
		t.Fatal("no ISA allowance example in the prompt")
	}
	// The data is in tax year 2023/24.
	res, err := svc.runQuery(strings.ReplaceAll(m[1], "date('now')", "'2024-03-15'") + " ORDER BY p.account")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range res.Rows {
		got = append(got, strings.Join(cellsText(r), " "))
	}
	want := "Drained ISA 0 2000000|Flexible ISA 30000 2000000|ISA 20000 2000000"
	if strings.Join(got, "|") != want {
		t.Errorf("got  %q\nwant %q", strings.Join(got, "|"), want)
	}
}

// A label may name a year only if the SQL fixes it.
func TestLabelsFollowSQL(t *testing.T) {
	now := "SELECT 1 FROM uk_rules WHERE date('now') BETWEEN start_date AND end_date"
	for _, c := range []struct {
		title, caption, sql string
		ok                  bool
	}{
		{"ISA allowance used this tax year", "Paid in against the allowance", now, true},
		{"ISA allowance used 2026/27", "", now, false},
		{"Allowance", "Paid in during 2026", now, false},
		{"Spending in 2025", "", "SELECT 1 WHERE date BETWEEN '2025-01-01' AND '2025-12-31'", true},
		{"Top 10 shops", "", now, true},
	} {
		if err := labelsFollowSQL(c.title, c.caption, c.sql); (err == nil) != c.ok {
			t.Errorf("%q / %q: %v", c.title, c.caption, err)
		}
	}
}
