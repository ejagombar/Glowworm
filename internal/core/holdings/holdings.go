// Package holdings records the investments inside savings accounts: which
// investments there are, how much of each an account holds (by hand, or
// from imported trades) and their prices (by hand). The ledger works out
// quantities, costs and values from these (ledger.Book.Holdings).
package holdings

import (
	"database/sql"
	"fmt"
	"math/big"
	"strings"

	"github.com/ejagombar/Glowworm/internal/clock"
	"github.com/ejagombar/Glowworm/internal/core"
	"github.com/ejagombar/Glowworm/internal/core/audit"
	"github.com/ejagombar/Glowworm/internal/importer"
	"github.com/ejagombar/Glowworm/internal/money"
	"github.com/ejagombar/Glowworm/internal/store"
	"github.com/ejagombar/Glowworm/internal/store/repos"
	"github.com/ejagombar/Glowworm/internal/util"
)

type Service struct {
	DB          *store.DB
	Audit       *audit.Writer
	Clock       *clock.Clock
	AfterChange func()
}

type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }

// Ident is what identifies an investment in a statement or form.
type Ident struct {
	Name   string `json:"name"`
	ISIN   string `json:"isin,omitempty"`
	Ticker string `json:"ticker,omitempty"`
}

func (id Ident) clean() Ident {
	return Ident{Name: strings.TrimSpace(id.Name), ISIN: strings.ToUpper(strings.TrimSpace(id.ISIN)),
		Ticker: strings.TrimSpace(id.Ticker)}
}

