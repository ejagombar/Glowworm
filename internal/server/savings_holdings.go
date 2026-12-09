package server

import (
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"

	"github.com/ejagombar/Glowworm/internal/core/holdings"
	"github.com/ejagombar/Glowworm/internal/core/ledger"
	"github.com/ejagombar/Glowworm/internal/importer"
	"github.com/ejagombar/Glowworm/internal/money"
)

// A savings account's holdings as its Savings card lists them
// (frag_savings_holdings.html), with the forms to record a holding and set
// a price. The page swaps in a fresh copy from /api/v1/savings/status after
// either.
type savingsHoldings struct {
	AccountID string
	count     int
	Name      string // the account's
	Symbol    string
	Rows      []holdingRow
	Total     string
	TotalGain *valDiff
	total     string // even for one holding
	// Names of every investment known, offered when recording a holding.
	Known []string
}

type holdingRow struct {
	InstrumentID string
	Name         string
	Detail       string // units, price and dividends
	Value        string
	Gain         *valDiff
}

// holdingsOf is acc's holdings for its card; display is the currency
// shown for an account without one of its own.
func holdingsOf(b *ledger.Book, acc *ledger.Account, display string) *savingsHoldings {
	cc := acc.Currency
	if cc == "" {
		cc = display
	}
	v := &savingsHoldings{AccountID: acc.ID, Name: acc.Name, Symbol: money.Symbol(cc), Known: b.InstrumentNames()}
	var total, totalGain int64
	allValued, allGain := true, true
	for _, h := range b.Holdings(acc, b.Today) {
		r := holdingRow{InstrumentID: h.Instrument.ID, Name: h.Instrument.Name, Value: "—"}
		parts := []string{importer.FormatQuantity(h.Quantity) + " units"}
		if h.Valued {
			r.Value = money.Format(h.Value, cc)
			total += h.Value
			parts = append(parts, fmtPrice(h.Price, cc)+" on "+shortDate(h.PriceDate))
		} else {
			allValued = false
			parts = append(parts, "no price yet")
		}
		if h.Dividends != 0 {
			parts = append(parts, money.Format(h.Dividends, cc)+" dividends")
		}
		r.Detail = strings.Join(parts, " · ")
		if g, ok := h.Gain(); ok {
			r.Gain = &valDiff{Text: money.FormatSigned(g, cc), Class: signClass(g),
				Title: "Worth " + money.Format(h.Value, cc) + ", cost " + money.Format(h.Cost, cc)}
			totalGain += g
		} else {
			allGain = false
		}
		v.Rows = append(v.Rows, r)
	}
	v.count = len(v.Rows)
	if allValued && len(v.Rows) > 0 {
		v.total = money.Format(total, cc)
	}
	if len(v.Rows) > 1 && allValued {
		v.Total = money.Format(total, cc)
		if allGain {
			v.TotalGain = &valDiff{Text: money.FormatSigned(totalGain, cc), Class: signClass(totalGain)}
		}
	}
	return v
}

// Line is the holdings as the Savings page sums them up: "3 investments ·
// £12,345.00", or "" with none.
func (v *savingsHoldings) Line() string {
	switch {
	case v.count == 0:
		return ""
	case v.total != "":
		return countOf(v.count, "investment") + " · " + v.total
	}
	return countOf(v.count, "investment")
}

// fmtPrice shows a price per unit with the currency's decimals, or more
// when it has them.
func fmtPrice(p, cc string) string {
	exp := money.Exponent(cc)
	whole, frac, _ := strings.Cut(p, ".")
	for len(frac) > exp && strings.HasSuffix(frac, "0") {
		frac = frac[:len(frac)-1]
	}
	for len(frac) < exp {
		frac += "0"
	}
	if frac == "" {
		return money.Symbol(cc) + whole
	}
	return money.Symbol(cc) + whole + "." + frac
}

func (a *App) apiHoldingRecord(w http.ResponseWriter, r *http.Request) error {
	var in holdings.HoldingInput
	if err := decodeBody(r, &in); err != nil {
		return err
	}
	id, err := a.Holdings.RecordHolding(r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, map[string]any{"id": id})
	return nil
}

