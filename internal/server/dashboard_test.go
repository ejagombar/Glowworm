package server

import (
	"encoding/json"
	"html"
	"regexp"
	"testing"
	"time"
)

// The dashboard's balance chart covers the selected date range: it starts
// on the range's first day at the balance carried in, and ends on its last.
func TestDashboardBalanceChartFollowsPeriod(t *testing.T) {
	a, c := newLockTestApp(t)
	day := func(ago int) string { return time.Now().UTC().AddDate(0, 0, -ago).Format("2006-01-02") }
	insertAccount(t, a.DB, "main", 1000, day(400))
	insertTx(t, a.DB, "t1", "main", day(200), -100)
	insertTx(t, a.DB, "t2", "main", day(10), -50)

	chart := func(path string) (labels []string, values []int64) {
		t.Helper()
		rec := c.do("GET", path, "", "")
		m := regexp.MustCompile(`data-series-available="([^"]*)"`).FindStringSubmatch(rec.Body.String())
		if m == nil {
			t.Fatalf("%s: no balance chart (status %d)", path, rec.Code)
		}
		var d struct {
			Labels []string
			Series []struct{ Values []int64 }
		}
		if err := json.Unmarshal([]byte(html.UnescapeString(m[1])), &d); err != nil {
			t.Fatal(err)
		}
		return d.Labels, d.Series[0].Values
	}
	eq := func(path string, wantLabels []string, wantValues []int64) {
		t.Helper()
		labels, values := chart(path)
		if len(labels) != len(wantLabels) || len(values) != len(wantValues) {
			t.Fatalf("%s: labels %v values %v, want %v %v", path, labels, values, wantLabels, wantValues)
		}
		for i := range labels {
			if labels[i] != wantLabels[i] || values[i] != wantValues[i] {
				t.Fatalf("%s: labels %v values %v, want %v %v", path, labels, values, wantLabels, wantValues)
			}
		}
	}
	eq("/?period=custom&from="+day(300)+"&to="+day(100),
		[]string{day(300), day(200), day(100)}, []int64{1000, 900, 900})
	eq("/?period=all",
		[]string{day(400), day(200), day(10), day(0)}, []int64{1000, 900, 850, 850})
	// A range reaching back before the first record starts at the first record.
	eq("/?period=custom&from="+day(900)+"&to="+day(300),
		[]string{day(400), day(300)}, []int64{1000, 1000})
	// A range with no history at all draws nothing.
	eq("/?period=custom&from="+day(900)+"&to="+day(800), nil, nil)
}