// FindOrCreate is the investment id names: the one with its ISIN, else its
// ticker, else its name (ignoring case), filling in the identifiers it
// lacked; or a new one. ok is false when id names nothing.
func FindOrCreate(tx *sql.Tx, id Ident) (instID string, ok bool, err error) {
	id = id.clean()
	if id.Name == "" && id.ISIN == "" && id.Ticker == "" {
		return "", false, nil
	}
	var curISIN, curTicker string
	find := func(where string, key string) bool {
		if key == "" {
			return false
		}
		// An ISIN that differs means a different investment, whatever
		// its ticker or name.
		return tx.QueryRow(`SELECT id, isin, ticker FROM instruments WHERE `+where+`
			AND (? = '' OR isin = '' OR isin = ?) ORDER BY created_at LIMIT 1`, key, id.ISIN, id.ISIN).
			Scan(&instID, &curISIN, &curTicker) == nil
	}
	switch {
	case find(`isin = ?`, id.ISIN):
	case find(`ticker = ? COLLATE NOCASE`, id.Ticker):
	case find(`name = ? COLLATE NOCASE`, id.Name):
	default:
		instID = util.NewID()
		name := id.Name
		if name == "" {
			name = firstNonEmpty(id.Ticker, id.ISIN)
		}
		now := util.NowStr()
		_, err := tx.Exec(`INSERT INTO instruments (id, name, isin, ticker, created_at, updated_at) VALUES (?,?,?,?,?,?)`,
			instID, name, id.ISIN, id.Ticker, now, now)
		return instID, err == nil, err
	}
	if (curISIN == "" && id.ISIN != "") || (curTicker == "" && id.Ticker != "") {
		_, err = tx.Exec(`UPDATE instruments SET isin = CASE WHEN isin = '' THEN ? ELSE isin END,
			ticker = CASE WHEN ticker = '' THEN ? ELSE ticker END, updated_at = ? WHERE id = ?`,
			id.ISIN, id.Ticker, util.NowStr(), instID)
	}
	return instID, err == nil, err
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Trade is an imported buy or sell.
type Trade struct {
	AccountID, InstrumentID, Date, Side string // Side: importer.KindBuy or KindSell
	Quantity                            int64
	AmountMinor                         int64 // what the account paid or got, either sign
	Price, ImportBatchID                string
}

// TradeHash is what a trade is recognised by when imported again.
func TradeHash(t Trade) string {
	return repos.DedupeHash(t.InstrumentID+"|"+t.Side, t.Date, t.Quantity, fmt.Sprint(abs(t.AmountMinor)))
}

// InsertTrade records an imported trade, unless the account has it
// already from another import; inserted says which. Two alike in one
// statement (two regular buys on a day) are both kept, as transactions are.
func InsertTrade(tx *sql.Tx, t Trade) (inserted bool, err error) {
	// Not the account: the check is within it, and a moved import's trades
	// keep their hash.
	hash := TradeHash(t)
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM holding_events WHERE account_id = ? AND dedupe_hash = ? AND deleted_at IS NULL
		AND (import_batch_id IS NULL OR import_batch_id <> ?)`,
		t.AccountID, hash, t.ImportBatchID).Scan(&n); err != nil || n > 0 {
		return false, err
	}
	now := util.NowStr()
	_, err = tx.Exec(`INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity, amount_minor, price,
		source, import_batch_id, dedupe_hash, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,'import',?,?,?,?)`,
		util.NewID(), t.AccountID, t.InstrumentID, t.Date, t.Side, t.Quantity, abs(t.AmountMinor), strings.TrimSpace(t.Price),
		t.ImportBatchID, hash, now, now)
	return err == nil, err
}

// HoldingInput records how much of an investment an account held at the
// end of a day. Quantity is units as written ("12.5"); Cost, optional, is
// what it cost in all, in the account's currency ("" keeps the cost as
// it was).
type HoldingInput struct {
	InstrumentID string `json:"instrument_id,omitempty"`
	Ident
	Date     string `json:"date"`
	Quantity string `json:"quantity"`
	Cost     string `json:"cost"`
	// Value is what the holding was worth that day, optional; given, it
	// sets the investment's price that day: Value divided by the units.
	Value string `json:"value"`
}

// RecordHolding records a holding set by hand, logged so it can be undone.
func (s *Service) RecordHolding(accountID string, in HoldingInput) (string, error) {
	acc, err := s.account(accountID)
	if err != nil {
		return "", err
	}
	if in.Date == "" {
		in.Date = s.Clock.Today()
	}
	if !validDay(in.Date) {
		return "", &ValidationError{Message: "The date must be YYYY-MM-DD"}
	}
	q, err := importer.ParseQuantity(in.Quantity)
	if err != nil || q < 0 {
		return "", &ValidationError{Message: "Enter how many units are held, e.g. 12.5"}
	}
	var cost any
	if c := strings.TrimSpace(in.Cost); c != "" {
		n, err := money.Parse(strings.TrimLeft(c, "£$€"), acc.currency)
		if err != nil || n < 0 {
			return "", &ValidationError{Message: "Enter what it cost in all, e.g. 1250.00, or leave it blank"}
		}
		cost = n
	}
	price := ""
	if strings.TrimSpace(in.Value) != "" {
		if price, err = PriceOfValue(in.Value, q, acc.currency); err != nil {
			return "", err
		}
	}
	var id string
	err = s.DB.WithTx(func(tx *sql.Tx) error {
		instID := in.InstrumentID
		name := ""
		if instID != "" {
			if err := tx.QueryRow(`SELECT name FROM instruments WHERE id = ?`, instID).Scan(&name); err != nil {
				return &ValidationError{Message: "That investment no longer exists"}
			}
		} else {
			var ok bool
			if instID, ok, err = FindOrCreate(tx, in.Ident); err != nil {
				return err
			} else if !ok {
				return &ValidationError{Message: "Name the investment"}
			}
			_ = tx.QueryRow(`SELECT name FROM instruments WHERE id = ?`, instID).Scan(&name)
		}
		id = util.NewID()
		now := util.NowStr()
		if _, err := tx.Exec(`INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity, amount_minor,
			source, created_at, updated_at) VALUES (?,?,?,?,'holding',?,?,'manual',?,?)`,
			id, accountID, instID, in.Date, q, cost, now, now); err != nil {
			return err
		}
		line := importer.FormatQuantity(q) + " of " + name
		if cost != nil {
			line += " · cost " + money.Format(cost.(int64), acc.currency)
		}
		_, err := s.Audit.Write(tx, audit.Input{
			Actor: core.ActorUser, Action: "holding.recorded",
			EntityType: "holding", EntityID: id,
			Title:  "Recorded a holding",
			Sub:    fmt.Sprintf("%s · %s", acc.name, in.Date),
			Diff:   []audit.DiffLine{audit.Add(line)},
			After:  map[string]any{"account_id": accountID, "instrument_id": instID, "date": in.Date, "quantity": q, "cost_minor": cost},
			Revert: map[string]any{"holding_event_id": id},
		})
		if err != nil || price == "" {
			return err
		}
		// The price it gives is logged on its own, so either can be undone.
		_, err = insertPrice(tx, s.Audit, instID, name, in.Date, price, acc.currency)
		return err
	})
	if err == nil && s.AfterChange != nil {
		s.AfterChange()
	}
	return id, err
}

// PriceOfValue is the price of one unit when quantity units are worth
// value (in currency, as written: "1,250.00").
func PriceOfValue(value string, quantity int64, currency string) (string, error) {
	n, err := money.Parse(strings.ReplaceAll(strings.TrimLeft(strings.TrimSpace(value), "£$€"), ",", ""), currency)
	if err != nil || n <= 0 {
		return "", &ValidationError{Message: "Enter what it was worth in all, e.g. 1250.00"}
	}
	if quantity <= 0 {
		return "", &ValidationError{Message: "No units were held that day to work out a price from"}
	}
	minorPerUnit := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(money.Exponent(currency))), nil)
	// price = (n / 10^exp) / (quantity / QuantityScale)
	r := new(big.Rat).SetFrac(new(big.Int).Mul(big.NewInt(n), big.NewInt(importer.QuantityScale)),
		new(big.Int).Mul(big.NewInt(quantity), minorPerUnit))
	return strings.TrimRight(strings.TrimRight(r.FloatString(8), "0"), "."), nil
}

// PriceInput is an investment's price per unit on a day, in the account's
// currency. Value, what the units held that day were worth in all, can be
// given instead of Price; the caller divides it by the units (see
// PriceOfValue), as only the ledger knows them.
type PriceInput struct {
	Date  string `json:"date"`
	Price string `json:"price"`
	Value string `json:"value,omitempty"`
}

// RecordPrice records an investment's price set by hand, in the currency
// of the account it was set from, logged so it can be undone.
func (s *Service) RecordPrice(accountID, instrumentID string, in PriceInput) (string, error) {
	acc, err := s.account(accountID)
	if err != nil {
		return "", err
	}
	if in.Date == "" {
		in.Date = s.Clock.Today()
	}
	if !validDay(in.Date) {
		return "", &ValidationError{Message: "The date must be YYYY-MM-DD"}
	}
	p, ok := new(big.Rat).SetString(strings.ReplaceAll(strings.TrimLeft(strings.TrimSpace(in.Price), "£$€"), ",", ""))
	if !ok || p.Sign() <= 0 {
		return "", &ValidationError{Message: "Enter the price of one unit, e.g. 4.56"}
	}
	price := strings.TrimRight(strings.TrimRight(p.FloatString(8), "0"), ".")
	var id string
	err = s.DB.WithTx(func(tx *sql.Tx) error {
		var name string
		if err := tx.QueryRow(`SELECT name FROM instruments WHERE id = ?`, instrumentID).Scan(&name); err != nil {
			return &ValidationError{Message: "That investment no longer exists"}
		}
		var err error
		id, err = insertPrice(tx, s.Audit, instrumentID, name, in.Date, price, acc.currency)
		return err
	})
	if err == nil && s.AfterChange != nil {
		s.AfterChange()
	}
	return id, err
}

type accountInfo struct{ name, currency string }

func (s *Service) account(id string) (accountInfo, error) {
	var a accountInfo
	var typ string
	err := s.DB.QueryRow(`SELECT name, currency, type FROM accounts WHERE id = ? AND deleted_at IS NULL`, id).Scan(&a.name, &a.currency, &typ)
	if err != nil {
		return a, &ValidationError{Message: "That account no longer exists"}
	}
	if typ != core.AccountSavings {
		return a, &ValidationError{Message: "Only savings accounts hold investments"}
	}
	return a, nil
}

func validDay(s string) bool {
	return len(s) == 10 && s[4] == '-' && s[7] == '-' && strings.Trim(s[:4]+s[5:7]+s[8:], "0123456789") == ""
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// insertPrice records a price set by hand and logs it so it can be undone.
func insertPrice(tx *sql.Tx, w *audit.Writer, instrumentID, name, date, price, currency string) (string, error) {
	id := util.NewID()
	if _, err := tx.Exec(`INSERT INTO instrument_prices (id, instrument_id, date, price, currency, source, created_at)
		VALUES (?,?,?,?,?,'manual',?)`, id, instrumentID, date, price, currency, util.NowStr()); err != nil {
		return "", err
	}
	_, err := w.Write(tx, audit.Input{
		Actor: core.ActorUser, Action: "price.recorded",
		EntityType: "price", EntityID: id,
		Title:  "Set a price",
		Sub:    fmt.Sprintf("%s · %s", name, date),
		Diff:   []audit.DiffLine{audit.Add(price + " " + currency + " a unit")},
		After:  map[string]any{"instrument_id": instrumentID, "date": date, "price": price, "currency": currency},
		Revert: map[string]any{"price_id": id},
	})
	return id, err
}
