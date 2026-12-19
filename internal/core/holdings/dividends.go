package holdings

import (
	"database/sql"
	"strings"

	"github.com/ejagombar/Glowworm/internal/core"
	"github.com/ejagombar/Glowworm/internal/core/audit"
	"github.com/ejagombar/Glowworm/internal/util"
)

// LinkDividend links a dividend paid into a savings account to the
// investment named (one of that name, ticker or ISIN, or a new one), or
// unlinks it when name is blank; logged so it can be undone. Later
// dividends with the same description are linked to it on import (see
// MatchDividend).
func (s *Service) LinkDividend(txID, name string) error {
	var accountID, kind, desc string
	var cur sql.NullString
	err := s.DB.QueryRow(`SELECT account_id, kind, description, instrument_id FROM transactions WHERE id = ? AND deleted_at IS NULL`, txID).
		Scan(&accountID, &kind, &desc, &cur)
	if err == sql.ErrNoRows {
		return &ValidationError{Message: "That transaction no longer exists"}
	}
	if err != nil {
		return err
	}
	if kind != "dividend" {
		return &ValidationError{Message: "Only a dividend can be linked to an investment"}
	}
	acc, err := s.account(accountID)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	err = s.DB.WithTx(func(tx *sql.Tx) error {
		var to *string
		if name != "" {
			id, ok, err := FindOrCreate(tx, Ident{Name: name})
			if err != nil || !ok {
				return err
			}
			to = &id
		}
		var from *string
		if cur.Valid {
			from = &cur.String
		}
		if eqID(from, to) {
			return nil
		}
		if _, err := tx.Exec(`UPDATE transactions SET instrument_id = ?, updated_at = ? WHERE id = ?`, to, util.NowStr(), txID); err != nil {
			return err
		}
		line := func(id *string) string {
			if id == nil {
				return "Not linked to an investment"
			}
			var n string
			_ = tx.QueryRow(`SELECT name FROM instruments WHERE id = ?`, *id).Scan(&n)
			return "From " + n
		}
		title := "Linked a dividend"
		if to == nil {
			title = "Unlinked a dividend"
		}
		_, err := s.Audit.Write(tx, audit.Input{
			Actor: core.ActorUser, Action: "dividend.linked",
			EntityType: "transaction", EntityID: txID,
			Title: title, Sub: desc + " · " + acc.name,
			Diff:   []audit.DiffLine{audit.Del(line(from)), audit.Add(line(to))},
			Before: map[string]any{"instrument_id": from},
			After:  map[string]any{"instrument_id": to},
			Revert: map[string]any{"transaction_id": txID},
		})
		return err
	})
	if err == nil && s.AfterChange != nil {
		s.AfterChange()
	}
	return err
}

// RestoreDividendLink sets a dividend's investment back to to (an id, or
// nil), if it's still from; for undoing and redoing a link.
func RestoreDividendLink(tx *sql.Tx, txID string, from, to any) (bool, error) {
	var cur sql.NullString
	err := tx.QueryRow(`SELECT instrument_id FROM transactions WHERE id = ? AND deleted_at IS NULL`, txID).Scan(&cur)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	f, _ := from.(string)
	t, _ := to.(string)
	if cur.String != f {
		return false, nil
	}
	var set any
	if t != "" {
		set = t
	}
	_, err = tx.Exec(`UPDATE transactions SET instrument_id = ?, updated_at = ? WHERE id = ?`, set, util.NowStr(), txID)
	return err == nil, err
}

func eqID(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