func (a *App) apiPriceRecord(w http.ResponseWriter, r *http.Request) error {
	var in holdings.PriceInput
	if err := decodeBody(r, &in); err != nil {
		return err
	}
	if strings.TrimSpace(in.Price) == "" && strings.TrimSpace(in.Value) != "" {
		price, err := a.priceOfValue(r, in)
		if err != nil {
			return err
		}
		in.Price = price
	}
	id, err := a.Holdings.RecordPrice(r.PathValue("id"), r.PathValue("iid"), in)
	if err != nil {
		return err
	}
	writeJSON(w, map[string]any{"id": id})
	return nil
}

// priceOfValue is the price per unit that makes the units of the
// investment held on in's day worth in.Value.
func (a *App) priceOfValue(r *http.Request, in holdings.PriceInput) (string, error) {
	book, err := a.book(r.Context())
	if err != nil {
		return "", err
	}
	acc := book.Account(r.PathValue("id"))
	if acc == nil {
		return "", &holdings.ValidationError{Message: "That account no longer exists"}
	}
	date := in.Date
	if date == "" {
		date = a.Clock.Today()
	}
	var q int64
	for _, h := range book.Holdings(acc, date) {
		if h.Instrument.ID == r.PathValue("iid") {
			q = h.Quantity
		}
	}
	return holdings.PriceOfValue(in.Value, q, acc.Currency)
}

// holdingPage is one investment in a savings account: what it's worth and
// how it's done, its price, and its buys, sells and recorded holdings.
type holdingPage struct {
	A          *savingsCard
	Instrument *ledger.Instrument
	Symbol     string
	Stats      []holdingStat
	Events     []holdingEventRow
	// Dividends are the dividends linked to it, paid into this account.
	Dividends []holdingEventRow
}

type holdingStat struct {
	Label, Value, Class, Note string
}

type holdingEventRow struct {
	ID, Date, Type, Label, Amount, Units, AmountInput, Price, Source string
}

func (a *App) handleSavingsHolding(w http.ResponseWriter, r *http.Request) error {
	base, err := a.base(w, r, "savings", "Savings")
	if err != nil {
		return err
	}
	sc, book, acc, err := a.savingsAccount(w, r, base)
	if sc == nil {
		return err
	}
	in := book.Instrument(r.PathValue("iid"))
	if in == nil {
		http.NotFound(w, r)
		return nil
	}
	base.Title = in.Name
	cc := acc.Currency
	if cc == "" {
		cc = base.Currency
	}
	p := &holdingPage{A: sc, Instrument: in, Symbol: money.Symbol(cc)}
	h := ledger.Holding{Instrument: in}
	for _, x := range book.Holdings(acc, book.Today) {
		if x.Instrument.ID == in.ID {
			h = x
		}
	}
	p.Stats = append(p.Stats, holdingStat{Label: "Units", Value: importer.FormatQuantity(h.Quantity)})
	if h.Valued {
		p.Stats = append(p.Stats,
			holdingStat{Label: "Value", Value: money.Format(h.Value, cc)},
			holdingStat{Label: "Price", Value: fmtPrice(h.Price, cc), Note: shortDate(h.PriceDate)})
	} else {
		p.Stats = append(p.Stats, holdingStat{Label: "Value", Value: "—", Note: "no price yet"})
	}
	if h.CostKnown {
		p.Stats = append(p.Stats, holdingStat{Label: "Cost", Value: money.Format(h.Cost, cc)})
	}
	if g, ok := h.Gain(); ok {
		p.Stats = append(p.Stats, holdingStat{Label: "Gain", Value: money.FormatSigned(g, cc), Class: signClass(g)})
	}
	if h.Dividends != 0 {
		p.Stats = append(p.Stats, holdingStat{Label: "Dividends", Value: money.Format(h.Dividends, cc), Class: "pos"})
	}
	// Yield: the last year's dividends against what it's worth now, and
	// against what it cost.
	if y := book.DividendsBetween(acc, in.ID, ledger.YearBefore(book.Today), book.Today); y > 0 && h.Valued && h.Value > 0 {
		st := holdingStat{Label: "Yield", Value: yieldText(y, h.Value)}
		if h.CostKnown && h.Cost > 0 {
			st.Note = yieldText(y, h.Cost) + " on cost"
		}
		p.Stats = append(p.Stats, st)
	}
	evs, err := a.Holdings.Events(acc.ID, in.ID)
	if err != nil {
		return err
	}
	for _, e := range evs {
		row := holdingEventRow{ID: e.ID, Date: e.Date, Type: e.Type, Units: e.Units, Price: e.Price, Source: e.Source}
		switch e.Type {
		case "buy":
			row.Label = "Bought " + e.Units + " units"
		case "sell":
			row.Label = "Sold " + e.Units + " units"
		default:
			row.Label = "Held " + e.Units + " units"
		}
		if e.AmountMinor != nil {
			row.Amount = money.Format(*e.AmountMinor, cc)
			row.AmountInput = plainAmount(*e.AmountMinor, cc)
		}
		p.Events = append(p.Events, row)
	}
	divs, err := a.DB.Query(`SELECT date, description, amount_minor FROM transactions
		WHERE account_id = ? AND instrument_id = ? AND kind = 'dividend' AND deleted_at IS NULL ORDER BY date DESC`, acc.ID, in.ID)
	if err != nil {
		return err
	}
	defer divs.Close()
	for divs.Next() {
		var row holdingEventRow
		var amount int64
		if err := divs.Scan(&row.Date, &row.Label, &amount); err != nil {
			return err
		}
		row.Amount = money.Format(amount, cc)
		p.Dividends = append(p.Dividends, row)
	}
	if err := divs.Err(); err != nil {
		return err
	}
	return a.Render.Render(w, "savings_holding", struct {
		*viewBase
		*holdingPage
	}{base, p})
}

