package importer

import (
	"fmt"
	"strconv"
	"strings"
)

// What a row of a statement is, from its activity type (Mapping.Kinds). A
// savings or investment account's statement lists money paid in and taken
// out alongside what the account earned (dividends, interest) and what it
// cost (fees), and moves inside it (buying and selling, splits) that leave
// its value as it was.
const (
	KindNone       = ""           // ordinary: spending or income by the amount's sign
	KindDeposit    = "deposit"    // money paid in from another account: a transfer in
	KindWithdrawal = "withdrawal" // money taken out to another account: a transfer out
	KindDividend   = "dividend"
	KindInterest   = "interest"
	KindFee        = "fee"
	// KindTrade is buying or selling an investment: which comes from the
	// side column, the type's own words or the amount's sign, and the row
	// becomes KindBuy or KindSell. Without a quantity it's left out.
	KindTrade = "trade"
	KindBuy   = "buy"
	KindSell  = "sell"
	KindSkip  = "skip" // not money in or out: left out of the import
)

// Kinds are the kinds a mapping may give a type value, in the order the
// import page offers them.
var Kinds = []string{KindNone, KindDeposit, KindWithdrawal, KindDividend, KindInterest, KindFee, KindTrade, KindSkip}

// ValidKind reports whether a mapping may give a type value the kind k:
// one of Kinds, or buy or sell outright.
func ValidKind(k string) bool {
	for _, v := range Kinds {
		if v == k {
			return true
		}
	}
	return k == KindBuy || k == KindSell
}

// IsTrade reports whether a row's kind is a buy or a sell.
func IsTrade(k string) bool { return k == KindBuy || k == KindSell }

// tradeSide is the side a value names: "BUY", "Market buy" and "Bought"
// are buys; "" when it names neither.
func tradeSide(v string) string {
	for _, w := range strings.FieldsFunc(strings.ToLower(v), func(r rune) bool { return r < 'a' || r > 'z' }) {
		switch w {
		case "buy", "bought", "purchase":
			return KindBuy
		case "sell", "sold", "sale":
			return KindSell
		}
	}
	return ""
}

// KindOf is what the type value v means under the mapping: what Kinds says
// for it or, for a value it doesn't list (a new type in a later
// statement), GuessKind's guess.
func (m *Mapping) KindOf(v string) string {
	v = strings.TrimSpace(v)
	if k, ok := m.Kinds[v]; ok && ValidKind(k) {
		return k
	}
	return GuessKind(v)
}

// kindWords are words in an activity type that say what it is, checked in
// order; the first found wins. Words are matched whole, after splitting on
// anything but letters, so "TOP_UP" is "top up".
var kindWords = []struct {
	words []string
	kind  string
}{
	{[]string{"dividend", "dividends", "distribution", "div"}, KindDividend},
	{[]string{"interest"}, KindInterest},
	{[]string{"fee", "fees", "commission"}, KindFee},
	// Only words a current account's statement wouldn't use: a guess also
	// applies, unseen, to types that first turn up in a later statement.
	{[]string{"buy", "bought", "sell", "sold", "trade"}, KindTrade},
	{[]string{"split", "conversion"}, KindSkip},
	{[]string{"withdrawal", "withdraw", "withdrawn"}, KindWithdrawal},
	{[]string{"top up", "topup", "deposit", "contribution"}, KindDeposit},
}

// GuessKind guesses what an activity type means from its words ("DIVIDEND",
// "INTEREST_FROM_CASH", "TOP_UP"), or KindNone when they don't say.
func GuessKind(v string) string {
	words := strings.FieldsFunc(strings.ToLower(v), func(r rune) bool { return r < 'a' || r > 'z' })
	if len(words) == 0 {
		return KindNone
	}
	text := " " + strings.Join(words, " ") + " "
	// A broker's type for a trade, alone; "Standing order" isn't one.
	if text == " order " {
		return KindTrade
	}
	for _, kw := range kindWords {
		for _, w := range kw.words {
			if strings.Contains(text, " "+w+" ") {
				return kw.kind
			}
		}
	}
	return KindNone
}

// GuessKinds guesses a kind for each value; values with no guess are left
// out.
func GuessKinds(values []string) map[string]string {
	out := map[string]string{}
	for _, v := range values {
		if k := GuessKind(v); k != KindNone {
			out[v] = k
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// QuantityScale is how many of a stored quantity make one unit: quantities
// are kept in hundred-millionths, enough for fractional shares.
const QuantityScale = 100_000_000

// ParseQuantity reads a number of units ("12", "0.25000000", "1,200.5")
// into hundred-millionths. A sign is kept.
func ParseQuantity(s string) (int64, error) {
	v := strings.ReplaceAll(strings.TrimSpace(s), ",", "")
	neg := strings.HasPrefix(v, "-")
	v = strings.TrimLeft(v, "+-")
	whole, frac, _ := strings.Cut(v, ".")
	if whole == "" && frac == "" || strings.Trim(whole+frac, "0123456789") != "" || len(whole) > 10 {
		return 0, fmt.Errorf("couldn't read the quantity %q", s)
	}
	if len(frac) > 8 {
		frac = frac[:8]
	}
	frac += strings.Repeat("0", 8-len(frac))
	n, err := strconv.ParseInt(whole+frac, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("couldn't read the quantity %q", s)
	}
	if neg {
		n = -n
	}
	return n, nil
}

// FormatQuantity writes a stored quantity as units, without trailing
// zeros: 1250000000 is "12.5".
func FormatQuantity(q int64) string {
	sign := ""
	if q < 0 {
		sign, q = "-", -q
	}
	s := fmt.Sprintf("%d.%08d", q/QuantityScale, q%QuantityScale)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return sign + s
}

// IsHoldingRole is whether a column role says which investment a row is
// for, or a trade's details.
func IsHoldingRole(role string) bool {
	switch role {
	case RoleISIN, RoleTicker, RoleQuantity, RolePrice, RoleSide:
		return true
	}
	return false
}

// IsReturn is whether a kind is a dividend, interest or a fee: a return
// on the account rather than spending, income or a transfer.
func IsReturn(kind string) bool {
	return kind == KindDividend || kind == KindInterest || kind == KindFee
}
