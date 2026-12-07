# Plan: individual holdings in savings accounts

Status: first slice built (2026-12-02). Part 1 (transaction kinds,
dividends/interest/fees vs growth on the Savings page) is built; this
covers part 2. See "Decisions" and "Built so far" at the end.

## Goal

Track the stocks, ETFs, funds and investment trusts inside a savings
account: how many of each are held over time (from imported buys, sells
and splits), what each is worth (from prices), and how each has done
(capital growth plus its dividends).

## Where part 1 leaves us

- Transactions carry a `kind` (`dividend`, `interest`, `fee`). Returns =
  dividends + interest − fees + growth, where growth is what recorded
  balances show beyond that.
- Imports map a type column to kinds. Buys, sells, splits and FX
  conversions are **left out** (`skip`): they move value inside the
  account without changing its total.
- The uploaded file is kept (`import_files`), so an export imported now
  can be read again for its trades once part 2 exists.

## Data model (one new additive migration)

| Table | Holds |
|---|---|
| `instruments` | id, isin (unique when known), sedol, ticker, name, type (`stock`, `etf`, `fund`, `trust`, `bond`, `other`), currency |
| `trades` | id, account_id, instrument_id, date, side (`buy`/`sell`), quantity, price (instrument currency), amount_minor (account currency, all-in), fees_minor, stamp_duty_minor, fx_rate, import_batch_id, dedupe_hash, deleted_at |
| `instrument_events` | splits, consolidations, mergers: instrument_id, ex_date, ratio from/to, new instrument (ISIN changes) |
| `positions` | opening positions: account_id, instrument_id, date, quantity, cost_minor (for holdings bought before the first imported statement) |
| `prices` | instrument_id, date, price, currency, source (`trade`, `statement`, `manual`, `feed`); one per instrument per day |
| `transactions.instrument_id` | new nullable column: the holding a dividend came from |

Quantities are fractional (Freetrade gives 8 decimal places): store them
as INTEGER in units of 10⁻⁸ shares, never floats. Prices likewise as
decimal strings or scaled integers.

Trades are **not** transactions: the ledger's balance and returns maths
stay as they are. Cash in the account can be derived: deposits −
withdrawals + dividends + interest − fees − buys + sells.

## How value is worked out

On any day, account value = cash + Σ (quantity × price) per holding.

- Recorded balances (valuations) stay the source of truth when there is
  one. The computed value fills the days in between, and a gap between
  the two flags missing trades or prices.
- Growth per holding = value change − net bought; total return per
  holding = growth + its dividends.
- Cost basis by average cost (the UK "Section 104" pool), so realised and
  unrealised gains are available for a GIA.

## Import

- New mapping roles: ISIN, ticker, instrument name, quantity, price per
  share, fees, stamp duty. Type values gain `buy`, `sell` and `split`
  next to `skip`. The Freetrade export has all of these already.
- Staged trades go through the same review as transactions. A trade
  whose instrument isn't known yet creates it, matched by ISIN, then
  ticker, then name.
