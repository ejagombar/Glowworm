package server

import (
	"strings"
	"testing"
)

// Dividends and interest stay off Transactions and are listed on their
// savings account's page; savings accounts sit apart from spending ones.
func TestSavingsPaymentsMoveOffTransactions(t *testing.T) {
	a, c := newLockTestApp(t)
	insertAccount(t, a.DB, "Current", 0, "")
	insertAccount(t, a.DB, "ISA", 0, "")
	if _, err := a.DB.Exec(`UPDATE accounts SET type = 'savings' WHERE id = 'ISA'`); err != nil {
		t.Fatal(err)
	}
	insertTx(t, a.DB, "spend", "Current", "2026-02-01", -1500)
	ts := "2026-01-01T00:00:00Z"
	if _, err := a.DB.Exec(`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, dedupe_hash, created_at, updated_at) VALUES
		('d1','ISA','2026-02-10','Murray Int',1299,'GBP','return','dividend','h1',?,?),
		('i1','ISA','2026-02-15','Interest',85,'GBP','return','interest','h2',?,?)`, ts, ts, ts, ts); err != nil {
		t.Fatal(err)
	}

	for _, u := range []string{"/transactions?period=all", "/transactions?period=all&account=ISA", "/transactions/rows?period=all"} {
		page := c.do("GET", u, "", "").Body.String()
		for _, gone := range []string{`data-tx-id="d1"`, `data-tx-id="i1"`, "Dividends, interest and fees"} {
			if strings.Contains(page, gone) {
				t.Errorf("%s still has %q", u, gone)
			}
		}
	}
	page := c.do("GET", "/transactions?period=all", "", "").Body.String()
	if !strings.Contains(page, `data-tx-id="spend"`) {
		t.Error("Transactions lost an ordinary transaction")
	}
	grid := page[strings.Index(page, `id="accountsGrid"`):strings.Index(page, `class="accounts-minor"`)]
	if strings.Contains(grid, "?account=ISA") || !strings.Contains(grid, "?account=Current") {
		t.Error("the main account cards should hold the spending accounts only")
	}
	if !strings.Contains(page, `class="account-chip" href="/transactions?account=ISA"`) {
		t.Error("the savings account has no chip of its own")
	}

	acct := c.do("GET", "/savings/ISA?period=all", "", "").Body.String()
	for _, want := range []string{"Dividends &amp; interest", `data-tx-id="d1"`, `data-tx-id="i1"`, `data-edit-tx="d1"`, `tx-amount pos">&#43;£13.84`} {
		if !strings.Contains(acct, want) {
			t.Errorf("the ISA's page lacks %q", want)
		}
	}
}
