package server

import (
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
			out[v.ID] = &valDiff{Text: money.FormatSigned(c.Diff, currency), Class: signClass(c.Diff),
				Title: "Returns and other money since " + since}
		case c.Diff == 0:
			out[v.ID] = &valDiff{Text: "Matches", Class: "ok", Title: "Matches its transactions"}
		default:
			out[v.ID] = &valDiff{Text: money.Format(abs(c.Diff), currency) + " out", Class: "bad",
				Title: "Differs from its transactions by " + money.Format(abs(c.Diff), currency)}
		}
	}
	return out
}

// savingsReturns is what a savings account's balances say it has made
// beyond the money moved in and out: at its latest update, and in all.
type savingsReturns struct {
	Latest      string `json:"latest"` // "+£12.00"
	LatestSince string `json:"latest_since"`
	LatestClass string `json:"latest_class"`
	Total       string `json:"total,omitempty"` // "" with only one update to go on
	TotalSince  string `json:"total_since,omitempty"`
	TotalClass  string `json:"total_class,omitempty"`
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
	if len(checks) == 0 {
		return nil
	}
	last := checks[len(checks)-1]
	r := &savingsReturns{
		Latest:      money.FormatSigned(last.Diff, currency),
		LatestSince: shortDate(last.Since),
		LatestClass: signClass(last.Diff),
	}
	if len(checks) > 1 {
		var total int64
		for _, c := range checks {
			total += c.Diff
		}
		r.Total, r.TotalSince = money.FormatSigned(total, currency), shortDate(checks[0].Since)
		r.TotalClass = signClass(total)
	}
	return r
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
