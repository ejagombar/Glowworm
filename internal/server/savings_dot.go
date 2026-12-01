package server

import (
	"context"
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
		Due     bool            `json:"due"`
		Text    string          `json:"text"`
		Returns *savingsReturns `json:"returns"`
	}
	accounts := map[string]status{}
	due := 0
	for _, st := range b.Statuses() {
		if st.Account.Type != "savings" {
			continue
		}
		accounts[st.Account.ID] = status{Due: st.Due, Text: balanceAge(st), Returns: returnsOf(st.Account, a.Settings.Get().Currency)}
		if st.Due {
			due++
		}
	}
	writeJSON(w, map[string]any{"due": due, "accounts": accounts})
	return nil
}
