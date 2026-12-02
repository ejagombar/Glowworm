package accounts

import (
	"database/sql"
)

// snapHoldings adds an account's buys, sells and recorded holdings to its
// snapshot, with the investments they and its dividends refer to.
// Investments aren't deleted with the account, but the snapshot keeps them
// so a restore never points at one that is gone.
func snapHoldings(q querier, id string, ab *snapshot) error {
	rows, err := q.Query(`SELECT id, instrument_id, date, type, quantity, amount_minor, price, source,
		import_batch_id, dedupe_hash, created_at
		FROM holding_events WHERE account_id = ? AND deleted_at IS NULL ORDER BY date, created_at`, id)
	if err != nil {
		return err
	}
	used := map[string]bool{}
	for rows.Next() {
		var h snapHolding
		var amount sql.NullInt64
		var batch sql.NullString
		if err := rows.Scan(&h.ID, &h.InstrumentID, &h.Date, &h.Type, &h.Quantity, &amount, &h.Price, &h.Source,
			&batch, &h.DedupeHash, &h.CreatedAt); err != nil {
			rows.Close()
			return err
		}
		if amount.Valid {
			h.AmountMinor = &amount.Int64
		}
		h.ImportBatchID = optStr(batch)
		used[h.InstrumentID] = true
		ab.Holdings = append(ab.Holdings, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, t := range ab.Transactions {
		if t.InstrumentID != nil {
			used[*t.InstrumentID] = true
		}
	}
	for iid := range used {
		var in snapInstrument
		err := q.QueryRow(`SELECT id, name, isin, ticker FROM instruments WHERE id = ?`, iid).
			Scan(&in.ID, &in.Name, &in.ISIN, &in.Ticker)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		ab.Instruments = append(ab.Instruments, in)
	}
	return nil
}

// restoreHoldings puts back the investments a snapshot refers to (when
// they are gone) and the account's holding events. It runs before the
// transactions, whose instrument_id needs the investment in place.
func restoreHoldings(tx *sql.Tx, accountID string, snap *snapshot, now string) error {
	for _, in := range snap.Instruments {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO instruments (id, name, isin, ticker, created_at, updated_at)
			VALUES (?,?,?,?,?,?)`, in.ID, in.Name, in.ISIN, in.Ticker, now, now); err != nil {
			return err
		}
	}
	for _, h := range snap.Holdings {
		var amount any
		if h.AmountMinor != nil {
			amount = *h.AmountMinor
		}
		if _, err := tx.Exec(`INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity,
			amount_minor, price, source, import_batch_id, dedupe_hash, created_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			freeID(tx, "holding_events", h.ID), accountID, h.InstrumentID, h.Date, h.Type, h.Quantity,
			amount, h.Price, h.Source, ptrVal(h.ImportBatchID), h.DedupeHash, h.CreatedAt, now); err != nil {
			return err
		}
	}
	return nil
}
