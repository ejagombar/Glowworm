package server

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ejagombar/Glowworm/internal/core"
	"github.com/ejagombar/Glowworm/internal/core/accounts"
	"github.com/ejagombar/Glowworm/internal/core/audit"
	"github.com/ejagombar/Glowworm/internal/core/ledger"
	"github.com/ejagombar/Glowworm/internal/core/periods"
	"github.com/ejagombar/Glowworm/internal/core/query"
	"github.com/ejagombar/Glowworm/internal/core/widgets"
	"github.com/ejagombar/Glowworm/internal/money"
	"github.com/ejagombar/Glowworm/internal/store/repos"
)

type queryMessageView struct {
	Role       string
	Text       string
	TextHTML   template.HTML
	DayLabel   string
	Steps      []string
	WidgetHTML template.HTML
	CreatedAt  string
}

type viewBase struct {
	Title       string
	View        string
	Period      string
	PeriodLabel string
	PeriodFrom  string
	PeriodTo    string
	Currency    string
	Theme       string
	UserName    string
	Privacy     bool
	CSRFToken   string
	SetupDone   bool
	AuthMode    string
	Standalone  bool
	// Nonce marks the page's own inline scripts as allowed to run; see
	// contentSecurityPolicy.
	Nonce string
	// DataVersion is the data this page was built from; see dataVersion.
	DataVersion string
	// BalancesDue is how many savings balances are out of date, shown on
	// the Savings tab until they're updated.
	BalancesDue int
}

// shortDate is "22 Oct 2025", matching the date range button in app.js.
func shortDate(iso string) string {
	t, err := time.Parse("2006-01-02", iso)
	if err != nil {
		return iso
	}
	return t.Format("2 Jan 2006")
}

// selectedPeriod is the date range chosen in the masthead. Choosing one puts
// it in the URL (?period=, plus from/to for a custom range), which is
// remembered in a cookie, so every other page and link keeps it until the
// user picks another. Without either, it's the default from Settings.
func (a *App) selectedPeriod(w http.ResponseWriter, r *http.Request) (period, from, to string) {
	q := r.URL.Query()
	if p := q.Get("period"); validPeriod(p) {
		period = p
		if p == periods.Custom {
			from, to = q.Get("from"), q.Get("to")
		}
		v := url.Values{"period": {period}}
		if from != "" || to != "" {
			v.Set("from", from)
			v.Set("to", to)
		}
		http.SetCookie(w, &http.Cookie{Name: periodCookie, Value: v.Encode(), Path: "/",
			MaxAge: 365 * 24 * 3600, HttpOnly: true, Secure: isTLS(r), SameSite: http.SameSiteLaxMode})
		return period, from, to
	}
	if c, err := r.Cookie(periodCookie); err == nil {
		if v, err := url.ParseQuery(c.Value); err == nil && validPeriod(v.Get("period")) {
			return v.Get("period"), v.Get("from"), v.Get("to")
		}
	}
	period = a.Settings.Get().DefaultPeriod
	if !validPeriod(period) {
		period = periods.All
	}
	return period, "", ""
}

// validPeriod is a choice the date range menu offers.
func validPeriod(p string) bool {
	_, ok := periods.Labels[p]
	return ok && p != periods.ThisMonthPreset
}

// resolvedPeriod is the selected period (see selectedPeriod), its first
// and last days ("" for an open end) and its name as the date range button
// shows it.
func (a *App) resolvedPeriod(w http.ResponseWriter, r *http.Request) (period, from, to, label string) {
	period, from, to = a.selectedPeriod(w, r)
	from, to, label = periods.Resolve(period, from, to, a.Clock.TodayTime())
	if label == "" {
		label = periods.Labels[periods.All]
	}
	// The date range button is drawn with its final label, as app.js would set
	// it, so it doesn't flicker from a placeholder on every page.
	if period == periods.Custom && from != "" && to != "" {
		label = shortDate(from) + " – " + shortDate(to)
	}
	return period, from, to, label
}

func (a *App) base(w http.ResponseWriter, r *http.Request, view, title string) (*viewBase, error) {
	s := a.Settings.Get()
	period, from, to, label := a.resolvedPeriod(w, r)
	privacy := s.PrivacyDefault
	if c, err := r.Cookie(privacyCookie); err == nil {
		privacy = c.Value == "1"
	}
	nonce := randomHex(16)
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy(nonce))
	return &viewBase{
		BalancesDue: a.balancesDue(r.Context()),
		Nonce:       nonce,
		Title:       title, View: view, Period: period, PeriodLabel: label,
		PeriodFrom: from, PeriodTo: to,
		Currency: s.Currency, Theme: s.Theme, UserName: s.UserName,
		Privacy: privacy, CSRFToken: CSRFToken(w, r, a.Secret),
		SetupDone: s.SetupCompleted, AuthMode: a.Cfg.AuthMode, DataVersion: a.version.String(),
	}, nil
}

type accountCard struct {
	ID           string
	Name         string
	Type         string
	TypeLabel    string
	Color        string
	BalanceMinor int64
	BalanceNeg   bool
	RefLast4     string
	TxCount      int
	Corrections  int
	OpeningMinor int64
	OpeningDate  string
}

// accountTypeOrder is where each type of account goes in a list sorted by
// type: debit, then credit, then savings.
var accountTypeOrder = map[string]int{"debit": 0, "credit": 1, "savings": 2}

// byType sorts cards by type, keeping their order within a type.
func byType(cards []*accountCard) []*accountCard {
	rank := func(t string) int {
		if r, ok := accountTypeOrder[t]; ok {
			return r
		}
		return len(accountTypeOrder)
	}
	sort.SliceStable(cards, func(i, j int) bool { return rank(cards[i].Type) < rank(cards[j].Type) })
	return cards
}

func (a *App) accountCards(counts map[string]int) ([]*accountCard, error) {
	list, err := a.Accounts.List(counts)
	if err != nil {
		return nil, err
	}
	out := make([]*accountCard, 0, len(list))
	for _, acct := range list {
		out = append(out, &accountCard{
			ID: acct.ID, Name: acct.Name, Type: acct.Type, TypeLabel: typeLabel(acct.Type),
			Color: acct.Color, BalanceMinor: acct.CurrentBalanceMinor, BalanceNeg: acct.CurrentBalanceMinor < 0,
			RefLast4: acct.RefLast4, TxCount: acct.TxCount, Corrections: acct.CorrectionsCount,
			OpeningMinor: acct.OpeningBalanceMinor, OpeningDate: acct.OpeningBalanceDate,
		})
	}
	return out, nil
}

