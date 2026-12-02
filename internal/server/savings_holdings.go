package server

import (
	"net/http"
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
	Name      string // the account's
	Symbol    string
	Rows      []holdingRow
	Total     string
	TotalGain *valDiff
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
	if len(v.Rows) > 1 && allValued {
		v.Total = money.Format(total, cc)
		if allGain {
			v.TotalGain = &valDiff{Text: money.FormatSigned(totalGain, cc), Class: signClass(totalGain)}
		}
	}
	return v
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
	id, err := a.Holdings.RecordPrice(r.PathValue("id"), r.PathValue("iid"), in)
	if err != nil {
		return err
	}
	writeJSON(w, map[string]any{"id": id})
	return nil
}
