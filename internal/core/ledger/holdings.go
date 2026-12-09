package ledger

import (
	"context"
	"database/sql"
	"math/big"
	"sort"
	"strings"

	"github.com/ejagombar/Glowworm/internal/money"
)

// Holdings are the investments inside an account (shares, funds, ETFs):
// how many of each it holds, at what cost, and what they're worth.
//
// An account's holding of an investment is worked out from its events in
// date order. A buy or sell adds or takes away quantity; a recorded holding
// (set by hand or read from a statement) says what it held at the end of
// that day, as a valuation does for a balance, so trades on or before its
// day don't count past it. Cost is average cost: a sell takes its share of
// the cost with it. A holding recorded without a cost keeps the cost as it
// was (a split changes the quantity, not what was paid), or leaves it
// unknown when there was none.
//
// An investment's price on a day is the latest recorded on or before it,
// by hand or from a statement, else the latest trade's; a recorded price
// wins over a trade's on the same day. Prices are per unit in the
// account's currency; one in another currency doesn't value the holding.

// quantityScale is how many of a stored quantity make one unit.
const quantityScale = 100_000_000

// Units is a stored quantity in whole units, for showing and querying.
func Units(q int64) float64 { return float64(q) / quantityScale }

// Instrument is an investment.
type Instrument struct {
	ID, Name, ISIN, Ticker string
}

// InstrumentNames are every investment's name, sorted.
func (b *Book) InstrumentNames() []string {
	out := make([]string, 0, len(b.instruments))
	for _, in := range b.instruments {
		out = append(out, in.Name)
	}
	sort.Strings(out)
	return out
}

// Holding is an account's holding of one investment on a day.
type Holding struct {
	Instrument *Instrument
	Quantity   int64 // hundred-millionths of a unit
	Cost       int64
	CostKnown  bool
	Dividends  int64 // paid by it into the account, up to the day
	Price      string
	PriceDate  string
	PriceFrom  string // manual, import or trade
	Value      int64
	Valued     bool
	Since      string // the first event
}

// Gain is what the holding is worth beyond what it cost, and whether that's
// known.
func (h Holding) Gain() (int64, bool) {
	if !h.CostKnown || !h.Valued {
		return 0, false
	}
	return h.Value - h.Cost, true
}

type holdingEvent struct {
	date, typ string
	quantity  int64
	amount    sql.NullInt64
	price     string
}

type pricePoint struct {
	date, price, currency, from string
}

type dividend struct {
	date   string
	amount int64
}

