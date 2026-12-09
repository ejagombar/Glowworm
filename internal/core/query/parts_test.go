package query

import (
	"encoding/json"
	"strings"
	"testing"
)

// A percentage bar's query switched to a number shows the share used, and
// to a table each part with its share, then what's left and the total. A
// progress widget's does the same with its first row and its targets.
func TestNumberAndTableFromParts(t *testing.T) {
	svc := seedPeriodsData(t)
	shape := func(sp *Spec, typ string) string {
		t.Helper()
		w, err := svc.RunSpec(sp, typ, nil)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(w.Data)
		return string(b)
	}
	bar := func(of string, hide bool) *Spec {
		return &Spec{V: 1, SQL: `SELECT 'ISA' AS account, 1500000 AS paid_in_minor, 2000000 AS allowance
			UNION ALL SELECT 'Lifetime ISA', 300000, 2000000`,
			Columns: map[string]SpecColumn{"paid_in_minor": {Format: "money"}}, Of: of, HideKey: hide}
	}
	for _, c := range []struct {
		sp        *Spec
		typ, want string
	}{
		{bar("percent_bar", false), "number", `{"caption":"£18,000.00 of £20,000.00","value":"90%"}`},
		{bar("percent_bar", false), "table", `{"columns":["Account","Paid in","Share"],"rows":[["ISA","£15,000.00","75%"],` +
			`["Lifetime ISA","£3,000.00","15%"],["Left","£2,000.00","10%"],["Total","£20,000.00",""]]}`},
		// Without "of", a table is the query's own columns, named in words.
		{bar("", false), "table", `{"columns":["Account","Paid in","Allowance"],"rows":[["ISA","£15,000.00","2000000"],` +
			`["Lifetime ISA","£3,000.00","2000000"]]}`},
		{&Spec{V: 1, SQL: `SELECT 'House' AS goal, 500000 AS saved, 2000000 AS target`,
			Columns: map[string]SpecColumn{"saved": {Format: "money"}}, Of: "progress"}, "number",
			`{"caption":"£5,000.00 of £20,000.00","value":"25%"}`},
		{&Spec{V: 1, SQL: `SELECT 'House' AS goal, 500000 AS saved, 2000000 AS target`,
			Columns: map[string]SpecColumn{"saved": {Format: "money"}}, Of: "progress"}, "table",
			`{"columns":["Goal","Saved","Target","Progress"],"rows":[["House","£5,000.00","£20,000.00","25%"]]}`},
	} {
		if got := shape(c.sp, c.typ); got != c.want {
			t.Errorf("%s of %q:\n got %s\nwant %s", c.typ, c.sp.Of, got, c.want)
		}
	}
	if got := shape(bar("", true), "percent_bar"); !strings.Contains(got, `"hide_key":true`) {
		t.Errorf("bar only: %s", got)
	}
}

