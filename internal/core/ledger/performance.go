package ledger

import (
	"math"
	"sort"
	"time"
)

// Performance is how a savings account, or one investment in it, did over
// a window of days: what it was worth before the first and at the end of
// the last, the money put in and taken out between (PaidIn, net), and the
// return that leaves. Rate is the money-weighted return over the window
// (the rate that, earned on every pound for as long as it was in, gives
// the closing value): money paid in late counts for less of the window
// than money there from the start, so deposits don't look like returns or
// dilute them. AnnualRate is the same as a yearly rate. Neither is known
// with nothing invested, or for an investment with no price.
type Performance struct {
	Start, End       string
	Opening, Closing int64
	PaidIn           int64 // money put in less money taken out
	Dividends        int64 // an investment's linked dividends, paid out to its account
	Returns          int64
	Rate, AnnualRate float64
	RateKnown        bool
	AnnualKnown      bool
	// ValuesKnown is whether Opening and Closing are known: an investment
	// without a price on or before an end isn't valued. PaidInKnown is
	// whether PaidIn is: a holding recorded without a cost doesn't say
	// what went in. Returns needs both.
	ValuesKnown, PaidInKnown bool
}

// cashFlow is money into (negative) or out of (positive) what's measured,
// at a time in days from the window's start.
type cashFlow struct {
	at     float64
	amount float64
}

// window is from..to clamped to start..today: "" if nothing's left.
func window(from, to, start, today string) (string, string, bool) {
	if start == "" {
		return "", "", false
	}
	if from == "" || from < start {
		from = start
	}
	if to == "" || to > today {
		to = today
	}
	return from, to, from <= to
}

// AccountPerformance is a's performance on the days from..to ("" for open
// ends), clamped to its start and today. Money paid in is its deposits and
// income less withdrawals and spending; its returns are dividends,
// interest and growth, less fees.
func (b *Book) AccountPerformance(a *Account, from, to string) (Performance, bool) {
	start, end, ok := window(from, to, a.Start(), b.Today)
	if !ok {
		return Performance{}, false
	}
	// On the account's first day, what it held before is its opening balance.
	p := Performance{Start: start, End: end, Opening: a.BalanceOn(prevDay(start)), Closing: a.BalanceOn(end), ValuesKnown: true, PaidInKnown: true}
	s := dayNumber(start)
	flows := []cashFlow{{0, -float64(p.Opening)}}
	for _, d := range a.Days() {
		if d.Date < start || d.Date > end {
			continue
		}
		f := d.Flows
		net := f.Deposits - f.Withdrawals + f.Income - f.Spend
		if net != 0 {
			p.PaidIn += net
			flows = append(flows, cashFlow{float64(dayNumber(d.Date)-s) + 0.5, -float64(net)})
		}
	}
	p.Returns = p.Closing - p.Opening - p.PaidIn
	span := float64(dayNumber(end) - s + 1)
	flows = append(flows, cashFlow{span, float64(p.Closing)})
	p.Rate, p.AnnualRate, p.RateKnown, p.AnnualKnown = moneyWeighted(flows, span)
	return p, true
}

