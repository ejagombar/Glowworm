package query

import (
	"encoding/json"
	"strings"
	"testing"
)

// A performance table's span is whatever its start_date and end_date are
// compared with (=, >= and <=, or BETWEEN), clamped to the account's life;
// with none, its whole life. The rows show the span they cover.
func TestAccountPerformanceSpan(t *testing.T) {
	svc := seedPeriodsData(t)
	row := func(where string) string {
		t.Helper()
		res, err := svc.runQuery(`SELECT account, start_date, end_date, opening_minor, closing_minor, paid_in_minor,
			returns_minor, rate IS NOT NULL FROM account_performance ` + where)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range res.Rows {
			got = append(got, strings.Join(cellsText(r), " "))
		}
		return strings.Join(got, "|")
	}
	// Only the ISA is a savings account. It starts with its first balance
	// (1000.00 on 10 Jan), gets 200.00 in, and is worth 1210.00 by 1 Mar.
	for _, c := range []struct{ where, want string }{
		{"", "ISA 2024-01-10 2024-03-15 100000 121000 20000 1000 1"},
		{"WHERE start_date = '2024-02-01' AND end_date = '2024-02-29'", "ISA 2024-02-01 2024-02-29 100412 120980 20000 568 1"},
		{"WHERE start_date >= '2024-02-01' AND end_date <= '2024-02-29'", "ISA 2024-02-01 2024-02-29 100412 120980 20000 568 1"},
		{"WHERE start_date BETWEEN '2024-02-01' AND '2024-02-29'", "ISA 2024-02-01 2024-02-29 100412 120980 20000 568 1"},
		{"WHERE start_date >= '0000-01-01' AND end_date <= '9999-12-31'", "ISA 2024-01-10 2024-03-15 100000 121000 20000 1000 1"},
		{"WHERE start_date >= '2025-01-01'", ""},
		{"WHERE account = 'Current'", ""},
	} {
		if got := row(c.where); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.where, got, c.want)
		}
	}
}

// The UK rules are there for every tax year they cover, once each, and a
// query finds the current one by date.
func TestUKRules(t *testing.T) {
	svc := seedPeriodsData(t)
	res, err := svc.runQuery(`SELECT tax_year, start_date, end_date, amount_minor FROM uk_rules
		WHERE rule = 'isa_allowance' AND '2026-12-09' BETWEEN start_date AND end_date`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 1 || strings.Join(cellsText(res.Rows[0]), " ") != "2026/27 2026-04-06 2027-04-05 2000000" {
		t.Errorf("ISA allowance now = %v", res.Rows)
	}
	res, err = svc.runQuery(`SELECT rule, tax_year, COUNT(*) FROM uk_rules GROUP BY rule, tax_year HAVING COUNT(*) > 1`)
	if err != nil || len(res.Rows) != 0 {
		t.Errorf("a rule given twice for a year: %v %v", res.Rows, err)
	}
	res, err = svc.runQuery(`SELECT rule FROM uk_rules GROUP BY rule
		HAVING MAX(CAST(substr(tax_year, 1, 4) AS INTEGER)) - MIN(CAST(substr(tax_year, 1, 4) AS INTEGER)) + 1 <> COUNT(*)
		OR MIN(tax_year) <> '2017/18' OR MAX(tax_year) < '2027/28'`)
	if err != nil || len(res.Rows) != 0 {
		t.Errorf("a rule with a gap, or not from 2017/18 to at least 2027/28: %v %v", res.Rows, err)
	}
	if text, err := readReference("uk-savings"); err != nil || !strings.Contains(text, "isa_allowance") {
		t.Errorf("uk-savings notes: %v", err)
	}
	if _, err := readReference("nope"); err == nil {
		t.Error("read a reference that isn't there")
	}
}

// A percentage bar splits one bar between its rows: with a total, out of
// it, the rest left; without, out of their sum.
func TestPercentBar(t *testing.T) {
	svc := seedPeriodsData(t)
	w, err := svc.RunSpec(&Spec{V: 1, SQL: `SELECT 'ISA' AS account, 1500000 AS paid_in, 2000000 AS allowance
		UNION ALL SELECT 'Lifetime ISA', 300000, 2000000`,
		Columns: map[string]SpecColumn{"paid_in": {Format: "money"}}}, "percent_bar", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(w.Data)
	for _, want := range []string{`"used_text":"£18,000.00"`, `"total_text":"£20,000.00"`, `"left_text":"£2,000.00"`,
		`"label":"ISA"`, `"share":0.75`, `"value_text":"£3,000.00"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("with a total: no %s in %s", want, b)
		}
	}
	w, err = svc.RunSpec(&Spec{V: 1, SQL: `SELECT 'A', 300, '#123456' UNION ALL SELECT 'B', 100, NULL`,
		Columns: map[string]SpecColumn{"300": {Format: "number"}}}, "percent_bar", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(w.Data)
	if !strings.Contains(string(b), `"share":0.75`) || !strings.Contains(string(b), `"color":"#123456"`) ||
		strings.Contains(string(b), "left_text") || strings.Contains(string(b), "total_text") {
		t.Errorf("without a total: %s", b)
	}
	// Over the total.
	w, _ = svc.RunSpec(&Spec{V: 1, SQL: `SELECT 'A', 25, 20`, Columns: map[string]SpecColumn{"25": {Format: "number"}}}, "percent_bar", nil)
	if b, _ = json.Marshal(w.Data); !strings.Contains(string(b), `"over_text":"5"`) {
		t.Errorf("over: %s", b)
	}
}
