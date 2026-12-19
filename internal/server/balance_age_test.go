package server

import (
	"testing"

	"github.com/ejagombar/Glowworm/internal/core/ledger"
)

func TestBalanceAge(t *testing.T) {
	for _, c := range []struct {
		st   ledger.Status
		want string
	}{
		{ledger.Status{DaysSince: -1, Due: true}, "No balance yet"},
		{ledger.Status{DaysSince: 0}, "Updated today"},
		{ledger.Status{DaysSince: 1, Opened: true}, "Opened yesterday"},
		{ledger.Status{DaysSince: 12, Opened: true}, "Opened 12 days ago"},
		{ledger.Status{DaysSince: 90}, "Updated 3 months ago"},
		{ledger.Status{DaysSince: 30, Opened: true, Due: true}, "Balance 30 days out of date"},
		{ledger.Status{DaysSince: 1, Due: true}, "Balance 1 day out of date"},
		{ledger.Status{DaysSince: 400, Due: true}, "Balance 13 months out of date"},
		{ledger.Status{DaysSince: 800, Due: true}, "Balance 2 years out of date"},
	} {
		if got := balanceAge(c.st); got != c.want {
			t.Errorf("balanceAge(%+v) = %q, want %q", c.st, got, c.want)
		}
	}
}