func typeLabel(t string) string {
	switch t {
	case core.AccountSavings:
		return "Savings"
	case core.AccountCredit:
		return "Credit"
	default:
		return "Debit"
	}
}

func (a *App) handleDashboard(w http.ResponseWriter, r *http.Request) error {
	base, err := a.base(w, r, "dashboard", "Dashboard")
	if err != nil {
		return err
	}
	counts, err := a.Repos.Transactions.CountByAccount(base.PeriodFrom, base.PeriodTo)
	if err != nil {
		return err
	}
	cards, err := a.accountCards(counts)
	if err != nil {
		return err
	}
	var available, savings int64
	for _, c := range cards {
		if c.Type == core.AccountSavings {
			savings += c.BalanceMinor
		} else {
			available += c.BalanceMinor
		}
	}

	// The three charts are cut from one reading of the accounts' history,
	// over the selected date range (clipped to the history there is and to
	// today). The range's own first and last days are points too, so the
	// line spans the whole range rather than starting at its first
	// transaction.
	today := a.Clock.Today()
	seriesFrom, seriesTo := max(seriesStart(a), base.PeriodFrom), today
	if base.PeriodTo != "" {
		seriesTo = min(base.PeriodTo, today)
	}
	history, historyErr := loadBalanceHistory(a, seriesTo)
	heroSeries := func(scope string) string {
		if historyErr != nil || seriesFrom > seriesTo {
			return balanceSeriesJSON(scope, nil, nil)
		}
		labels, values := history.series(seriesFrom, seriesTo, today, scope, seriesFrom, seriesTo)
		return balanceSeriesJSON(scope, labels, values)
	}
	seriesData := heroSeries("all")
	seriesAvailable := heroSeries("available")
	seriesSavings := heroSeries("savings")

	widgetViews, err := a.WidgetsList(base.Period, base.PeriodFrom, base.PeriodTo)
	if err != nil {
		return err
	}

	data := struct {
		*viewBase
		Accounts       []*accountCard
		AvailableMinor int64
		SavingsMinor   int64
		HeroChart      string
		HeroAvailable  string
		HeroSavings    string
		Widgets        []*PinnedGroup
	}{
		viewBase:       base,
		Accounts:       cards,
		AvailableMinor: available, SavingsMinor: savings,
		HeroChart:     seriesData,
		HeroAvailable: seriesAvailable,
		HeroSavings:   seriesSavings,
		Widgets:       groupPinned(widgetViews),
	}
	return a.Render.Render(w, "dashboard", data)
}

// balanceSeriesJSON is a balance chart's data for the dashboard: one line,
// named and coloured for its scope.
func balanceSeriesJSON(scope string, labels []string, values []int64) string {
	name, color := "Balance", "#0e6f51"
	switch scope {
	case "available":
		name = "Available"
	case "savings":
		name, color = "Savings", "#2f7fb0"
	}
	if len(labels) == 0 {
		return fmt.Sprintf(`{"labels":[],"series":[{"name":%q,"color":%q,"values":[]}]}`, name, color)
	}
	return fmt.Sprintf(`{"labels":%s,"series":[{"name":%q,"color":%q,"values":%s}]}`,
		jsonSlice(labels), name, color, jsonInts(values))
}

func seriesStart(a *App) string {
	var txMin, opMin any
	_ = a.DB.QueryRow(`SELECT MIN(date) FROM transactions WHERE deleted_at IS NULL`).Scan(&txMin)
	_ = a.DB.QueryRow(`SELECT MIN(opening_balance_date) FROM accounts WHERE deleted_at IS NULL AND opening_balance_date <> ''`).Scan(&opMin)
	start := ""
	for _, v := range []any{txMin, opMin} {
		if s, ok := v.(string); ok && s != "" {
			if start == "" || s < start {
				start = s
			}
		}
	}
	if start == "" {
		start = a.Clock.Today()
	}
	return start
}

func balancesSeries(a *App, from, to string) ([]string, []int64, error) {
	return balancePointSeries(a, from, to)
}

func balancePointSeries(a *App, from, to string) ([]string, []int64, error) {
	return balanceScopeSeries(a, from, to, "all")
}

// inScope narrows to the dashboard's split: savings accounts, or everything
// else ("available"). Any other scope takes every account.
func inScope(scope, accountType string) bool {
	switch scope {
	case "savings":
		return accountType == core.AccountSavings
	case "available":
		return accountType != core.AccountSavings
	}
	return true
}

// balanceScopeSeries is the combined balance of the accounts in scope on each
// day between from and to that something happened.
func balanceScopeSeries(a *App, from, to, scope string) ([]string, []int64, error) {
	if from > to {
		from, to = to, from
	}
	h, err := loadBalanceHistory(a, to)
	if err != nil {
		return nil, nil, err
	}
	labels, values := h.series(from, to, a.Clock.Today(), scope)
	return labels, values, nil
}

// balanceHistory is what the balance charts are drawn from: each account's
// opening balance, its corrections and its transactions totalled by day. It
// is read in three queries whatever the number of accounts, and one reading
// serves every scope a page shows.
type balanceHistory struct {
	accounts []*historyAccount
}

type historyAccount struct {
	accountType string
	// A removed account adds nothing to a balance, but the days its
	// transactions and corrections fall on are still points on the chart.
	deleted     bool
	opening     int64
	openingDate string
	txs         []txDay          // oldest first
	vals        []valuationPoint // oldest first; on one day, in the order entered
}

type txDay struct {
	date string
	sum  int64
}

type valuationPoint struct {
	date  string
	value int64
}