// HoldingPerformance is the performance of a's holding of an investment on
// the days from..to, clamped to its first event and today. Money paid in
// is what buys cost less what sells raised (for a recorded holding, the
// change in its cost); its dividends are paid out of it. ok is false when
// the account held none of it at any point in the window. The rate needs
// its value at both ends, so a price on or before each.
func (b *Book) HoldingPerformance(a *Account, inst, from, to string) (Performance, bool) {
	events := a.events[inst]
	if len(events) == 0 {
		return Performance{}, false
	}
	since := events[0].date
	for _, e := range events {
		if e.date < since {
			since = e.date
		}
	}
	start, end, ok := window(from, to, since, b.Today)
	if !ok {
		return Performance{}, false
	}
	p := Performance{Start: start, End: end, ValuesKnown: true, PaidInKnown: true}
	first := b.holdingOn(a, inst, prevDay(start))
	if first.Quantity > 0 {
		p.Opening, p.ValuesKnown = first.Value, first.Valued
	}
	last := b.holdingOn(a, inst, end)
	if last.Quantity > 0 {
		p.Closing = last.Value
		p.ValuesKnown = p.ValuesKnown && last.Valued
	}
	known := p.ValuesKnown
	s := dayNumber(start)
	var flows []cashFlow
	if p.Opening != 0 {
		flows = append(flows, cashFlow{0, -float64(p.Opening)})
	}
	byDate := map[string][]holdingEvent{}
	var dates []string
	for _, e := range events {
		if e.date < start || e.date > end {
			continue
		}
		if byDate[e.date] == nil {
			dates = append(dates, e.date)
		}
		byDate[e.date] = append(byDate[e.date], e)
	}
	sort.Strings(dates)
	held := first.Quantity > 0 || last.Quantity > 0
	for _, d := range dates {
		var in int64
		recorded := false
		for _, e := range byDate[d] {
			recorded = recorded || e.typ == "holding"
		}
		if recorded {
			// Trades that day are in the holding; what it cost moved by
			// what was put in.
			before, after := b.holdingOn(a, inst, prevDay(d)), b.holdingOn(a, inst, d)
			if (before.Quantity > 0 && !before.CostKnown) || (after.Quantity > 0 && !after.CostKnown) {
				known, p.PaidInKnown = false, false
			}
			in = after.Cost - before.Cost
			held = held || after.Quantity > 0
		} else {
			for _, e := range byDate[d] {
				if !e.amount.Valid {
					known, p.PaidInKnown = false, false
				}
				switch e.typ {
				case "buy":
					in += abs64(e.amount.Int64)
					held = true
				case "sell":
					in -= abs64(e.amount.Int64)
				}
			}
		}
		if in != 0 {
			p.PaidIn += in
			flows = append(flows, cashFlow{float64(dayNumber(d)-s) + 0.5, -float64(in)})
		}
	}
	if !held {
		return Performance{}, false
	}
	for _, dv := range a.dividends[inst] {
		if dv.date >= start && dv.date <= end {
			p.Dividends += dv.amount
			flows = append(flows, cashFlow{float64(dayNumber(dv.date)-s) + 0.5, float64(dv.amount)})
		}
	}
	p.Returns = p.Closing - p.Opening - p.PaidIn + p.Dividends
	if !known {
		return p, true
	}
	span := float64(dayNumber(end) - s + 1)
	flows = append(flows, cashFlow{span, float64(p.Closing)})
	p.Rate, p.AnnualRate, p.RateKnown, p.AnnualKnown = moneyWeighted(flows, span)
	return p, true
}

// moneyWeighted is the rate over span days that makes flows' value at the
// start nothing (their internal rate of return), and that rate a year.
// It's found by halving the interval it's in, so any flows with one
// answer get it; there's none without money both in and out.
func moneyWeighted(flows []cashFlow, span float64) (rate, annual float64, ok, annualOK bool) {
	var in, out float64
	for _, f := range flows {
		if f.amount < 0 {
			in -= f.amount
		} else {
			out += f.amount
		}
	}
	if in == 0 || span <= 0 {
		return 0, 0, false, false
	}
	npv := func(r float64) float64 {
		var v float64
		for _, f := range flows {
			v += f.amount * math.Pow(1+r, -f.at/span)
		}
		return v
	}
	lo, hi := -0.999999, 1000.0
	flo, fhi := npv(lo), npv(hi)
	if math.IsNaN(flo) || math.IsNaN(fhi) || (flo > 0) == (fhi > 0) {
		return 0, 0, false, false
	}
	for range 200 {
		mid := (lo + hi) / 2
		fm := npv(mid)
		if (fm > 0) == (flo > 0) {
			lo, flo = mid, fm
		} else {
			hi = mid
		}
		if hi-lo < 1e-12 {
			break
		}
	}
	rate = (lo + hi) / 2
	annual = math.Pow(1+rate, 365.25/span) - 1
	if math.IsInf(annual, 0) || math.IsNaN(annual) || annual > 1e6 {
		return rate, 0, true, false
	}
	return rate, annual, true, true
}

// InstrumentPerformance is an investment's performance in an account.
type InstrumentPerformance struct {
	Instrument *Instrument
	Performance
}

// HoldingPerformances are the performances on the days from..to of the
// investments a held at some point in them, by name.
func (b *Book) HoldingPerformances(a *Account, from, to string) []InstrumentPerformance {
	var out []InstrumentPerformance
	for inst := range a.events {
		if p, ok := b.HoldingPerformance(a, inst, from, to); ok && b.instruments[inst] != nil {
			out = append(out, InstrumentPerformance{b.instruments[inst], p})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Instrument.Name != out[j].Instrument.Name {
			return out[i].Instrument.Name < out[j].Instrument.Name
		}
		return out[i].Instrument.ID < out[j].Instrument.ID
	})
	return out
}

// DividendsBetween are the dividends an investment paid into a on the
// days from..to.
func (b *Book) DividendsBetween(a *Account, inst, from, to string) int64 {
	var n int64
	for _, d := range a.dividends[inst] {
		if d.date >= from && d.date <= to {
			n += d.amount
		}
	}
	return n
}

// YearBefore is the first day of the year (365 days) ending on date.
func YearBefore(date string) string {
	return dayString(dayNumber(date) - 364)
}

func dayString(n int) string {
	return time.Unix(int64(n)*86400, 0).UTC().Format("2006-01-02")
}
