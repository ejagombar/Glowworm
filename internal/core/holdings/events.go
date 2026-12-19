package holdings

import (
	"database/sql"
	"fmt"
	"math/big"
	"strings"

	"github.com/ejagombar/Glowworm/internal/core"
	"github.com/ejagombar/Glowworm/internal/core/audit"
	"github.com/ejagombar/Glowworm/internal/importer"
	"github.com/ejagombar/Glowworm/internal/money"
	"github.com/ejagombar/Glowworm/internal/util"
)

// Event is one of an account's buys, sells or recorded holdings of an
// investment.
type Event struct {
	ID       string `json:"id"`
	Date     string `json:"date"`
	Type     string `json:"type"` // buy, sell or holding
	Quantity int64  `json:"quantity"`
	Units    string `json:"units"`
	// AmountMinor is what a buy cost or a sell raised (positive), or a
	// recorded holding's cost; nil when a holding was recorded without one.
	AmountMinor *int64 `json:"amount_minor,omitempty"`
	Price       string `json:"price,omitempty"`
	Source      string `json:"source"` // manual or import
}

// Events are an account's live events for an investment, newest first.
func (s *Service) Events(accountID, instrumentID string) ([]Event, error) {
	rows, err := s.DB.Query(`SELECT id, date, type, quantity, amount_minor, price, source FROM holding_events
		WHERE account_id = ? AND instrument_id = ? AND deleted_at IS NULL ORDER BY date DESC, created_at DESC`,
		accountID, instrumentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var amount sql.NullInt64
		if err := rows.Scan(&e.ID, &e.Date, &e.Type, &e.Quantity, &amount, &e.Price, &e.Source); err != nil {
			return nil, err
		}
		if amount.Valid {
			e.AmountMinor = &amount.Int64
		}
		e.Units = importer.FormatQuantity(e.Quantity)
		out = append(out, e)
	}
	return out, rows.Err()
}

// EventInput is an edit to an event, as written: Quantity in units
// ("12.5"), Amount in the account's currency ("1,250.00"; required for a
// buy or sell, optional for a holding), Price per unit (optional; worked
// out from the amount when blank).
type EventInput struct {
	Date     string `json:"date"`
	Type     string `json:"type"`
	Quantity string `json:"quantity"`
	Amount   string `json:"amount"`
	Price    string `json:"price"`
}

// eventFields are an event's fields an edit changes, as logged.
type eventFields struct {
	Date        string `json:"date"`
	Type        string `json:"type"`
	Quantity    int64  `json:"quantity"`
	AmountMinor *int64 `json:"amount_minor"`
	Price       string `json:"price"`
}

func (s *Service) loadEvent(tx *sql.Tx, accountID, id string) (eventFields, string, error) {
	var f eventFields
	var instID string
	var amount sql.NullInt64
	err := tx.QueryRow(`SELECT date, type, quantity, amount_minor, price, instrument_id FROM holding_events
		WHERE id = ? AND account_id = ? AND deleted_at IS NULL`, id, accountID).
		Scan(&f.Date, &f.Type, &f.Quantity, &amount, &f.Price, &instID)
	if err == sql.ErrNoRows {
		return f, "", &ValidationError{Message: "That entry no longer exists"}
	}
	if amount.Valid {
		f.AmountMinor = &amount.Int64
	}
	return f, instID, err
}

// UpdateEvent edits a buy, sell or recorded holding, logged so it can be
// undone. A buy can become a sell and back; a holding stays a holding.
// An imported trade keeps what it's recognised by, so importing the same
// statement again doesn't bring the original back.
func (s *Service) UpdateEvent(accountID, id string, in EventInput) error {
	acc, err := s.account(accountID)
	if err != nil {
		return err
	}
	err = s.DB.WithTx(func(tx *sql.Tx) error {
		before, instID, err := s.loadEvent(tx, accountID, id)
		if err != nil {
			return err
		}
		after, err := parseEvent(before, in, acc.currency)
		if err != nil {
			return err
		}
		if after.Date == before.Date && after.Type == before.Type && after.Quantity == before.Quantity &&
			eqAmount(after.AmountMinor, before.AmountMinor) && after.Price == before.Price {
			return nil
		}
		if _, err := tx.Exec(`UPDATE holding_events SET date = ?, type = ?, quantity = ?, amount_minor = ?, price = ?, updated_at = ?
			WHERE id = ?`, after.Date, after.Type, after.Quantity, after.AmountMinor, after.Price, util.NowStr(), id); err != nil {
			return err
		}
		var name string
		_ = tx.QueryRow(`SELECT name FROM instruments WHERE id = ?`, instID).Scan(&name)
		_, err = s.Audit.Write(tx, audit.Input{
			Actor: core.ActorUser, Action: "holding_event.edited",
			EntityType: "holding_event", EntityID: id,
			Title:  "Edited " + eventNoun(after.Type),
			Sub:    fmt.Sprintf("%s · %s", name, acc.name),
			Diff:   eventDiff(before, after, acc.currency),
			Before: before, After: after,
			Revert: map[string]any{"holding_event_id": id},
		})
		return err
	})
	if err == nil && s.AfterChange != nil {
		s.AfterChange()
	}
	return err
}

