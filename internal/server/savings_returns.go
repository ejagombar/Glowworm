package server

import (
	"strings"

	"github.com/ejagombar/Glowworm/internal/core"
	"github.com/ejagombar/Glowworm/internal/core/ledger"
	"github.com/ejagombar/Glowworm/internal/money"
)

// Every recorded balance is set against the transactions (ledger.Check).
// A savings account is expected to differ, by its returns, which the
// Savings page shows; any other account should match, and History lists
// those that don't. The balance lists show each balance's check either way.

// valDiff is how a recorded balance's check reads in a list of balances:
// returns for a savings account, a match or a divergence for any other.
type valDiff struct {
	Text  string `json:"text"`
	Class string `json:"class"` // pos, neg, ok or bad
	Title string `json:"title"`
}

// valuationDiffs gives each recorded balance the ledger checks (the latest
// of its day; a first balance with nothing before it isn't checked) how its
// check reads, by valuation id.
func valuationDiffs(acc *ledger.Account, vals []*core.Valuation, typ, currency string) map[string]*valDiff {
	out := map[string]*valDiff{}
	if acc == nil {
		return out
	}
	byDate := map[string]ledger.Check{}
	for _, c := range acc.Checks() {
		if !c.Start {
			byDate[c.Date] = c
		}
	}
	latest := map[string]*core.Valuation{}
	for _, v := range vals {
		if l := latest[v.Date]; l == nil || v.CreatedAt > l.CreatedAt {
			latest[v.Date] = v
		}
	}
	for d, v := range latest {
		c, ok := byDate[d]
		if !ok {
			continue
		}
		since := shortDate(c.Since)
		switch {
		case typ == core.AccountSavings:
			out[v.ID] = &valDiff{Text: money.FormatSigned(c.Returns(), currency), Class: signClass(c.Returns()),
				Title: returnsTitle(c, currency, since)}
		case c.Diff == 0:
			out[v.ID] = &valDiff{Text: "Matches", Class: "ok", Title: "Matches its transactions"}
		default:
			out[v.ID] = &valDiff{Text: money.Format(abs(c.Diff), currency) + " out", Class: "bad",
				Title: "Differs from its transactions by " + money.Format(abs(c.Diff), currency)}
		}
	}
	return out
}

// returnsTitle says what a savings balance's returns are made of.
func returnsTitle(c ledger.Check, currency, since string) string {
	title := "Returns since " + since
	if c.Flows.Dividends == 0 && c.Flows.Interest == 0 && c.Flows.Fees == 0 {
		return title
	}
	parts := []string{}
	add := func(label string, v int64) {
		if v != 0 {
			parts = append(parts, label+" "+money.FormatSigned(v, currency))
		}
	}
	add("dividends", c.Flows.Dividends)
	add("interest", c.Flows.Interest)
	add("fees", -c.Flows.Fees)
	add("growth", c.Diff)
	return title + ": " + strings.Join(parts, ", ")
}

// savingsReturns is what a savings account has made beyond the money
// moved in and out, as the Savings card's table shows it: at its latest
// update and in all (columns), split into dividends, interest, fees and
// growth when its transactions say any of those (rows). Pending is what
// its transactions have earned since the latest update, which counts
// towards the next.
type savingsReturns struct {
	Heads        []returnsHead `json:"heads,omitempty"`
	Rows         []returnsRow  `json:"rows,omitempty"`
	PendingSince string        `json:"pending_since,omitempty"`
	Pending      []returnsCell `json:"pending,omitempty"`
}

type returnsHead struct {
	Label string `json:"label"`
	Since string `json:"since"`
}

type returnsRow struct {
	Label string        `json:"label"`
	Title string        `json:"title,omitempty"`
	Total bool          `json:"total,omitempty"`
	Cells []returnsCell `json:"cells"`
}

type returnsCell struct {
	Label string `json:"label,omitempty"` // in Pending only
	Text  string `json:"text"`
	Class string `json:"class"`
}

// returnsSpan is the checks a column adds up.
type returnsSpan struct {
	flows  ledger.Flows
	growth int64
}

func returnsOf(acc *ledger.Account, currency string) *savingsReturns {
	if acc == nil {
		return nil
	}
	var checks []ledger.Check
	for _, c := range acc.Checks() {
		if !c.Start {
			checks = append(checks, c)
		}
	}
	r := &savingsReturns{}
	since := acc.Start()
	if n := len(checks); n > 0 {
		last := checks[n-1]
		spans := []returnsSpan{{last.Flows, last.Diff}}
		r.Heads = []returnsHead{{"Latest", shortDate(last.Since)}}
		if n > 1 {
			var all returnsSpan
			for _, c := range checks {
				all.flows.Add(c.Flows)
				all.growth += c.Diff
			}
			spans = append(spans, all)
			r.Heads = append(r.Heads, returnsHead{"In all", shortDate(checks[0].Since)})
		}
		r.Rows = returnsRows(spans, currency)
		since = last.Date
	}
	if f := acc.FlowsAfter(since); since != "" {
		for _, p := range []struct {
			label string
			v     int64
		}{{"dividends", f.Dividends}, {"interest", f.Interest}, {"fees", -f.Fees}} {
			if p.v != 0 {
				r.Pending = append(r.Pending, returnsCell{Label: p.label, Text: money.FormatSigned(p.v, currency), Class: signClass(p.v)})
			}
		}
		if len(r.Pending) > 0 {
			r.PendingSince = shortDate(since)
		}
	}
	if len(r.Rows) == 0 && len(r.Pending) == 0 {
		return nil
	}
	return r
}

// returnsRows are the table's rows for its columns: dividends, interest,
// fees and growth when the transactions show any of the first three (each
// only when some column has it), then the total.
func returnsRows(spans []returnsSpan, currency string) []returnsRow {
	row := func(label, title string, v func(returnsSpan) int64) returnsRow {
		r := returnsRow{Label: label, Title: title}
		for _, s := range spans {
			n := v(s)
			r.Cells = append(r.Cells, returnsCell{Text: money.FormatSigned(n, currency), Class: signClass(n)})
		}
		return r
	}
	some := func(v func(returnsSpan) int64) bool {
		for _, s := range spans {
			if v(s) != 0 {
				return true
			}
		}
		return false
	}
	parts := []struct {
		label, title string
		v            func(returnsSpan) int64
	}{
		{"Dividends", "Dividends paid into the account", func(s returnsSpan) int64 { return s.flows.Dividends }},
		{"Interest", "Interest paid into the account", func(s returnsSpan) int64 { return s.flows.Interest }},
		{"Fees", "Fees taken from the account", func(s returnsSpan) int64 { return -s.flows.Fees }},
	}
	var rows []returnsRow
	for _, p := range parts {
		if some(p.v) {
			rows = append(rows, row(p.label, p.title, p.v))
		}
	}
	total := func(s returnsSpan) int64 { return s.flows.Earned() + s.growth }
	if len(rows) == 0 {
		return []returnsRow{row("Returns", "Growth in value beyond the money paid in and taken out", total)}
	}
	rows = append(rows, row("Growth", "The change in value that dividends, interest, fees and money paid in or taken out don't explain",
		func(s returnsSpan) int64 { return s.growth }))
	t := row("Returns", "Dividends, interest and growth, less fees", total)
	t.Total = true
	return append(rows, t)
}

func signClass(v int64) string {
	switch {
	case v > 0:
		return "pos"
	case v < 0:
		return "neg"
	}
	return ""
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