// loadBalanceHistory reads every account's history up to and including until.
func loadBalanceHistory(a *App, until string) (*balanceHistory, error) {
	h := &balanceHistory{}
	byID := map[string]*historyAccount{}
	arows, err := a.DB.Query(`SELECT id, type, deleted_at IS NOT NULL, opening_balance_minor, COALESCE(opening_balance_date,'') FROM accounts`)
	if err != nil {
		return nil, err
	}
	defer arows.Close()
	for arows.Next() {
		var id string
		acc := &historyAccount{}
		if err := arows.Scan(&id, &acc.accountType, &acc.deleted, &acc.opening, &acc.openingDate); err != nil {
			return nil, err
		}
		byID[id] = acc
		h.accounts = append(h.accounts, acc)
	}
	if err := arows.Err(); err != nil {
		return nil, err
	}

	trows, err := a.DB.Query(`SELECT account_id, date, SUM(amount_minor) FROM transactions
		WHERE deleted_at IS NULL AND date <= ? GROUP BY account_id, date ORDER BY account_id, date`, until)
	if err != nil {
		return nil, err
	}
	defer trows.Close()
	for trows.Next() {
		var id, date string
		var sum int64
		if err := trows.Scan(&id, &date, &sum); err != nil {
			return nil, err
		}
		if acc := byID[id]; acc != nil {
			acc.txs = append(acc.txs, txDay{date: date, sum: sum})
		}
	}
	if err := trows.Err(); err != nil {
		return nil, err
	}

	vrows, err := a.DB.Query(`SELECT account_id, date, value_minor FROM valuations
		WHERE deleted_at IS NULL AND date <= ? ORDER BY account_id, date, created_at`, until)
	if err != nil {
		return nil, err
	}
	defer vrows.Close()
	for vrows.Next() {
		var id, date string
		var value int64
		if err := vrows.Scan(&id, &date, &value); err != nil {
			return nil, err
		}
		if acc := byID[id]; acc != nil {
			acc.vals = append(acc.vals, valuationPoint{date: date, value: value})
		}
	}
	return h, vrows.Err()
}

// maxSeriesPoints is the most points a chart is given; a longer history is
// thinned evenly, keeping its first and last day.
const maxSeriesPoints = 370

// series is the combined balance of the accounts in scope on each day from
// from to to that has a transaction, a correction or an opening balance, and
// on today and any extra days. An account's balance is its latest correction
// (or its opening balance) plus the transactions since.
func (h *balanceHistory) series(from, to, today, scope string, extra ...string) ([]string, []int64) {
	if from > to {
		from, to = to, from
	}
	within := func(d string) bool { return d >= from && d <= to }
	dates := map[string]bool{}
	for _, acc := range h.accounts {
		if !inScope(scope, acc.accountType) {
			continue
		}
		for _, t := range acc.txs {
			if within(t.date) {
				dates[t.date] = true
			}
		}
		for _, v := range acc.vals {
			if within(v.date) {
				dates[v.date] = true
			}
		}
		if !acc.deleted && within(acc.openingDate) {
			dates[acc.openingDate] = true
		}
	}
	for _, d := range append(extra, today) {
		if within(d) {
			dates[d] = true
		}
	}
	if len(dates) == 0 {
		return nil, nil
	}
	sorted := make([]string, 0, len(dates))
	for d := range dates {
		sorted = append(sorted, d)
	}
	sort.Strings(sorted)
	if len(sorted) > maxSeriesPoints {
		step := (len(sorted) + maxSeriesPoints - 1) / maxSeriesPoints
		kept := []string{sorted[0]}
		for i := step; i < len(sorted); i += step {
			kept = append(kept, sorted[i])
		}
		if last := sorted[len(sorted)-1]; kept[len(kept)-1] != last {
			kept = append(kept, last)
		}
		sorted = kept
	}
	values := make([]int64, len(sorted))
	for _, acc := range h.accounts {
		if acc.deleted || !inScope(scope, acc.accountType) {
			continue
		}
		base := acc.opening
		since := acc.openingDate
		var txAfter int64
		txi, vi := 0, 0
		for i, d := range sorted {
			for vi < len(acc.vals) && acc.vals[vi].date <= d {
				base = acc.vals[vi].value
				since = acc.vals[vi].date
				txi, txAfter = 0, 0
				vi++
			}
			for txi < len(acc.txs) && acc.txs[txi].date <= d {
				if since == "" || acc.txs[txi].date > since {
					txAfter += acc.txs[txi].sum
				}
				txi++
			}
			values[i] += base + txAfter
		}
	}
	return sorted, values
}

func jsonSlice(items []string) string {
	out := "["
	for i, s := range items {
		if i > 0 {
			out += ","
		}
		out += fmt.Sprintf("%q", s)
	}
	return out + "]"
}

func jsonInts(items []int64) string {
	out := "["
	for i, v := range items {
		if i > 0 {
			out += ","
		}
		out += strconv.FormatInt(v, 10)
	}
	return out + "]"
}

const transactionsPageSize = 50

func (a *App) handleTransactions(w http.ResponseWriter, r *http.Request) error {
	base, err := a.base(w, r, "transactions", "Transactions")
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := repos.ListFilter{
		Q:          q.Get("q"),
		CategoryID: q.Get("category"),
		Type:       q.Get("type"),
		From:       base.PeriodFrom,
		To:         base.PeriodTo,
		NoReturns:  true,
	}
	accountID := q.Get("account")
	counts, err := a.Repos.Transactions.CountByAccount(base.PeriodFrom, base.PeriodTo)
	if err != nil {
		return err
	}
	cards, err := a.accountCards(counts)
	if err != nil {
		return err
	}
	cards = byType(cards)
	allRows, err := a.Repos.Transactions.DisplayRows(f, accountID)
	if err != nil {
		return err
	}
	sortKey, sortDir := txSortParams(q)
	if sortKey != "" {
		repos.SortDisplayRows(allRows, sortKey, sortDir)
	}
	cats, err := a.Repos.Categories.List()
	if err != nil {
		return err
	}
	var selectedName string
	for _, c := range cards {
		if c.ID == accountID {
			selectedName = c.Name
		}
	}
	rows := allRows
	hasMore := false
	if len(rows) > transactionsPageSize {
		rows = rows[:transactionsPageSize]
		hasMore = true
	}
	if err := a.findTransferMatches(f, rows); err != nil {
		return err
	}
	unlinked, err := a.Repos.Transactions.CountUnlinkedTransfers(accountID, base.PeriodFrom, base.PeriodTo)
	if err != nil {
		return err
	}
	// Spending accounts lead; savings accounts sit apart, smaller.
	var spending, saving []*accountCard
	for _, c := range cards {
		if c.Type == core.AccountSavings {
			saving = append(saving, c)
		} else {
			spending = append(spending, c)
		}
	}
	data := struct {
		*viewBase
		Accounts     []*accountCard
		Spending     []*accountCard
		Saving       []*accountCard
		Rows         []*repos.DisplayRow
		Categories   []*core.Category
		SelectedAcc  string
		SelectedName string
		FiltersQ     string
		FiltersCat   string
		FiltersType  string
		Today        string
		HasMore      bool
		NextOffset   int
		Sort, Dir    string
		Unlinked     int
	}{
		viewBase: base, Accounts: cards, Spending: spending, Saving: saving, Rows: rows, Categories: cats,
		SelectedAcc: accountID, SelectedName: selectedName,
		FiltersQ: f.Q, FiltersCat: f.CategoryID, FiltersType: f.Type,
		Today: a.Clock.Today(), HasMore: hasMore, NextOffset: len(rows),
		Sort: sortKey, Dir: sortDir, Unlinked: unlinked,
	}
	return a.Render.Render(w, "transactions", data)
}

