package server

import (
	"context"
	"html/template"
	"net/http"
)

// balancesDue is how many savings balances are out of date: the count on
// the Savings tab, which goes down only as they're updated.
func (a *App) balancesDue(ctx context.Context) int {
	b, err := a.book(ctx)
	if err != nil {
		a.Log.Warn("balances due", "err", err)
		return 0
	}
	n := 0
	for _, st := range b.Statuses() {
		if st.Due {
			n++
		}
	}
	return n
}

// apiSavingsStatus is how up to date each savings balance is, as the
// Savings page shows it, and the tab's count; the page fetches it after a
// balance is recorded or deleted so the alerts go without a reload.
func (a *App) apiSavingsStatus(w http.ResponseWriter, r *http.Request) error {
	b, err := a.book(r.Context())
	if err != nil {
		return err
	}
	type status struct {
		Due          bool          `json:"due"`
		Text         string        `json:"text"`
		ReturnsHTML  template.HTML `json:"returns_html"`
		HoldingsHTML template.HTML `json:"holdings_html"`
	}
	_, from, to, label := a.resolvedPeriod(w, r)
	accounts := map[string]status{}
	due := 0
	for _, st := range b.Statuses() {
		if st.Account.Type != "savings" {
			continue
		}
		s := status{Due: st.Due, Text: balanceAge(st)}
		if ret := returnsOf(st.Account, a.Settings.Get().Currency, from, to, label, b.Today); ret != nil {
			if s.ReturnsHTML, err = a.Render.FragmentHTML("savings-returns", ret); err != nil {
				return err
			}
		}
		if s.HoldingsHTML, err = a.Render.FragmentHTML("savings-holdings", holdingsOf(b, st.Account, a.Settings.Get().Currency)); err != nil {
			return err
		}
		accounts[st.Account.ID] = s
		if st.Due {
			due++
		}
	}
	writeJSON(w, map[string]any{"due": due, "accounts": accounts})
	return nil
}
