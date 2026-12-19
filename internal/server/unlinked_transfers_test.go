package server

import (
	"strings"
	"testing"
)

// Transactions points to the transfers with no other side linked, the
// unlinked view shows each one's likely match, and linking clears it.
func TestUnlinkedTransfers(t *testing.T) {
	a, c := newLockTestApp(t)
	insertAccount(t, a.DB, "Current", 0, "2026-01-01")
	insertAccount(t, a.DB, "Saver", 0, "2026-01-01")
	ts := "2026-01-01T00:00:00Z"
	if _, err := a.DB.Exec(`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, dedupe_hash, created_at, updated_at) VALUES
		('out','Current','2026-02-01','To Saver',-5000,'GBP','transfer','h1',?,?),
		('in','Saver','2026-02-03','From Current',5000,'GBP','income','h2',?,?),
		('lone','Current','2026-02-10','To Amex',-2500,'GBP','transfer','h3',?,?),
		('far','Saver','2026-03-20','Late',2500,'GBP','income','h4',?,?)`, ts, ts, ts, ts, ts, ts, ts, ts); err != nil {
		t.Fatal(err)
	}

	page := c.do("GET", "/transactions?period=all", "", "").Body.String()
	if !strings.Contains(page, "2 transfers aren't linked to their other side") || !strings.Contains(page, "type=unlinked") {
		t.Error("Transactions doesn't point to the 2 unlinked transfers")
	}
	view := c.do("GET", "/transactions?period=all&type=unlinked", "", "").Body.String()
	if strings.Contains(view, `data-tx-id="in"`) {
		t.Error("the unlinked view lists a transaction that isn't a transfer")
	}
	if !strings.Contains(view, `data-link-tx="out" data-link-to="in"`) {
		t.Error("the transfer out isn't offered its match")
	}
	lone := view[strings.Index(view, `data-tx-id="lone"`):]
	lone = lone[:strings.Index(lone, "</tr>")]
	if !strings.Contains(lone, "No matching transaction") || strings.Contains(lone, "data-link-tx") {
		t.Error("a transfer with no match within a week was offered one")
	}
	rows := c.do("GET", "/transactions/rows?period=all&type=unlinked", "", "").Body.String()
	if !strings.Contains(rows, `data-link-to="in"`) {
		t.Error("rows loaded on scroll lack their match")
	}

	if rec := c.do("POST", "/api/v1/transactions/out/link", "application/json", `{"counterpart_id":"in"}`); rec.Code != 200 {
		t.Fatalf("link: %d %s", rec.Code, rec.Body)
	}
	page = c.do("GET", "/transactions?period=all", "", "").Body.String()
	if !strings.Contains(page, "1 transfer isn't linked") {
		t.Error("linking didn't take the transfer off the count")
	}
}