// findTransferMatches gives each row of the unlinked transfers view its
// likely other side: the same amount (within 1%) the other way, in another
// account, within a week (transfers.Suggestion.Close), not yet linked.
// Other views are left alone.
func (a *App) findTransferMatches(f repos.ListFilter, rows []*repos.DisplayRow) error {
	if f.Type != repos.UnlinkedTransfers {
		return nil
	}
	for _, row := range rows {
		row.Checked = true
		sugs, err := a.Transfers.Suggestions(row.Rep.ID)
		if err != nil {
			return err
		}
		if len(sugs) > 0 && sugs[0].Close {
			row.Match = sugs[0].Tx
		}
	}
	return nil
}

// txSortParams reads the table's column sort; "" means the default (newest
// first).
func txSortParams(q url.Values) (key, dir string) {
	switch q.Get("sort") {
	case "date", "description", "category", "account", "amount":
		key = q.Get("sort")
	default:
		return "", ""
	}
	dir = "desc"
	if q.Get("dir") == "asc" {
		dir = "asc"
	}
	return key, dir
}

func (a *App) handleTransactionsRows(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "no-store")
	base, err := a.base(w, r, "transactions", "Transactions")
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := repos.ListFilter{
		Q:          q.Get("q"),
		CategoryID: q.Get("category"),
		Type:       q.Get("type"),
		From:       base.PeriodFrom,
		To:         base.PeriodTo,
		NoReturns:  true,
	}
	accountID := q.Get("account")
	offset := 0
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			offset = n
		}
	}
	limit := transactionsPageSize
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	allRows, err := a.Repos.Transactions.DisplayRows(f, accountID)
	if err != nil {
		return err
	}
	sortKey, sortDir := txSortParams(q)
	if sortKey != "" {
		repos.SortDisplayRows(allRows, sortKey, sortDir)
	}
	if offset >= len(allRows) {
		return nil
	}
	end := offset + limit
	if end > len(allRows) {
		end = len(allRows)
	}
	if end < len(allRows) {
		w.Header().Set("X-Has-More", "1")
	}
	if err := a.findTransferMatches(f, allRows[offset:end]); err != nil {
		return err
	}
	w.Header().Set("X-Next-Offset", strconv.Itoa(end))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	for _, row := range allRows[offset:end] {
		if err := a.Render.RenderFragment(w, "tx-tr", map[string]any{
			"Row":      row,
			"Currency": base.Currency,
			"Selected": accountID,
		}); err != nil {
			return err
		}
	}
	return nil
}

// savingsCard is a savings account on the Savings page, with its details
// and how up to date its balance is.
type savingsCard struct {
	*accountCard
	Card        *accountCard        // the same, for the balance panel template
	Vals        []*core.Valuation   // its recorded balances, newest first
	Diffs       map[string]*valDiff // how each balance's check reads, by id
	Returns     *savingsReturns
	Holdings    *savingsHoldings
	Payments    *savingsPayments // on its own page only
	StatusText  string
	Due         bool
	NeverValued bool
	// On the Savings page: the latest returns, and how many investments
	// the account holds and what they're worth.
	ReturnsLine  *returnsSummary
	HoldingsLine string
}

// returnsSummary is a savings card's latest returns, e.g. "+£45.00 since
// 1 Mar 2026".
type returnsSummary struct {
	Text, Class, Period string
}

// handleSavings lists the savings accounts, largest balance first, with what
// matters at a glance; each opens its own page (handleSavingsAccount).
func (a *App) handleSavings(w http.ResponseWriter, r *http.Request) error {
	base, err := a.base(w, r, "savings", "Savings")
	if err != nil {
		return err
	}
	cards, err := a.accountCards(nil)
	if err != nil {
		return err
	}
	book, err := a.book(r.Context())
	if err != nil {
		return err
	}
	saving := []*savingsCard{}
	for _, c := range cards {
		if c.Type != core.AccountSavings {
			continue
		}
		sc := &savingsCard{accountCard: c, Card: c}
		if acc := book.Account(c.ID); acc != nil {
			a.fillStatus(sc, book, acc)
			sc.ReturnsLine = summariseReturns(returnsOf(acc, base.Currency, base.PeriodFrom, base.PeriodTo, base.PeriodLabel, book.Today))
			sc.HoldingsLine = holdingsOf(book, acc, base.Currency).Line()
		}
		saving = append(saving, sc)
	}
	// Largest first.
	sort.SliceStable(saving, func(i, j int) bool { return saving[i].BalanceMinor > saving[j].BalanceMinor })
	return a.Render.Render(w, "savings", struct {
		*viewBase
		Accounts []*savingsCard
	}{base, saving})
}

func (a *App) fillStatus(sc *savingsCard, book *ledger.Book, acc *ledger.Account) {
	st := book.Status(acc)
	sc.Due, sc.NeverValued = st.Due, st.DaysSince < 0
	sc.StatusText = balanceAge(st)
}

func summariseReturns(r *savingsReturns) *returnsSummary {
	if r == nil || len(r.Rows) == 0 {
		return nil
	}
	cells := r.Rows[len(r.Rows)-1].Cells
	if len(cells) == 0 {
		return nil
	}
	return &returnsSummary{Text: cells[0].Text, Class: cells[0].Class, Period: r.Period}
}