func (a *App) apiHoldingEventUpdate(w http.ResponseWriter, r *http.Request) error {
	var in holdings.EventInput
	if err := decodeBody(r, &in); err != nil {
		return err
	}
	if err := a.Holdings.UpdateEvent(r.PathValue("id"), r.PathValue("eid"), in); err != nil {
		return err
	}
	writeJSON(w, map[string]any{"ok": true})
	return nil
}

func (a *App) apiHoldingEventDelete(w http.ResponseWriter, r *http.Request) error {
	if err := a.Holdings.DeleteEvent(r.PathValue("id"), r.PathValue("eid")); err != nil {
		return err
	}
	writeJSON(w, map[string]any{"ok": true})
	return nil
}

func countOf(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// plainAmount is an amount as a form field shows it to edit: "1250.00".
func plainAmount(minor int64, cc string) string {
	e := money.Exponent(cc)
	if e == 0 {
		return strconv.FormatInt(minor, 10)
	}
	r := new(big.Rat).SetFrac(big.NewInt(minor), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(e)), nil))
	return r.FloatString(e)
}

// apiDividendLink links a dividend to an investment by name, or unlinks it
// with a blank name.
func (a *App) apiDividendLink(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeBody(r, &in); err != nil {
		return err
	}
	if err := a.Holdings.LinkDividend(r.PathValue("id"), in.Name); err != nil {
		return err
	}
	writeJSON(w, map[string]any{"ok": true})
	return nil
}

type instrumentItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (a *App) instruments() []instrumentItem {
	out := []instrumentItem{}
	rows, err := a.DB.Query(`SELECT id, name FROM instruments WHERE ` + holdings.InUse + ` ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var it instrumentItem
		if rows.Scan(&it.ID, &it.Name) == nil {
			out = append(out, it)
		}
	}
	return out
}

// instrumentNames are the investments known, offered when linking a
// dividend.
func (a *App) instrumentNames() []string {
	out := []string{}
	for _, it := range a.instruments() {
		out = append(out, it.Name)
	}
	return out
}

func (a *App) apiInstruments(w http.ResponseWriter, _ *http.Request) error {
	writeJSON(w, map[string]any{"items": a.instruments()})
	return nil
}

// yieldText is dividends as a share of base, as a percentage to 0.1.
func yieldText(dividends, base int64) string {
	return strconv.FormatFloat(math.Round(float64(dividends)*1000/float64(base))/10, 'f', 1, 64) + "%"
}
