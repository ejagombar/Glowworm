package server

import (
	"strings"
	"testing"
)

// Each savings account's page on the Savings tab keeps its balance; current and credit
// accounts record a statement balance from History's Reconciled card, and the
// account pop-up in Settings no longer records balances at all.
func TestBalancesRecordedOnSavingsAndHistory(t *testing.T) {
	a, c := newLockTestApp(t)
	insertAccount(t, a.DB, "Easy Saver", 0, "2024-01-01")
	insertAccount(t, a.DB, "Current", 0, "2024-01-01")
	if _, err := a.DB.Exec(`UPDATE accounts SET type = 'savings' WHERE id = 'Easy Saver'`); err != nil {
		t.Fatal(err)
	}

	panel := func(body, id string) bool {
		return strings.Contains(body, `data-balance-panel data-account-id="`+id+`"`)
	}

	// The Savings tab lists the account; its balance is kept on its own page.
	savings := c.do("GET", "/savings", "", "").Body.String()
	if !strings.Contains(savings, `href="/savings/Easy%20Saver"`) {
		t.Error("Savings doesn't link to the savings account")
	}
	if strings.Contains(savings, "/savings/Current") {
		t.Error("Savings shows a current account")
	}
	if !panel(c.do("GET", "/savings/Easy%20Saver", "", "").Body.String(), "Easy Saver") {
		t.Error("the savings account's page has no balance panel")
	}
	if code := c.do("GET", "/savings/Current", "", "").Code; code != 404 {
		t.Errorf("a current account's savings page gave %d", code)
	}

	history := c.do("GET", "/history", "", "").Body.String()
	if !strings.Contains(history, `id="reconcileOpen"`) {
		t.Error("History's Reconciled card doesn't open the statement balance pop-up")
	}
	if !panel(history, "Current") {
		t.Error("History can't record a statement balance for the current account")
	}
	if panel(history, "Easy Saver") {
		t.Error("History offers a statement balance for a savings account")
	}

	if settings := c.do("GET", "/settings", "", "").Body.String(); strings.Contains(settings, "data-balance-panel") {
		t.Error("the account pop-up still records balances")
	}
}

// The Savings tab shows each account's balance age, and no goals.
func TestSavingsBalanceAge(t *testing.T) {
	a, c := newLockTestApp(t)
	insertAccount(t, a.DB, "ISA", 0, "")
	if _, err := a.DB.Exec(`UPDATE accounts SET type = 'savings' WHERE id = 'ISA'`); err != nil {
		t.Fatal(err)
	}
	old := "2020-01-01"
	if _, err := a.DB.Exec(`INSERT INTO valuations (id, account_id, value_minor, date, source, created_at, updated_at)
		VALUES ('v1', 'ISA', 500000, ?, 'manual', ?, ?)`, old, old, old); err != nil {
		t.Fatal(err)
	}
	page := c.do("GET", "/savings", "", "").Body.String()
	for _, want := range []string{"years out of date", "is-due"} {
		if !strings.Contains(page, want) {
			t.Errorf("Savings page lacks %q", want)
		}
	}
	if strings.Contains(page, "goal") {
		t.Error("Savings page still mentions goals")
	}
	// Accounts are edited in Settings only.
	if strings.Contains(page, "data-account-form") {
		t.Error("Savings page has a way to edit the account")
	}
	if rec := c.do("GET", "/api/v1/goals", "", ""); rec.Code != 404 {
		t.Errorf("/api/v1/goals: %d", rec.Code)
	}
}

// The Savings tab counts the out-of-date savings balances on every page,
// the Savings page too, and the count goes down only as they're updated.
func TestSavingsTabCount(t *testing.T) {
	a, c := newLockTestApp(t)
	insertAccount(t, a.DB, "ISA", 0, "")
	insertAccount(t, a.DB, "Pension", 0, "")
	insertAccount(t, a.DB, "Current", 0, "")
	if _, err := a.DB.Exec(`UPDATE accounts SET type = 'savings' WHERE id IN ('ISA', 'Pension')`); err != nil {
		t.Fatal(err)
	}
	count := func(path string) string {
		t.Helper()
		body := c.do("GET", path, "", "").Body.String()
		_, rest, ok := strings.Cut(body, `data-balances-due="`)
		if !ok {
			return ""
		}
		n, _, _ := strings.Cut(rest, `"`)
		return n
	}
	if got := count("/transactions"); got != "2" {
		t.Fatalf("count %q, want 2 (the current account is never due)", got)
	}
	if got := count("/savings"); got != "2" {
		t.Errorf("opening Savings changed the count to %q", got)
	}
	if got := count("/transactions"); got != "2" {
		t.Errorf("count %q after opening Savings", got)
	}
	today := a.Clock.Today()
	if _, err := a.DB.Exec(`INSERT INTO valuations (id, account_id, value_minor, date, source, created_at, updated_at)
		VALUES ('v1', 'ISA', 1000, ?, 'manual', ?, ?)`, today, today, today); err != nil {
		t.Fatal(err)
	}
	if got := count("/transactions"); got != "1" {
		t.Errorf("count %q after updating one balance, want 1", got)
	}
	if _, err := a.DB.Exec(`INSERT INTO valuations (id, account_id, value_minor, date, source, created_at, updated_at)
		VALUES ('v2', 'Pension', 1000, ?, 'manual', ?, ?)`, today, today, today); err != nil {
		t.Fatal(err)
	}
	if got := count("/transactions"); got != "" {
		t.Errorf("count %q with everything up to date", got)
	}
}

// The Savings tab lists savings accounts largest first, with no heading
// over them.
func TestSavingsLargestFirst(t *testing.T) {
	a, c := newLockTestApp(t)
	insertAccount(t, a.DB, "Small", 1000, "2024-01-01")
	insertAccount(t, a.DB, "Big", 900000, "2024-01-01")
	insertAccount(t, a.DB, "Middle", 50000, "2024-01-01")
	if _, err := a.DB.Exec(`UPDATE accounts SET type = 'savings'`); err != nil {
		t.Fatal(err)
	}
	page := c.do("GET", "/savings", "", "").Body.String()
	big, mid, small := strings.Index(page, `href="/savings/Big"`), strings.Index(page, `href="/savings/Middle"`), strings.Index(page, `href="/savings/Small"`)
	if big < 0 || mid < 0 || small < 0 || big > mid || mid > small {
		t.Errorf("order: Big %d, Middle %d, Small %d", big, mid, small)
	}
	if strings.Contains(page, "Savings accounts</h2>") {
		t.Error("Savings still has a heading over the accounts")
	}
}