// savingsAccount is a savings account's card on its own page, or nil (and
// a 404 sent) when there's no such savings account.
func (a *App) savingsAccount(w http.ResponseWriter, r *http.Request, base *viewBase) (*savingsCard, *ledger.Book, *ledger.Account, error) {
	cards, err := a.accountCards(nil)
	if err != nil {
		return nil, nil, nil, err
	}
	book, err := a.book(r.Context())
	if err != nil {
		return nil, nil, nil, err
	}
	for _, c := range cards {
		if c.ID != r.PathValue("id") || c.Type != core.AccountSavings {
			continue
		}
		acc := book.Account(c.ID)
		if acc == nil {
			break
		}
		sc := &savingsCard{accountCard: c, Card: c}
		a.fillStatus(sc, book, acc)
		return sc, book, acc, nil
	}
	http.NotFound(w, r)
	return nil, nil, nil, nil
}

// handleSavingsAccount is one savings account: its balance and the form to
// update it, its returns and its holdings.
func (a *App) handleSavingsAccount(w http.ResponseWriter, r *http.Request) error {
	base, err := a.base(w, r, "savings", "Savings")
	if err != nil {
		return err
	}
	sc, book, acc, err := a.savingsAccount(w, r, base)
	if sc == nil {
		return err
	}
	base.Title = sc.Name
	// Sent with the page so the panel shows them as it opens, rather
	// than growing once they've been fetched.
	vals, err := a.Accounts.Valuations(sc.ID)
	if err != nil {
		return err
	}
	sort.SliceStable(vals, func(i, j int) bool {
		return vals[i].Date+vals[i].CreatedAt > vals[j].Date+vals[j].CreatedAt
	})
	sc.Vals = vals
	sc.Diffs = valuationDiffs(acc, vals, sc.Type, base.Currency)
	sc.Returns = returnsOf(acc, base.Currency, base.PeriodFrom, base.PeriodTo, base.PeriodLabel, book.Today)
	sc.Holdings = holdingsOf(book, acc, base.Currency)
	if sc.Payments, err = a.savingsPayments(sc.ID, base); err != nil {
		return err
	}
	// The transaction editor offers these, as on Transactions.
	cards, err := a.accountCards(nil)
	if err != nil {
		return err
	}
	return a.Render.Render(w, "savings_account", struct {
		*viewBase
		A        *savingsCard
		Accounts []*accountCard
	}{base, sc, cards})
}

// savingsPayments are a savings account's dividends, interest and fees in
// the selected period: the Transactions page leaves them out.
type savingsPayments struct {
	Rows   []*repos.DisplayRow
	Total  string
	Class  string // pos or neg
	Period string
}

func (a *App) savingsPayments(accountID string, base *viewBase) (*savingsPayments, error) {
	rows, err := a.Repos.Transactions.DisplayRows(repos.ListFilter{
		AccountID: accountID, Type: core.TypeReturn, From: base.PeriodFrom, To: base.PeriodTo,
	}, accountID)
	if err != nil {
		return nil, err
	}
	var total int64
	for _, r := range rows {
		total += r.Rep.AmountMinor
	}
	return &savingsPayments{Rows: rows, Total: money.FormatSigned(total, base.Currency),
		Class: signClass(total), Period: base.PeriodLabel}, nil
}

// balanceAge says how old an account's latest recorded balance is. One
// past its reminder interval says it's out of date; otherwise an account
// whose only balance is its opening one says when it opened.
func balanceAge(st ledger.Status) string {
	if st.DaysSince < 0 {
		return "No balance yet"
	}
	if st.Due {
		return "Balance " + ageSpan(st.DaysSince) + " out of date"
	}
	verb := "Updated"
	if st.Opened {
		verb = "Opened"
	}
	switch st.DaysSince {
	case 0:
		return verb + " today"
	case 1:
		return verb + " yesterday"
	}
	return verb + " " + ageSpan(st.DaysSince) + " ago"
}

// ageSpan is a number of days in words: "30 days", "3 months", "2 years".
func ageSpan(days int) string {
	switch {
	case days == 1:
		return "1 day"
	case days < 60:
		return fmt.Sprintf("%d days", days)
	case days < 730:
		return fmt.Sprintf("%d months", days/30)
	}
	return fmt.Sprintf("%d years", days/365)
}

func (a *App) handleImport(w http.ResponseWriter, r *http.Request) error {
	base, err := a.base(w, r, "import", "Import")
	if err != nil {
		return err
	}
	counts, _ := a.Repos.Transactions.CountByAccount(base.PeriodFrom, base.PeriodTo)
	cards, err := a.accountCards(counts)
	if err != nil {
		return err
	}
	cats, err := a.Repos.Categories.List()
	if err != nil {
		return err
	}
	data := struct {
		*viewBase
		Accounts   []*accountCard
		Categories []*core.Category
	}{viewBase: base, Accounts: cards, Categories: cats}
	return a.Render.Render(w, "import", data)
}

func (a *App) handleHistory(w http.ResponseWriter, r *http.Request) error {
	base, err := a.base(w, r, "history", "History")
	if err != nil {
		return err
	}
	data, err := a.historyData(base, historyFilter(r), historyShow(r), true)
	if err != nil {
		return err
	}
	return a.Render.Render(w, "history", data)
}

func (a *App) handleHistoryPane(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "no-store")
	base, err := a.base(w, r, "history", "History")
	if err != nil {
		return err
	}
	data, err := a.historyData(base, historyFilter(r), historyShow(r), false)
	if err != nil {
		return err
	}
	return a.Render.RenderFragment(w, "history-audit", data)
}

// historyShow is how many audit entries the page was asked to list.
func historyShow(r *http.Request) int {
	if n, _ := strconv.Atoi(r.URL.Query().Get("show")); n > historyPage {
		return n
	}
	return historyPage
}

func historyFilter(r *http.Request) string {
	if f := r.URL.Query().Get("filter"); f != "" {
		return f
	}
	return "all"
}