- PDFs (e.g. Hargreaves Lansdown monthly statements): the model also
  returns trades (instrument, quantity, price) and the **holdings table**
  (each holding's quantity and price on the statement date). That gives:
  - prices for every holding on that date,
  - a check that the quantities the trades add up to match the
    statement's,
  - the account's total value, offered as a recorded balance.
- Dividends get linked to their instrument by ISIN/ticker/name.

## Showing it

Following the widgets-first rule:

- Savings page (input and setup): a holdings list per account showing
  quantity, value, cost, gain and dividends; opening positions; adding
  or correcting a price.
- Derived tables for widgets: `holding_periods` (account, instrument,
  period, quantity, value, cost, bought, sold, dividends, growth) and
  `holdings` (now). Charts such as "each holding's value over time" or
  "dividends by holding" are then widgets the user builds.

## Suggested phases

1. **Instruments and trades.** Migration; import of trades and splits
   from CSV; opening positions; dividends linked; holdings list with
   quantity and cost. No prices yet.
2. **Prices and value.** Prices from trades, statements and manual
   entry; computed values; the derived tables; PDF holdings tables and
   statement values.
3. **Extras.** An online price feed (if wanted), money-weighted returns
   (XIRR) per holding and account, CGT figures for a GIA.

## Questions to settle

1. **Prices.** Statements and manual entry only, or an online feed too?
   Free feeds for LSE shares and UK funds are patchy, and most need an
   API key.
2. **Opening positions.** Enter them by hand, or read them from a
   statement's holdings table? Most accounts predate their first import.
3. **Recorded vs computed value.** Should a recorded balance always win,
   or should a computed value (when every holding has a price that day)
   stand in for one?
4. **Which providers first?** Freetrade CSV and HL PDFs are known. Any
   others (Trading 212, Vanguard, AJ Bell)? What about pensions (Nest,
   Aviva), where you hold fund units and employer contributions and tax
   relief arrive?
5. **Pensions' contributions.** Employer contributions and tax relief
   are money in, not returns. Part 1 counts them as paid in when they
   come as plain income. Is that the right reading?
6. **Tax.** Average-cost gains are enough for an ISA/SIPP. Does the GIA
   need proper CGT reporting (same-day and 30-day rules)?

## Decisions (2026-12-02)

1. **Prices: manual entry only** for now, which keeps the app independent
   of any one market or data provider. Prices also come from trades (the
   price paid), and later from statements.
2. **Opening positions: both.** A holding can be recorded by hand (units
   on a day, cost optional) and will be read from statements' holdings
   tables.
3. **Recorded values win.** A recorded holding sets the units on its day,
   overriding what trades add up to; a recorded price beats a trade's on
   the same day; a recorded balance stays the account's value.
4. **Providers:** Freetrade, Hargreaves Lansdown, Nest, Aviva, Trading 212,
   interactive investor and others. Imports stay format-agnostic: each
   file's columns are mapped once and remembered.
5. **Tax is out of scope** (CGT, ISA allowances, pension tax relief), as
   it would tie the app to one country. Coming back to it needs a design
   for several countries' tax products first.

The data model ended up simpler than sketched above: one
`holding_events` table holds buys, sells and recorded holdings (`type`
`buy`/`sell`/`holding`), `instrument_prices` holds recorded prices, and
splits are handled by recording the holding after them. Instrument type,
currency and SEDOL can be added when something needs them.

## Built so far

- Migration 0003: `instruments`, `holding_events`, `instrument_prices`,
  `transactions.instrument_id`, `import_staging.holding`. Additive.
- Imports: a type value can mean "Buy or sell"; ISIN, ticker, units,
  price and side columns are read (auto-detected, and offered for formats
  saved before). Confirming records trades in a savings account and links
  dividends to their investment (ISIN, then ticker, then name).
- Migration 0004: a `return` transaction type for dividends, interest and
  fees (`kind` says which). Returns have no category, can't be linked as
  transfers and don't count as income or spending; existing rows of those
  kinds are converted. It rebuilds `transactions` to widen the type check,
  so it runs with foreign keys off and checks them before committing.
- Pages: the Savings tab lists accounts with a one-line summary; each
  account's page (`/savings/{id}`) has its balance, returns and holdings
  and a form to record a holding (its worth, if given, sets the price that
  day: worth over units); each investment's page
  (`/savings/{id}/holdings/{instrument}`) has its figures, a form to set a
  price (per unit, or a worth divided by the units held that day), and its buys, sells and recorded holdings.
- Dividends are linked to the investment that paid them, whatever the
  import's format: by ISIN, ticker, an earlier linked dividend with the
  same description, the investment's name, or an abbreviation of it that
  fits only one (`holdings.MatchDividend`). The import review shows the
  match for each dividend in a savings account and takes another name, or
  none; a description alone never makes a new investment. A dividend can
  be linked by hand in the transaction editor (undoable), which later
  imports learn from. An investment's page lists its dividends.
- Editing a single buy, sell or recorded holding (a buy can become a sell;
  an imported trade keeps its dedupe hash) and deleting one. All of
  recording, pricing, editing and deleting are undoable from History.
- `holdings` derived table for queries and widgets.
- Account delete/restore keeps holdings.

## Next

- Read holdings tables and trades from PDF statements (HL), giving
  prices and opening positions.
- Computed account value from holdings + cash, filling the days between
  recorded balances (needs the cash side: deposits, withdrawals,
  dividends, interest, fees, buys and sells).
- `holding_periods` derived table (value over time per holding).
