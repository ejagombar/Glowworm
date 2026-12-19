-- Holdings: the investments inside a savings account (shares, funds,
-- ETFs), how many of each it holds over time, and their prices. All new
-- tables; nothing existing changes shape.

-- An investment, shared by every account that holds it so one price
-- serves them all. isin and ticker, when known, match it in imports.
CREATE TABLE instruments (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  isin        TEXT NOT NULL DEFAULT '',
  ticker      TEXT NOT NULL DEFAULT '',
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL
);
CREATE INDEX idx_instruments_isin ON instruments(isin) WHERE isin <> '';

-- What changed how much of an investment an account holds. A buy or sell
-- adds or takes away quantity; a holding records how much it held at the
-- end of that day (set by hand or read from a statement), as a valuation
-- does for a balance: trades count from the latest one before them.
-- quantity is in hundred-millionths of a unit (fractional shares);
-- amount_minor, in the account's currency, is a buy's cost, a sell's
-- proceeds or a holding's cost (NULL: not known); price is per unit, as a
-- decimal string, in the account's currency.
CREATE TABLE holding_events (
  id               TEXT PRIMARY KEY,
  account_id       TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  instrument_id    TEXT NOT NULL REFERENCES instruments(id),
  date             TEXT NOT NULL,
  type             TEXT NOT NULL CHECK (type IN ('buy','sell','holding')),
  quantity         INTEGER NOT NULL,
  amount_minor     INTEGER,
  price            TEXT NOT NULL DEFAULT '',
  source           TEXT NOT NULL CHECK (source IN ('manual','import')),
  import_batch_id  TEXT,
  dedupe_hash      TEXT NOT NULL DEFAULT '',
  created_at       TEXT NOT NULL,
  updated_at       TEXT NOT NULL,
  deleted_at       TEXT
);
CREATE INDEX idx_holding_events_account ON holding_events(account_id, date);
CREATE INDEX idx_holding_events_import ON holding_events(import_batch_id) WHERE import_batch_id IS NOT NULL;
CREATE INDEX idx_holding_events_dedupe ON holding_events(account_id, dedupe_hash);

-- An investment's price on a day, per unit, as a decimal string in
-- currency. The latest recorded on a day wins.
CREATE TABLE instrument_prices (
  id             TEXT PRIMARY KEY,
  instrument_id  TEXT NOT NULL REFERENCES instruments(id) ON DELETE CASCADE,
  date           TEXT NOT NULL,
  price          TEXT NOT NULL,
  currency       TEXT NOT NULL,
  source         TEXT NOT NULL CHECK (source IN ('manual','import')),
  created_at     TEXT NOT NULL,
  deleted_at     TEXT
);
CREATE INDEX idx_instrument_prices ON instrument_prices(instrument_id, date);

-- The investment a dividend came from.
ALTER TABLE transactions ADD COLUMN instrument_id TEXT REFERENCES instruments(id);

-- A staged row's investment, as JSON ({name, isin, ticker, quantity,
-- price}), for trades and dividends; '' for any other row.
ALTER TABLE import_staging ADD COLUMN holding TEXT NOT NULL DEFAULT '';

-- Holdings are worked out with the balances, so they count as changes too.
CREATE TRIGGER ledger_he_ins AFTER INSERT ON holding_events BEGIN UPDATE ledger_version SET n = n + 1; END;
CREATE TRIGGER ledger_he_upd AFTER UPDATE ON holding_events BEGIN UPDATE ledger_version SET n = n + 1; END;
CREATE TRIGGER ledger_he_del AFTER DELETE ON holding_events BEGIN UPDATE ledger_version SET n = n + 1; END;
CREATE TRIGGER ledger_ip_ins AFTER INSERT ON instrument_prices BEGIN UPDATE ledger_version SET n = n + 1; END;
CREATE TRIGGER ledger_ip_upd AFTER UPDATE ON instrument_prices BEGIN UPDATE ledger_version SET n = n + 1; END;
CREATE TRIGGER ledger_ip_del AFTER DELETE ON instrument_prices BEGIN UPDATE ledger_version SET n = n + 1; END;
CREATE TRIGGER ledger_in_ins AFTER INSERT ON instruments BEGIN UPDATE ledger_version SET n = n + 1; END;
CREATE TRIGGER ledger_in_upd AFTER UPDATE ON instruments BEGIN UPDATE ledger_version SET n = n + 1; END;
