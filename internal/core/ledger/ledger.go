// Package ledger works out accounts' balances over time, and what follows
// from them (balances due an update), from the stored
// opening balances, valuations and transactions. It reads a compact
// summary (one row per account per day that had transactions, plus the
// valuations) and computes everything else on demand, so the cost follows
// the number of days with activity, not the length of history.
//
// The rules are those of balances.Expected: a valuation sets the balance at
// the end of its day; transactions count after the latest valuation before
// them or, with none, after the opening balance date.
package ledger

import (
	"context"
	"database/sql"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Querier is what Load reads through: a *sql.DB, *sql.Conn or *sql.Tx.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// DefaultReminderDays is how old a savings account's latest balance may get
// before it's due an update, when the settings don't say. It's one setting
// for every savings account; other accounts are never due.
const DefaultReminderDays = 30

// SettingReminderDays is the settings key for that default (0 turns the
// default off).
const SettingReminderDays = "reminder_default_days"

// Book is everything Load read, as of Today.
type Book struct {
	Today        string
	ReminderDays int
	Accounts     []*Account
	byID         map[string]*Account
	instruments  map[string]*Instrument
	prices       map[string][]pricePoint // by instrument, oldest first
}

// Account is one account and its history.
type Account struct {
	ID, Name, Type, Currency string
	Opening                  int64
	OpeningDate, Created     string

	flows                 map[string]Flows
	values                map[string]int64
	firstFlow, lastFlow   string
	firstValue, lastValue string

	days       []Day    // computed once, on first use
	spreads    []spread // a savings account's growth, spread over its days
	spreadDays map[string]bool
	done       bool

	events    map[string][]holdingEvent // by instrument, oldest first
	dividends map[string][]dividend     // by instrument
}

// Flows is what an account's transactions did over a span, each figure as
// the account sees it: deposits and withdrawals are transfers in and out
// (both positive); income and spend are net of refunds. Dividends,
// Interest and Fees are returns (core.TypeReturn), apart from income and
// spend.
type Flows struct {
	Deposits, Withdrawals, Income, Spend int64
	Dividends, Interest, Fees            int64
}

// Net is the flows' effect on the balance.
func (f Flows) Net() int64 { return f.Deposits - f.Withdrawals + f.Income - f.Spend + f.Earned() }

// Add adds o's figures to f's.
func (f *Flows) Add(o Flows) {
	f.Deposits += o.Deposits
	f.Withdrawals += o.Withdrawals
	f.Income += o.Income
	f.Spend += o.Spend
	f.Dividends += o.Dividends
	f.Interest += o.Interest
	f.Fees += o.Fees
}

// Earned is what an account made over the span from its returns:
// dividends and interest, less fees. With the growth its recorded
// balances show, it's a savings account's returns; its income and
// spending is money moved in and out, like deposits and withdrawals.
func (f Flows) Earned() int64 { return f.Dividends + f.Interest - f.Fees }

// Day is a day on which something happened to an account: the balance
// before and after, and why. Growth is what a recorded balance added over
// what the transactions say (interest, returns), all on the day it's
// recorded; Periods, Between and BalanceOn spread a savings account's
// evenly over the days since the balance before (see spread).
type Day struct {
	Date             string
	Opening, Closing int64
	Flows            Flows
	Growth           int64
}

// Period is an account over one period of a grain. Closing = Opening +
// Flows.Net() + Growth. A savings account's growth is spread evenly over
// the days between its recorded balances, so a period between two has its
// share; dividends, interest and fees count on the day they're paid.
type Period struct {
	Grain, Label, Start, End string
	Opening, Closing         int64
	Flows                    Flows
	Growth                   int64
}

// Load reads the book as of today.
func Load(ctx context.Context, q Querier, today string) (*Book, error) {
	b := &Book{Today: today, ReminderDays: DefaultReminderDays, byID: map[string]*Account{}}
	if err := b.loadAccounts(ctx, q); err != nil {
		return nil, err
	}
	if err := b.loadFlows(ctx, q); err != nil {
		return nil, err
	}
	if err := b.loadValues(ctx, q); err != nil {
		return nil, err
	}
	if err := b.loadSettings(ctx, q); err != nil {
		return nil, err
	}
	if err := b.loadHoldings(ctx, q); err != nil {
		return nil, err
	}
	// Worked out now, so the book is read-only from here and can be shared.
	for _, a := range b.Accounts {
		a.Days()
	}
	return b, nil
}

func (b *Book) loadSettings(ctx context.Context, q Querier) error {
	rows, err := q.QueryContext(ctx, `SELECT value FROM settings WHERE key = ?`, SettingReminderDays)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		var v string
		if rows.Scan(&v) == nil {
			if n, err := strconv.Atoi(strings.Trim(strings.TrimSpace(v), `"`)); err == nil && n >= 0 {
				b.ReminderDays = n
			}
		}
	}
	return rows.Err()
}

