package importer

import (
	"strconv"
	"strings"
	"testing"
)

func TestGuessKind(t *testing.T) {
	for v, want := range map[string]string{
		"DIVIDEND": KindDividend, "INTEREST_FROM_CASH": KindInterest, "TOP_UP": KindDeposit,
		"WITHDRAWAL": KindWithdrawal, "BUY": KindSkip, "SELL": KindSkip, "STOCK_SPLIT": KindSkip,
		"FEE": KindFee, "Div": KindDividend, "Contribution": KindDeposit,
		// A current account's types mean nothing in particular.
		"Card payment": KindNone, "Standing order": KindNone, "Pot transfer": KindNone,
		"Faster payment": KindNone, "Direct Debit": KindNone, "": KindNone,
	} {
		if got := GuessKind(v); got != want {
			t.Errorf("GuessKind(%q) = %q, want %q", v, got, want)
		}
	}
}

// A broker's activity export has dozens of columns: of all those that could
// be the date, amount, currency or type, the transaction's own are picked.
func TestAutoMappingPicksTheTransactionsOwnColumns(t *testing.T) {
	table, _, err := ReadCSV(testdata(t, "broker-activity.csv"))
	if err != nil {
		t.Fatal(err)
	}
	m := AutoMapping(KindCSV, table[0], table[1:])
	got := map[string][]string{}
	for _, c := range m.Columns {
		if c.Role != RoleIgnore {
			got[c.Role] = append(got[c.Role], c.Source)
		}
	}
	want := map[string]string{RoleDate: "Timestamp", RoleDesc: "Title", RoleAmount: "Total Amount in Account Currency",
		RoleCurrency: "Account Currency", RoleTypeHint: "Type"}
	for role, col := range want {
		if len(got[role]) != 1 || got[role][0] != col {
			t.Errorf("%s = %v, want %s", role, got[role], col)
		}
	}
	for _, role := range []string{RoleAmountIn, RoleAmountOut} {
		if len(got[role]) > 0 {
			t.Errorf("%s = %v alongside an amount column", role, got[role])
		}
	}
}

// The type column's kinds set each row's direction and leave out what
// isn't money in or out; a type the mapping doesn't list is guessed.
func TestParseRowsKinds(t *testing.T) {
	table, _, err := ReadCSV(testdata(t, "broker-activity.csv"))
	if err != nil {
		t.Fatal(err)
	}
	m := AutoMapping(KindCSV, table[0], table[1:])
	m.Kinds = map[string]string{"DIVIDEND": KindDividend, "TOP_UP": KindDeposit, "WITHDRAWAL": KindWithdrawal,
		"BUY": KindSkip, "INTEREST_FROM_CASH": KindInterest} // FEE left to the guess
	rows, err := ParseRows(m, table, "GBP")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		got = append(got, r.Date+" "+r.Description+" "+r.Kind+" "+strconv.FormatInt(r.AmountMinor, 10))
	}
	want := []string{
		"2026-06-20 Example Trust dividend 1234",
		"2026-06-15 Interest interest 50",
		"2026-06-01 Plan fee fee -499",
		"2026-05-28 Withdrawal withdrawal -10000",
		"2026-05-20 Top up deposit 100000",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Without kinds (a mapping saved before them) the type column means
	// nothing: every row comes in, as written.
	m.Kinds = nil
	rows, err = ParseRows(m, table, "GBP")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 6 || rows[3].Kind != "" || rows[3].AmountMinor != 499 {
		t.Errorf("without kinds: %d rows, fee row %+v", len(rows), rows[3])
	}
}
