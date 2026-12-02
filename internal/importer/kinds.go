package importer

import "strings"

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
	KindSkip       = "skip" // not money in or out: left out of the import
)

// Kinds are the kinds a mapping may give a type value, in the order the
// import page offers them.
var Kinds = []string{KindNone, KindDeposit, KindWithdrawal, KindDividend, KindInterest, KindFee, KindSkip}

// ValidKind reports whether k is one of Kinds.
func ValidKind(k string) bool {
	for _, v := range Kinds {
		if v == k {
			return true
		}
	}
	return false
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
	{[]string{"buy", "bought", "sell", "sold", "trade", "split", "conversion"}, KindSkip},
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
