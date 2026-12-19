-- glowworm:foreign-keys=off
-- (The runner applies this migration with foreign keys off, as SQLite's
-- table rebuild needs: dropping the old table must not cascade to
-- transfers. It checks every foreign key before committing.)
--
-- A new transaction type, 'return': a savings or investment account's
-- dividends, interest and fees. They aren't spending or income, are never
-- paid between accounts, and take no category. The type's CHECK can only
-- change by rebuilding the table; every column, index and trigger is
-- carried across as it was.
CREATE TABLE transactions_new (
  id                  TEXT PRIMARY KEY,
  account_id          TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  date                TEXT NOT NULL,
  description         TEXT NOT NULL,
  merchant            TEXT,
  amount_minor        INTEGER NOT NULL,
  currency            TEXT NOT NULL,
  -- What was actually paid when the transaction wasn't in the account's
  -- currency (e.g. €10 on holiday), alongside the converted amount_minor.
  original_amount_minor INTEGER,
  original_currency   TEXT,
  type                TEXT NOT NULL CHECK (type IN ('expense','income','transfer','return')),
  category_id         TEXT REFERENCES categories(id) ON DELETE SET NULL,
  category_source     TEXT NOT NULL DEFAULT 'none'
                        CHECK (category_source IN ('user','local','ai','none')),
  category_confidence REAL,
  source_text         TEXT NOT NULL DEFAULT '',
  destination_text    TEXT NOT NULL DEFAULT '',
  recurring_key       TEXT,
  transfer_id         TEXT,
  import_batch_id     TEXT,
  dedupe_hash         TEXT NOT NULL,
  created_at          TEXT NOT NULL,
  updated_at          TEXT NOT NULL,
  deleted_at          TEXT,
  kind                TEXT NOT NULL DEFAULT '',
  instrument_id       TEXT REFERENCES instruments(id)
);
INSERT INTO transactions_new (id, account_id, date, description, merchant, amount_minor, currency,
  original_amount_minor, original_currency, type, category_id, category_source, category_confidence,
  source_text, destination_text, recurring_key, transfer_id, import_batch_id, dedupe_hash,
  created_at, updated_at, deleted_at, kind, instrument_id)
SELECT id, account_id, date, description, merchant, amount_minor, currency,
  original_amount_minor, original_currency, type, category_id, category_source, category_confidence,
  source_text, destination_text, recurring_key, transfer_id, import_batch_id, dedupe_hash,
  created_at, updated_at, deleted_at, kind, instrument_id
FROM transactions;
DROP TABLE transactions;
ALTER TABLE transactions_new RENAME TO transactions;

CREATE INDEX idx_tx_category ON transactions(category_id);
CREATE INDEX idx_tx_recurring ON transactions(recurring_key) WHERE recurring_key IS NOT NULL;
CREATE INDEX idx_tx_transfer ON transactions(transfer_id) WHERE transfer_id IS NOT NULL;
CREATE INDEX idx_tx_import ON transactions(import_batch_id) WHERE import_batch_id IS NOT NULL;
CREATE INDEX idx_tx_dedupe ON transactions(account_id, dedupe_hash);
CREATE INDEX idx_tx_account_date_kind ON transactions(account_id, date DESC, deleted_at, amount_minor, type, kind);
CREATE TRIGGER ledger_tx_ins AFTER INSERT ON transactions BEGIN UPDATE ledger_version SET n = n + 1; END;
CREATE TRIGGER ledger_tx_upd AFTER UPDATE ON transactions BEGIN UPDATE ledger_version SET n = n + 1; END;
CREATE TRIGGER ledger_tx_del AFTER DELETE ON transactions BEGIN UPDATE ledger_version SET n = n + 1; END;

-- Dividends, interest and fees already imported (as income or spending,
-- with a category) become returns. A transfer leg keeps its type.
UPDATE transactions SET type = 'return', category_id = NULL, category_source = 'none', category_confidence = NULL
WHERE kind IN ('dividend', 'interest', 'fee') AND type IN ('income', 'expense');