// historyData builds the History page: the balance timeline (skipped when
// only the audit log is being refreshed) and the audit log.
func (a *App) historyData(base *viewBase, filter string, show int, timeline bool) (any, error) {
	months := []string{}
	latestBalance := int64(0)
	txCount := int64(0)
	cards := []*accountCard{}
	series := ""
	var recon reconReport
	if timeline {
		var minDate any
		_ = a.DB.QueryRow(`SELECT MIN(date) FROM transactions WHERE deleted_at IS NULL`).Scan(&minDate)
		start := time.Now().AddDate(-2, 0, 0).Format("2006-01-02")
		if md, ok := minDate.(string); ok && md != "" {
			start = md
		}
		labels, values, err := balancesSeries(a, start, a.Clock.Today())
		if err != nil {
			return nil, err
		}
		months = labels
		if len(values) > 0 {
			latestBalance = values[len(values)-1]
		}
		if len(months) == 0 {
			months = []string{a.Clock.Today()[:7]}
		}
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM transactions WHERE deleted_at IS NULL AND date <= ?`, a.Clock.Today()).Scan(&txCount)
		counts, _ := a.Repos.Transactions.CountByAccount("", "")
		cards, err = a.accountCards(counts)
		if err != nil {
			return nil, err
		}
		series = seriesJSON(labels, values)
		recon = a.reconcile(context.Background(), a.Clock.Today())
	}
	importAccounts, err := a.Accounts.List(nil)
	if err != nil {
		return nil, err
	}
	opt := audit.ListOptions{}
	switch filter {
	case "you":
		opt.Actor = core.ActorUser
	case "system":
		opt.Actors = []string{core.ActorAI, core.ActorSystem}
	}
	entries, more, err := listHistory(a.Audit.List, opt, show)
	if err != nil {
		return nil, err
	}
	older := ""
	if more {
		older = fmt.Sprintf("/history?filter=%s&show=%d#audit", url.QueryEscape(filter), len(entries)+historyMore)
	}
	entryViews := a.toEntryViews(entries)
	a.markEditableImports(entryViews)
	latest := a.Audit.LatestRewindableID()
	for i := range entryViews {
		v := &entryViews[i]
		v.Undoable = a.Audit.Policy.Evaluate(v.Action, v.State).Revert
		if c := a.Audit.Policy.Evaluate(v.Action, "active"); !c.Revert && !c.Derived {
			v.Fixed = true
		}
		// Only where something after it would actually be undone.
		v.Rewindable = v.State == "active" && v.ID < latest
	}

	blocks := groupAuditEntries(entryViews)
	layoutRail(blocks, more, filter == "all")
	for i := range blocks {
		if b := &blocks[i]; b.Kind == "undone" {
			// What a Redo would set aside, so the page can show it first.
			// A block that can't be redone sets nothing aside; the Redo says why.
			if ids, err := a.Audit.RedoSetsAside(idsOf(b.Entries)); err == nil {
				b.SetsAside = idsCSV(ids)
			}
		}
	}

	data := struct {
		*viewBase
		AuditFilter    string
		Months         []string
		LatestDate     string
		LatestBalance  int64
		TxCountToDate  int64
		Accounts       []*accountCard
		Series         string
		Blocks         []auditBlock
		OlderHref      string
		ImportAccounts []*core.Account
		Recon          reconReport
	}{
		viewBase: base, AuditFilter: filter, Months: months,
		LatestDate: a.Clock.Today(), LatestBalance: latestBalance,
		TxCountToDate: txCount, Accounts: cards,
		Series:         series,
		Blocks:         blocks,
		OlderHref:      older,
		ImportAccounts: importAccounts,
		Recon:          recon,
	}
	return data, nil
}

// reconReport checks each current and credit account's latest recorded
// balance on or before a date against what its transactions say it should
// be: one that disagrees has a missing, duplicate or wrong transaction.
// (Savings accounts are expected to differ, by their returns: the Savings
// page shows those, from the same ledger checks.)
type reconReport struct {
	Status   string     `json:"status"` // verified, diverged or unverified
	Label    string     `json:"label"`
	Hint     string     `json:"hint"`
	Accounts []reconRow `json:"accounts"`
}

type reconRow struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Color    string `json:"color"`
	Currency string `json:"currency"`
	// The latest recorded balance on or before the date; "" when none.
	Date     string `json:"date,omitempty"`
	Value    int64  `json:"value_minor"`
	Expected int64  `json:"expected_minor"`
	Diff     int64  `json:"diff_minor"`
	// Start: the account's first balance, with no opening balance before
	// it, so nothing to check it against.
	Start bool `json:"start,omitempty"`
}

func (a *App) reconcile(ctx context.Context, date string) reconReport {
	rep := reconReport{Status: "unverified", Label: "Unverified", Hint: "No statement balances recorded yet.", Accounts: []reconRow{}}
	book, err := a.book(ctx)
	if err != nil {
		return rep
	}
	rows, err := a.DB.QueryContext(ctx, `SELECT id, name, COALESCE(color, ''), COALESCE(currency, '') FROM accounts
		WHERE deleted_at IS NULL AND type <> 'savings' ORDER BY CASE type WHEN 'debit' THEN 0 ELSE 1 END, created_at, id`)
	if err != nil {
		return rep
	}
	defer rows.Close()
	var diverged, matched []string
	for rows.Next() {
		var r reconRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Color, &r.Currency); err != nil {
			return rep
		}
		if r.Currency == "" {
			r.Currency = a.Settings.Get().Currency
		}
		if acc := book.Account(r.ID); acc != nil {
			if c, ok := acc.CheckOn(date); ok {
				r.Date, r.Value, r.Expected, r.Diff, r.Start = c.Date, c.Value, c.Expected(), c.Diff, c.Start
				switch {
				case c.Start:
				case c.Diff != 0:
					diverged = append(diverged, r.Name)
				default:
					matched = append(matched, r.Name)
				}
			}
		}
		rep.Accounts = append(rep.Accounts, r)
	}
	switch checked := len(diverged) + len(matched); {
	case len(diverged) == 1:
		rep.Status, rep.Label = "diverged", "1 divergence"
		rep.Hint = diverged[0] + " differs from its transactions. Look for a missing, duplicate or wrong transaction."
	case len(diverged) > 1:
		rep.Status, rep.Label = "diverged", fmt.Sprintf("%d divergences", len(diverged))
		rep.Hint = joinNames(diverged) + " differ from their transactions. Look for a missing, duplicate or wrong transaction."
	case checked == len(rep.Accounts) && checked > 0:
		rep.Status, rep.Label = "verified", "In sync"
		rep.Hint = "Every current and credit account matches its statement."
	case checked > 0:
		rep.Status, rep.Label = "verified", "In sync"
		rep.Hint = fmt.Sprintf("%d of %d current and credit accounts match their statements.", checked, len(rep.Accounts))
	}
	return rep
}

// joinNames lists names as "A", "A and B" or "A, B and C".
func joinNames(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func (a *App) handleSettings(w http.ResponseWriter, r *http.Request) error {
	base, err := a.base(w, r, "settings", "Settings")
	if err != nil {
		return err
	}
	counts, _ := a.Repos.Transactions.CountByAccount("", "")
	cards, err := a.accountCards(counts)
	if err != nil {
		return err
	}
	cards = byType(cards)
	s := a.Settings.Get()
	aiSet, err := loadAISetup(a.Repos.AIConfig)
	if err != nil {
		return err
	}
	archives, err := a.Accounts.Archives()
	if err != nil {
		return err
	}
	cats, err := a.Categories.List(base.PeriodFrom, base.PeriodTo)
	if err != nil {
		return err
	}
	data := struct {
		*viewBase
		Categories     []*core.Category
		Username       string // what the owner signs in with; empty without sign-in
		Accounts       []*accountCard
		Archives       []*accounts.Archive
		AIProviders    []aiProviderView
		AIQueriesModel string // "provider:model", or "" for the default
		AICatModel     string
		AIDocModel     string
		SetupDone      bool
		Passkeys       *passkeySettings
		About          aboutView
	}{
		viewBase: base, Categories: cats, Accounts: cards, Archives: archives, About: a.about(),
		AIProviders: aiSet.views(), SetupDone: s.SetupCompleted,
		AIQueriesModel: aiSet.pickerValue(modelRoleQueries), AICatModel: aiSet.pickerValue(modelRoleCategorisation),
		AIDocModel: aiSet.docPickerValue(),
	}
	if a.Cfg.AuthMode == "password" {
		if data.Passkeys, err = a.passkeySettings(r); err != nil {
			return err
		}
		if sess, ok := a.session(r); ok {
			if u, err := a.Repos.Users.Get(sess.UserID); err == nil {
				data.Username = u.Username
			}
		}
	}
	return a.Render.Render(w, "settings", data)
}

func (a *App) handleQueries(w http.ResponseWriter, r *http.Request) error {
	base, err := a.base(w, r, "queries", "Queries")
	if err != nil {
		return err
	}
	days, err := a.Query.DayEntries()
	if err != nil {
		return err
	}
	missing := 0
	for _, d := range days {
		if !d.HasSummary {
			missing++
		}
	}
	if missing > 0 {
		go a.Query.CatchUpSummaries()
	}
	convs, err := a.Query.Repo.ListConversations()
	if err != nil {
		return err
	}
	convID := r.URL.Query().Get("c")
	var conv *core.Conversation
	if convID == "" && len(convs) > 0 {
		conv = convs[0]
		convID = conv.ID
	} else if convID != "" {
		conv, err = a.Query.Repo.GetConversation(convID)
		if err != nil {
			conv = nil
			convID = ""
		}
	}
	const initialPage = 20
	var msgs []queryMessageView
	hasMore := false
	oldest := ""
	if conv != nil {
		if raw, err := a.Query.Repo.MessagesPage(conv.ID, nil, initialPage); err == nil && len(raw) > 0 {
			msgs = toMessageViews(raw)
			oldest = raw[0].CreatedAt + "|" + raw[0].ID
			hasMore = len(raw) == initialPage
		}
	}
	data := struct {
		*viewBase
		Messages         []queryMessageView
		ConversationID   string
		DayEntries       []*query.DayEntry
		MissingSummaries bool
		DayParam         string
		HasMore          bool
		Oldest           string
	}{viewBase: base, Messages: msgs, ConversationID: convID, DayEntries: days,
		MissingSummaries: missing > 0,
		DayParam:         r.URL.Query().Get("day"), HasMore: hasMore, Oldest: oldest}
	return a.Render.Render(w, "queries", data)
}

func toMessageViews(msgs []*core.Message) []queryMessageView {
	out := make([]queryMessageView, 0, len(msgs))
	lastDay := ""
	for _, m := range msgs {
		d := dayKey(m.CreatedAt)
		var dayLabel string
		if d != lastDay {
			dayLabel = dayLabelFor(m.CreatedAt)
			lastDay = d
		}
		view := queryMessageView{Role: m.Role, Text: m.Text, Steps: m.Steps, DayLabel: dayLabel, CreatedAt: m.CreatedAt}
		if m.Role == "assistant" {
			view.TextHTML = template.HTML(formatAssistantText(m.Text))
		}
		if m.Widget != nil && *m.Widget != "" {
			for _, w := range parseStoredWidgets(*m.Widget) {
				view.WidgetHTML += template.HTML(widgetCardHTML(w))
			}
		}
		out = append(out, view)
	}
	return out
}

// Day keys use the server's local timezone, not UTC: grouping by UTC day
// mislabelled late-evening messages for UTC+ users (duplicate Today badges).
func dayLabelFor(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ""
	}
	t = t.Local()
	today := time.Now().Local()
	switch {
	case sameDay(t, today):
		return "Today"
	case sameDay(t, today.AddDate(0, 0, -1)):
		return "Yesterday"
	}
	return t.Format("2 January 2006")
}

func sameDay(a, b time.Time) bool {
	aY, aM, aD := a.Date()
	bY, bM, bD := b.Date()
	return aY == bY && aM == bM && aD == bD
}

func dayKey(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ""
	}
	return t.Local().Format("2006-01-02")
}

func parseStoredWidgets(s string) []*widgets.Widget {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var arr []*widgets.Widget
	if err := json.Unmarshal([]byte(s), &arr); err != nil {
		return nil
	}
	return arr
}

func formatAssistantText(text string) string {
	esc := template.HTMLEscapeString(text)
	var b strings.Builder
	bold := false
	for _, part := range strings.Split(esc, "**") {
		if bold {
			b.WriteString("<strong>")
			b.WriteString(part)
			b.WriteString("</strong>")
		} else {
			b.WriteString(part)
		}
		bold = !bold
	}
	return b.String()
}

func widgetCardHTML(w *widgets.Widget) string {
	var b strings.Builder
	b.WriteString(`<article class="widget span-12" data-widget-id="` + template.HTMLEscapeString(w.ID) + `" data-widget-type="` + template.HTMLEscapeString(w.Type) + `"`)
	b.WriteString(` data-widget-title="` + template.HTMLEscapeString(w.Title) + `"`)
	b.WriteString(` data-widget-data="` + template.HTMLEscapeString(w.DataJSON()) + `"`)
	plan := ""
	if w.Plan != nil {
		if plan = marshalAny(w.Plan); plan == "null" {
			plan = ""
		} else {
			b.WriteString(` data-widget-plan="` + template.HTMLEscapeString(plan) + `"`)
		}
	}
	b.WriteString(`><div class="widget-head"><div class="widget-title">` + template.HTMLEscapeString(w.Title) + `</div>`)
	rules := w.Type == "group_rule" || w.Type == "group_rules" || w.Type == "change" || w.Type == "valuation" || w.Type == "link_transfers"
	if !rules {
		b.WriteString(`<div class="widget-actions">`)
		if refreshable(w.Type, plan) {
			b.WriteString(`
		<button class="widget-btn" data-action="toggle-pin" title="Pin to dashboard"><svg class="icon"><use href="#i-pin"/></svg></button>`)
		}
		b.WriteString(`
		<button class="widget-btn" data-action="edit-widget" title="Widget settings"><svg class="icon"><use href="#i-settings"/></svg></button>
	</div>`)
	}
	b.WriteString(`</div><div class="widget-body">`)
	switch w.Type {
	case "group_rules":
		b.WriteString(`<div class="rules-host" data-rules-kind="list"></div>`)
	case "group_rule":
		b.WriteString(`<div class="rules-host" data-rules-kind="draft" data-draft="` + template.HTMLEscapeString(w.DataJSON()) + `"></div>`)
	case "change":
		b.WriteString(`<div class="rules-host" data-rules-kind="change" data-draft="` + template.HTMLEscapeString(w.DataJSON()) + `"></div>`)
	case "valuation":
		b.WriteString(`<div class="rules-host" data-rules-kind="valuation" data-draft="` + template.HTMLEscapeString(w.DataJSON()) + `"></div>`)
	case "link_transfers":
		b.WriteString(`<div class="rules-host" data-rules-kind="link_transfers"></div>`)
	case "number":
		d, _ := w.Data.(map[string]any)
		b.WriteString(`<div class="num-widget"><div class="num-value">` + template.HTMLEscapeString(str(d["value"])) + `</div>`)
		if d["caption"] != nil {
			b.WriteString(`<div class="num-caption">` + template.HTMLEscapeString(str(d["caption"])) + `</div>`)
		}
		b.WriteString(`</div>`)
	case "text":
		d, _ := w.Data.(map[string]any)
		b.WriteString(`<div class="text-widget"><p>` + template.HTMLEscapeString(str(d["body"])) + `</p></div>`)
	case "table":
		d, _ := w.Data.(map[string]any)
		b.WriteString(`<div class="table-widget"><table><thead><tr>`)
		if cols, ok := d["columns"].([]any); ok {
			for _, c := range cols {
				b.WriteString(`<th>` + template.HTMLEscapeString(str(c)) + `</th>`)
			}
		}
		b.WriteString(`</tr></thead><tbody>`)
		if rows, ok := d["rows"].([]any); ok {
			for _, r := range rows {
				b.WriteString(`<tr>`)
				if cells, ok := r.([]any); ok {
					for _, c := range cells {
						b.WriteString(`<td>` + template.HTMLEscapeString(str(c)) + `</td>`)
					}
				}
				b.WriteString(`</tr>`)
			}
		}
		b.WriteString(`</tbody></table></div>`)
	case "transactions":
		d, _ := w.Data.(map[string]any)
		if txs, ok := d["transactions"].([]any); ok {
			b.WriteString(`<div class="table-widget tx-widget"><table class="tx-table"><thead><tr><th>Date</th><th>Description</th><th>Category</th><th class="num">Amount</th></tr></thead><tbody>`)
			for _, t := range txs {
				tm, _ := t.(map[string]any)
				date := str(tm["date"])
				desc := str(tm["description"])
				cat := str(tm["category"])
				amount := int64(0)
				if f, ok := tm["amount_minor"].(float64); ok {
					amount = int64(f)
				}
				cur := str(tm["currency"])
				if cur == "" {
					cur = "GBP"
				}
				cls := "neg"
				if amount >= 0 {
					cls = "pos"
				}
				b.WriteString(`<tr><td class="cell-sub">` + template.HTMLEscapeString(dayMonth(date)) + `</td><td><div class="cell-merchant">` + template.HTMLEscapeString(desc) + `</div></td><td>` + template.HTMLEscapeString(cat) + `</td><td class="num tx-amount ` + cls + `">` + moneySignedCell(amount, cur) + `</td></tr>`)
			}
			b.WriteString(`</tbody></table></div>`)
		}
	default:
		typ := w.Type
		if typ != "pie" && typ != "line" && typ != "bar" && typ != "progress" && typ != "percent_bar" {
			typ = "bar"
		}
		if typ == "pie" {
			b.WriteString(`<div class="pie-wrap"><div class="pie-chart" data-chart-type="pie" data-chart-data="` + template.HTMLEscapeString(w.DataJSON()) + `"></div></div>`)
		} else {
			b.WriteString(`<div class="chart-host" data-chart-type="` + typ + `" data-chart-data="` + template.HTMLEscapeString(w.DataJSON()) + `"></div>`)
		}
	}
	b.WriteString(`</div></article>`)
	return b.String()
}

func dayMonth(iso string) string {
	t, err := time.Parse("2006-01-02", iso)
	if err != nil {
		return iso
	}
	return t.Format("2 Jan")
}

func moneySignedCell(amount int64, cur string) string {
	cls := "neg"
	sign := "−"
	if amount >= 0 {
		cls = "pos"
		sign = "+"
	}
	return `<span class="` + cls + `">` + sign + money.Format(abs64(amount), cur) + `</span>`
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
