-- What a transaction is beyond spending and income, for the accounts where
-- it matters: a savings or investment account's dividends, interest and
-- fees, read from a statement's activity type. '' is an ordinary
-- transaction, which every existing row is. A staged import row's kind is
-- what its statement's type said (importer.Kind*: also deposit and
-- withdrawal, which become transfers).
ALTER TABLE transactions ADD COLUMN kind TEXT NOT NULL DEFAULT '';
ALTER TABLE import_staging ADD COLUMN kind TEXT NOT NULL DEFAULT '';

-- The ledger's per-day sums now split income and spend by kind, so the
-- covering index carries it too (it replaces the one without).
CREATE INDEX idx_tx_account_date_kind ON transactions(account_id, date DESC, deleted_at, amount_minor, type, kind);
DROP INDEX idx_tx_account_date;