func (b *Book) loadAccounts(ctx context.Context, q Querier) error {
	rows, err := q.QueryContext(ctx, `SELECT id, name, type, currency, opening_balance_minor,
		COALESCE(opening_balance_date, ''), created_at
		FROM accounts WHERE deleted_at IS NULL ORDER BY name, id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		a := &Account{flows: map[string]Flows{}, values: map[string]int64{}}
		if err := rows.Scan(&a.ID, &a.Name, &a.Type, &a.Currency, &a.Opening, &a.OpeningDate, &a.Created); err != nil {
			return err
		}
		b.Accounts = append(b.Accounts, a)
		b.byID[a.ID] = a
	}
	return rows.Err()
}

func (b *Book) loadFlows(ctx context.Context, q Querier) error {
	rows, err := q.QueryContext(ctx, `SELECT account_id, date,
		COALESCE(SUM(CASE WHEN type = 'transfer' AND amount_minor > 0 THEN amount_minor END), 0),
		COALESCE(SUM(CASE WHEN type = 'transfer' AND amount_minor < 0 THEN -amount_minor END), 0),
		COALESCE(SUM(CASE WHEN type = 'income' THEN amount_minor END), 0),
		COALESCE(SUM(CASE WHEN type NOT IN ('transfer', 'income', 'return') THEN -amount_minor END), 0),
		COALESCE(SUM(CASE WHEN type = 'return' AND kind = 'dividend' THEN amount_minor END), 0),
		COALESCE(SUM(CASE WHEN type = 'return' AND kind NOT IN ('dividend', 'fee') THEN amount_minor END), 0),
		COALESCE(SUM(CASE WHEN type = 'return' AND kind = 'fee' THEN -amount_minor END), 0)
		FROM transactions WHERE deleted_at IS NULL GROUP BY account_id, date`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, date string
		var f Flows
		if err := rows.Scan(&id, &date, &f.Deposits, &f.Withdrawals, &f.Income, &f.Spend,
			&f.Dividends, &f.Interest, &f.Fees); err != nil {
			return err
		}
		a := b.byID[id]
		if a == nil || !validDay(date) {
			continue
		}
		a.flows[date] = f
		if a.firstFlow == "" || date < a.firstFlow {
			a.firstFlow = date
		}
		if date > a.lastFlow {
			a.lastFlow = date
		}
	}
	return rows.Err()
}

func (b *Book) loadValues(ctx context.Context, q Querier) error {
	// Ordered so the latest recorded value of a day wins, as in balances.
	rows, err := q.QueryContext(ctx, `SELECT account_id, date, value_minor FROM valuations
		WHERE deleted_at IS NULL ORDER BY account_id, date, created_at`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, date string
		var v int64
		if err := rows.Scan(&id, &date, &v); err != nil {
			return err
		}
		a := b.byID[id]
		if a == nil || !validDay(date) {
			continue
		}
		a.values[date] = v
		if a.firstValue == "" || date < a.firstValue {
			a.firstValue = date
		}
		if date > a.lastValue {
			a.lastValue = date
		}
	}
	return rows.Err()
}

// Account returns the account with id, or nil.
func (b *Book) Account(id string) *Account { return b.byID[id] }

func validDay(s string) bool {
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

// Start is the account's first day: its opening balance date, or its first
// counted transaction or valuation; "" for an account with nothing at all.
func (a *Account) Start() string {
	// Transactions before the opening balance date don't count, so they
	// don't start the account either.
	start, firsts := a.OpeningDate, []string{a.firstFlow, a.firstValue}
	if start != "" {
		firsts = firsts[1:]
	}
	for _, d := range firsts {
		if d != "" && (start == "" || d < start) {
			start = d
		}
	}
	if start != "" && !validDay(start) {
		start = ""
	}
	if start == "" && a.Opening != 0 && len(a.Created) >= 10 && validDay(a.Created[:10]) {
		start = a.Created[:10]
	}
	return start
}

// LastValued is the date of the account's latest recorded balance, or "".
func (a *Account) LastValued() string { return a.lastValue }

// Days are the account's days with activity, oldest first. The first
// valuation, with no opening balance date on or before it, says what the
// account held to begin with rather than how it grew (as the reconcile
// check reads it), so the difference moves into the opening balance.
func (a *Account) Days() []Day {
	if a.done {
		return a.days
	}
	a.done = true
	if a.Start() == "" {
		return nil
	}
	dates := map[string]bool{}
	for d := range a.flows {
		dates[d] = true
	}
	for d := range a.values {
		dates[d] = true
	}
	var order []string
	for d := range dates {
		order = append(order, d)
	}
	sort.Strings(order)
	walk := func(opening int64) ([]Day, int64) {
		var out []Day
		bal := opening
		seenValue := false
		var rebase int64
		since := ""
		if validDay(a.OpeningDate) {
			since = a.OpeningDate
		}
		a.spreads, a.spreadDays = nil, map[string]bool{}
		for _, d := range order {
			day := Day{Date: d, Opening: bal}
			if seenValue || a.OpeningDate == "" || d > a.OpeningDate {
				day.Flows = a.flows[d]
			}
			closing := bal + day.Flows.Net()
			if v, ok := a.values[d]; ok {
				drift := v - closing
				if !seenValue && (a.OpeningDate == "" || a.OpeningDate > d) {
					rebase = drift
				} else {
					day.Growth = drift
					if drift != 0 && a.Type == "savings" && since != "" && since < d {
						a.spreads = append(a.spreads, spread{after: since, to: d, afterDay: dayNumber(since),
							days: daysBetween(since, d), amount: drift})
						a.spreadDays[d] = true
					}
				}
				closing = v
				seenValue = true
				since = d
			}
			day.Closing = closing
			bal = closing
			out = append(out, day)
		}
		return out, rebase
	}
	days, rebase := walk(a.Opening)
	if rebase != 0 {
		days, _ = walk(a.Opening + rebase)
	}
	// From here on Opening is the effective starting balance.
	a.Opening += rebase
	a.days = days
	return days
}

// Check is a recorded balance set against what the transactions say the
// account held that day. Diff is the difference: for a savings account its
// returns (interest, growth, money from outside) since the balance before;
// for any other account a divergence to find. Since is the recorded or
// opening balance it's measured from. A Start is the first value with no
// opening balance before it: it says what the account began with, so
// there's nothing to check it against. Flows are the transactions counted
// since then, up to and including the day.
type Check struct {
	Date        string
	Value, Diff int64
	Since       string
	Start       bool
	Flows       Flows
}

// Expected is what the transactions say the account held that day.
func (c Check) Expected() int64 { return c.Value - c.Diff }

// Returns is what a savings account made since the balance before:
// dividends and interest less fees, and the growth the balance shows.
func (c Check) Returns() int64 { return c.Flows.Earned() + c.Diff }

// Checks are the account's recorded balances, oldest first, one a day (the
// latest recorded that day), each set against its transactions.
func (a *Account) Checks() []Check {
	var out []Check
	since := ""
	if validDay(a.OpeningDate) {
		since = a.OpeningDate
	}
	var flows Flows
	for _, d := range a.Days() {
		flows.Add(d.Flows)
		v, ok := a.values[d.Date]
		if !ok {
			continue
		}
		c := Check{Date: d.Date, Value: v}
		if len(out) == 0 && (a.OpeningDate == "" || a.OpeningDate > d.Date) {
			c.Start = true
		} else {
			c.Diff, c.Since, c.Flows = d.Growth, since, flows
		}
		out = append(out, c)
		since = d.Date
		flows = Flows{}
	}
	return out
}

// FlowsAfter are the account's counted transactions after date ("" for
// all of them).
func (a *Account) FlowsAfter(date string) Flows {
	var f Flows
	for _, d := range a.Days() {
		if d.Date > date {
			f.Add(d.Flows)
		}
	}
	return f
}

// Between sums the account's counted transactions and the growth its
// recorded balances show on the days from..to ("" for an open end), as
// Periods counts them.
func (a *Account) Between(from, to string) (f Flows, growth int64) {
	for _, d := range a.Days() {
		if (from == "" || d.Date >= from) && (to == "" || d.Date <= to) {
			f.Add(d.Flows)
			growth += a.lump(d)
		}
	}
	return f, growth + a.spreadIn(from, to)
}

// spread is growth a recorded balance showed, over the days after the
// balance before it, up to and including its own. An account's spreads
// are in order and don't overlap.
type spread struct {
	after, to      string
	afterDay, days int // afterDay as dayNumber has it
	amount         int64
}

// through is how much of s had accrued by the end of date (day being its
// dayNumber): none before it starts, all of it from its last day, else a
// share by days, rounded.
func (s spread) through(date string, day int) int64 {
	switch {
	case date <= s.after:
		return 0
	case date >= s.to || s.days <= 0:
		return s.amount
	}
	return int64(math.Round(float64(s.amount) * float64(day-s.afterDay) / float64(s.days)))
}

// lump is the growth d counts on its own day: all of it, unless it's
// spread.
func (a *Account) lump(d Day) int64 {
	if a.spreadDays[d.Date] {
		return 0
	}
	return d.Growth
}

// pending is the spread growth accrued by the end of date that the
// balance its spread ends on, still to come, hasn't yet counted.
func (a *Account) pending(date string) int64 {
	i := sort.Search(len(a.spreads), func(i int) bool { return a.spreads[i].to > date })
	if i == len(a.spreads) || a.spreads[i].after >= date {
		return 0
	}
	return a.spreads[i].through(date, dayNumber(date))
}

// spreadIn is the spread growth that accrued on the days from..to (""
// for an open end).
func (a *Account) spreadIn(from, to string) int64 {
	if len(a.spreads) == 0 {
		return 0
	}
	i := 0
	before, beforeDay := "", 0
	if from != "" {
		i = sort.Search(len(a.spreads), func(i int) bool { return a.spreads[i].to >= from })
		before = prevDay(from)
		beforeDay = dayNumber(before)
	}
	toDay := 0
	if to != "" {
		toDay = dayNumber(to)
	}
	var n int64
	for ; i < len(a.spreads) && (to == "" || a.spreads[i].after < to); i++ {
		s := a.spreads[i]
		hi := s.amount
		if to != "" {
			hi = s.through(to, toDay)
		}
		if before != "" {
			hi -= s.through(before, beforeDay)
		}
		n += hi
	}
	return n
}

// dayNumber is d as a count of days, for differences; 0 if it isn't a
// date.
func dayNumber(d string) int {
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return 0
	}
	return int(t.Unix() / 86400)
}

// CheckOn is the latest check on or before date.
func (a *Account) CheckOn(date string) (Check, bool) {
	cs := a.Checks()
	i := sort.Search(len(cs), func(i int) bool { return cs[i].Date > date })
	if i == 0 {
		return Check{}, false
	}
	return cs[i-1], true
}

// BalanceOn is the account's balance at the end of date.
func (a *Account) BalanceOn(date string) int64 {
	days := a.Days()
	i := sort.Search(len(days), func(i int) bool { return days[i].Date > date })
	if i == 0 {
		return a.Opening + a.pending(date)
	}
	return days[i-1].Closing + a.pending(date)
}

// End is the last day a series of the account runs to: today, or its last
// dated entry when that's later.
func (a *Account) End(today string) string {
	end := today
	for _, d := range []string{a.lastFlow, a.lastValue} {
		if d > end {
			end = d
		}
	}
	return end
}

// Periods are the account's periods at grain (day, week, month or year)
// from its start to its end (see End), keeping only those that overlap
// from..to ("" for open ends). Every period is there, active or not, so
// balances add up across accounts.
func (a *Account) Periods(grain, from, to, today string) []Period {
	start := a.Start()
	if start == "" {
		return nil
	}
	end := a.End(today)
	if start > end {
		end = start
	}
	days := a.Days()
	var out []Period
	label, pStart, pEnd := PeriodOf(start, grain)
	bal := a.Opening
	di := 0
	if from != "" && from > pEnd {
		// Jump to the period from falls in, carrying the balance over.
		label, pStart, pEnd = PeriodOf(from, grain)
		di = sort.Search(len(days), func(i int) bool { return days[i].Date >= pStart })
		if di > 0 {
			bal = days[di-1].Closing
		}
	}
	for pStart <= end {
		p := Period{Grain: grain, Label: label, Start: pStart, End: pEnd, Opening: bal + a.pending(prevDay(pStart))}
		for di < len(days) && days[di].Date <= pEnd {
			d := days[di]
			p.Flows.Add(d.Flows)
			p.Growth += a.lump(d)
			bal = d.Closing
			di++
		}
		p.Growth += a.spreadIn(pStart, pEnd)
		p.Closing = bal + a.pending(pEnd)
		if (from == "" || p.End >= from) && (to == "" || p.Start <= to) {
			out = append(out, p)
		}
		if to != "" && p.Start > to {
			break
		}
		next := nextDay(pEnd)
		label, pStart, pEnd = PeriodOf(next, grain)
	}
	return out
}

// Grains are the period sizes Periods takes.
var Grains = []string{"day", "week", "month", "year"}

// PeriodOf is the period a day falls in at a grain, labelled as widget
// queries label buckets: the day, the Monday a week starts on, YYYY-MM or
// YYYY. start and end are its first and last calendar days.
func PeriodOf(d, grain string) (label, start, end string) {
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return d, d, "9999-12-31"
	}
	switch grain {
	case "week":
		s := t.AddDate(0, 0, -((int(t.Weekday()) + 6) % 7))
		return s.Format("2006-01-02"), s.Format("2006-01-02"), s.AddDate(0, 0, 6).Format("2006-01-02")
	case "month":
		s := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
		return s.Format("2006-01"), s.Format("2006-01-02"), s.AddDate(0, 1, -1).Format("2006-01-02")
	case "year":
		return t.Format("2006"), t.Format("2006") + "-01-01", t.Format("2006") + "-12-31"
	}
	return d, d, d
}

func prevDay(d string) string {
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 0, -1).Format("2006-01-02")
}

func nextDay(d string) string {
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return "9999-12-31\x00"
	}
	return t.AddDate(0, 0, 1).Format("2006-01-02")
}

// daysBetween is whole days from a to b.
func daysBetween(a, b string) int {
	ta, err1 := time.Parse("2006-01-02", a)
	tb, err2 := time.Parse("2006-01-02", b)
	if err1 != nil || err2 != nil {
		return 0
	}
	return int(math.Round(tb.Sub(ta).Hours() / 24))
}