// DeleteEvent removes a buy, sell or recorded holding, logged so it can be
// undone.
func (s *Service) DeleteEvent(accountID, id string) error {
	acc, err := s.account(accountID)
	if err != nil {
		return err
	}
	err = s.DB.WithTx(func(tx *sql.Tx) error {
		before, instID, err := s.loadEvent(tx, accountID, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE holding_events SET deleted_at = ? WHERE id = ?`, util.NowStr(), id); err != nil {
			return err
		}
		var name string
		_ = tx.QueryRow(`SELECT name FROM instruments WHERE id = ?`, instID).Scan(&name)
		_, err = s.Audit.Write(tx, audit.Input{
			Actor: core.ActorUser, Action: "holding_event.deleted",
			EntityType: "holding_event", EntityID: id,
			Title:  "Deleted " + eventNoun(before.Type),
			Sub:    fmt.Sprintf("%s · %s · %s", name, acc.name, before.Date),
			Diff:   []audit.DiffLine{audit.Del(eventLine(before, acc.currency))},
			Before: before,
			Revert: map[string]any{"holding_event_id": id},
		})
		return err
	})
	if err == nil && s.AfterChange != nil {
		s.AfterChange()
	}
	return err
}

func parseEvent(cur eventFields, in EventInput, currency string) (eventFields, error) {
	f := cur
	if in.Date != "" {
		if !validDay(in.Date) {
			return f, &ValidationError{Message: "The date must be YYYY-MM-DD"}
		}
		f.Date = in.Date
	}
	if in.Type != "" {
		trade := func(t string) bool { return t == importer.KindBuy || t == importer.KindSell }
		switch {
		case in.Type == cur.Type:
		case trade(in.Type) && trade(cur.Type):
			f.Type = in.Type
		default:
			return f, &ValidationError{Message: "A buy can become a sell, but a recorded holding stays one"}
		}
	}
	q, err := importer.ParseQuantity(in.Quantity)
	if err != nil || q < 0 || (q == 0 && f.Type != "holding") {
		return f, &ValidationError{Message: "Enter the number of units, e.g. 12.5"}
	}
	f.Quantity = q
	amount := strings.ReplaceAll(strings.TrimLeft(strings.TrimSpace(in.Amount), "£$€"), ",", "")
	switch {
	case amount == "" && f.Type == "holding":
		f.AmountMinor = nil
	case amount == "":
		return f, &ValidationError{Message: "Enter what it came to in all, e.g. 990.00"}
	default:
		n, err := money.Parse(amount, currency)
		if err != nil || n < 0 || (n == 0 && f.Type != "holding") {
			return f, &ValidationError{Message: "Enter what it came to in all, e.g. 990.00"}
		}
		f.AmountMinor = &n
	}
	f.Price = ""
	if p := strings.ReplaceAll(strings.TrimLeft(strings.TrimSpace(in.Price), "£$€"), ",", ""); p != "" {
		r, ok := new(big.Rat).SetString(p)
		if !ok || r.Sign() <= 0 {
			return f, &ValidationError{Message: "Enter the price of one unit, e.g. 4.56, or leave it blank"}
		}
		f.Price = strings.TrimRight(strings.TrimRight(r.FloatString(8), "0"), ".")
	}
	return f, nil
}

func eqAmount(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func eventNoun(typ string) string {
	switch typ {
	case importer.KindBuy:
		return "a buy"
	case importer.KindSell:
		return "a sell"
	}
	return "a recorded holding"
}

func eventLine(f eventFields, currency string) string {
	verb := map[string]string{importer.KindBuy: "Bought", importer.KindSell: "Sold"}[f.Type]
	if verb == "" {
		verb = "Held"
	}
	line := fmt.Sprintf("%s %s units on %s", verb, importer.FormatQuantity(f.Quantity), f.Date)
	if f.AmountMinor != nil {
		line += " · " + money.Format(*f.AmountMinor, currency)
	}
	return line
}

func eventDiff(before, after eventFields, currency string) []audit.DiffLine {
	return []audit.DiffLine{audit.Del(eventLine(before, currency)), audit.Add(eventLine(after, currency))}
}

// RestoreEventFields sets an event's fields back to fields (an edit's
// Before or After, as logged), if it still has the others; for undoing
// and redoing an edit.
func RestoreEventFields(tx *sql.Tx, id string, from, to map[string]any) (bool, error) {
	var cur eventFields
	var amount sql.NullInt64
	err := tx.QueryRow(`SELECT date, type, quantity, amount_minor, price FROM holding_events WHERE id = ? AND deleted_at IS NULL`, id).
		Scan(&cur.Date, &cur.Type, &cur.Quantity, &amount, &cur.Price)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if amount.Valid {
		cur.AmountMinor = &amount.Int64
	}
	f, t := fieldsOf(from), fieldsOf(to)
	if cur.Date != f.Date || cur.Type != f.Type || cur.Quantity != f.Quantity || !eqAmount(cur.AmountMinor, f.AmountMinor) || cur.Price != f.Price {
		return false, nil
	}
	_, err = tx.Exec(`UPDATE holding_events SET date = ?, type = ?, quantity = ?, amount_minor = ?, price = ?, updated_at = ? WHERE id = ?`,
		t.Date, t.Type, t.Quantity, t.AmountMinor, t.Price, util.NowStr(), id)
	return err == nil, err
}

func fieldsOf(m map[string]any) eventFields {
	var f eventFields
	f.Date, _ = m["date"].(string)
	f.Type, _ = m["type"].(string)
	f.Price, _ = m["price"].(string)
	if q, ok := m["quantity"].(float64); ok {
		f.Quantity = int64(q)
	}
	if a, ok := m["amount_minor"].(float64); ok {
		n := int64(a)
		f.AmountMinor = &n
	}
	return f
}