func (b *Book) loadHoldings(ctx context.Context, q Querier) error {
	b.instruments = map[string]*Instrument{}
	b.prices = map[string][]pricePoint{}
	rows, err := q.QueryContext(ctx, `SELECT id, name, isin, ticker FROM instruments`)
	if err != nil {
		return err
	}
	for rows.Next() {
		in := &Instrument{}
		if err := rows.Scan(&in.ID, &in.Name, &in.ISIN, &in.Ticker); err != nil {
			rows.Close()
			return err
		}
		b.instruments[in.ID] = in
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, err = q.QueryContext(ctx, `SELECT account_id, instrument_id, date, type, quantity, amount_minor, price
		FROM holding_events WHERE deleted_at IS NULL ORDER BY date, created_at`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var acc, inst string
		var e holdingEvent
		if err := rows.Scan(&acc, &inst, &e.date, &e.typ, &e.quantity, &e.amount, &e.price); err != nil {
			rows.Close()
			return err
		}
		a := b.byID[acc]
		if a == nil || b.instruments[inst] == nil || !validDay(e.date) {
			continue
		}
		if a.events == nil {
			a.events = map[string][]holdingEvent{}
		}
		a.events[inst] = append(a.events[inst], e)
		if e.typ != "holding" {
			if p := tradePrice(e, a.Currency); p != "" {
				b.prices[inst] = append(b.prices[inst], pricePoint{e.date, p, a.Currency, "trade"})
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// Recorded prices go after trades' so, sorted stably by date, they
	// win on the same day; the latest recorded wins among them.
	rows, err = q.QueryContext(ctx, `SELECT instrument_id, date, price, currency, source FROM instrument_prices
		WHERE deleted_at IS NULL ORDER BY date, created_at`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var inst string
		var p pricePoint
		if err := rows.Scan(&inst, &p.date, &p.price, &p.currency, &p.from); err != nil {
			rows.Close()
			return err
		}
		if validDay(p.date) {
			b.prices[inst] = append(b.prices[inst], p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, ps := range b.prices {
		sort.SliceStable(ps, func(i, j int) bool { return ps[i].date < ps[j].date })
	}

	rows, err = q.QueryContext(ctx, `SELECT account_id, instrument_id, date, amount_minor FROM transactions
		WHERE deleted_at IS NULL AND instrument_id IS NOT NULL AND kind = 'dividend' AND type IN ('return', 'income')
		ORDER BY date`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var acc, inst string
		var d dividend
		if err := rows.Scan(&acc, &inst, &d.date, &d.amount); err != nil {
			return err
		}
		if a := b.byID[acc]; a != nil {
			if a.dividends == nil {
				a.dividends = map[string][]dividend{}
			}
			a.dividends[inst] = append(a.dividends[inst], d)
		}
	}
	return rows.Err()
}

// tradePrice is a trade's price per unit in the account's currency: as
// written, else its amount over its quantity; "" when neither reads.
func tradePrice(e holdingEvent, currency string) string {
	if r, ok := new(big.Rat).SetString(strings.ReplaceAll(strings.TrimSpace(e.price), ",", "")); ok && r.Sign() > 0 {
		return r.FloatString(8)
	}
	if !e.amount.Valid || e.quantity <= 0 || e.amount.Int64 == 0 {
		return ""
	}
	r := new(big.Rat).SetFrac64(abs64(e.amount.Int64)*quantityScale, e.quantity)
	r.Quo(r, new(big.Rat).SetInt(minorPerUnit(currency)))
	return r.FloatString(8)
}

// minorPerUnit is how many minor units make one of currency (100 for GBP).
func minorPerUnit(currency string) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(money.Exponent(currency))), nil)
}

// Instrument returns the investment with id, or nil.
func (b *Book) Instrument(id string) *Instrument { return b.instruments[id] }

// Holdings are what the account held at the end of date, investments it
// held none of left out, by name.
func (b *Book) Holdings(a *Account, date string) []Holding {
	var out []Holding
	for inst := range a.events {
		if h := b.holdingOn(a, inst, date); h.Quantity > 0 {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Instrument.Name) < strings.ToLower(out[j].Instrument.Name)
	})
	return out
}

// holdingOn is what the account held of an investment at the end of date:
// a Quantity of 0 when none.
func (b *Book) holdingOn(a *Account, inst, date string) Holding {
	events := a.events[inst]
	h := Holding{Instrument: b.instruments[inst]}
	// Trades on a recorded holding's day are in it already.
	recorded := map[string]bool{}
	for _, e := range events {
		if e.typ == "holding" {
			recorded[e.date] = true
		}
	}
	ordered := append([]holdingEvent(nil), events...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].date != ordered[j].date {
			return ordered[i].date < ordered[j].date
		}
		return ordered[i].typ != "holding" && ordered[j].typ == "holding"
	})
	for _, e := range ordered {
		if e.date > date {
			break
		}
		if h.Since == "" {
			h.Since = e.date
		}
		switch e.typ {
		case "holding":
			switch {
			case e.amount.Valid:
				h.Cost, h.CostKnown = e.amount.Int64, true
			case h.Quantity <= 0:
				h.Cost, h.CostKnown = 0, false
			}
			h.Quantity = e.quantity
		case "buy":
			if recorded[e.date] {
				continue
			}
			if h.Quantity <= 0 && !h.CostKnown {
				h.CostKnown = true
			}
			h.Quantity += e.quantity
			h.Cost += abs64(e.amount.Int64)
		case "sell":
			if recorded[e.date] {
				continue
			}
			if h.Quantity > 0 {
				h.Cost -= new(big.Int).Div(new(big.Int).Mul(big.NewInt(h.Cost), big.NewInt(min(e.quantity, h.Quantity))), big.NewInt(h.Quantity)).Int64()
			}
			h.Quantity -= e.quantity
		}
		if h.Quantity <= 0 {
			h.Quantity, h.Cost = 0, 0
		}
	}
	if h.Quantity <= 0 {
		h.Quantity = 0
		return h
	}
	for _, d := range a.dividends[inst] {
		if d.date <= date {
			h.Dividends += d.amount
		}
	}
	if p, ok := b.priceOn(inst, date, a.Currency); ok {
		h.Price, h.PriceDate, h.PriceFrom = p.price, p.date, p.from
		h.Value, h.Valued = value(h.Quantity, p.price, a.Currency)
	}
	return h
}

// priceOn is an investment's latest price in currency on or before date.
func (b *Book) priceOn(inst, date, currency string) (pricePoint, bool) {
	ps := b.prices[inst]
	for i := len(ps) - 1; i >= 0; i-- {
		if ps[i].date <= date && ps[i].currency == currency {
			return ps[i], true
		}
	}
	return pricePoint{}, false
}

// value is quantity units at price, in currency's minor units.
func value(quantity int64, price, currency string) (int64, bool) {
	p, ok := new(big.Rat).SetString(price)
	if !ok {
		return 0, false
	}
	v := new(big.Rat).SetFrac64(quantity, quantityScale)
	v.Mul(v, p).Mul(v, new(big.Rat).SetInt(minorPerUnit(currency)))
	// Round half away from zero.
	n, d := v.Num(), v.Denom()
	q, r := new(big.Int).QuoRem(n, d, new(big.Int))
	if new(big.Int).Mul(new(big.Int).Abs(r), big.NewInt(2)).Cmp(d) >= 0 {
		q.Add(q, big.NewInt(int64(n.Sign())))
	}
	return q.Int64(), true
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
