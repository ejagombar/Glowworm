# UK savings, ISAs and pensions

Checked against GOV.UK on 9 December 2026 (after Budget 2026, 28 October
2026). The figures for each tax year are in the `uk_rules` table; this file
says how they apply and how to work them out from the user's data.

## Tax years

A UK tax year runs from 6 April to 5 April and is written `2026/27`.
`uk_rules` gives each year's `start_date` and `end_date`. The current tax
year is the row where `date('now')` falls between them:

    SELECT tax_year, start_date, end_date FROM uk_rules
    WHERE rule = 'isa_allowance' AND date('now') BETWEEN start_date AND end_date

Widgets about allowances should use the current tax year this way (never a
hard-coded year), so they roll over on 6 April. To show several years, join
`uk_rules` to the data on the date falling between `start_date` and
`end_date`.

## Which accounts are which

Accounts carry no tax wrapper. Tell them apart by name (USER'S ACCOUNTS):
"ISA", "Lifetime ISA"/"LISA", "SIPP", "pension", "Junior ISA", "GIA"
(general investment account: no wrapper). Name the accounts used in the
widget's SQL (`a.name IN (...)`) and say in the text which accounts were
counted as what, so the user can correct it.

## ISAs

- `isa_allowance` (£20,000) is per person per tax year, shared by all their
  adult ISAs: cash, stocks and shares, Lifetime and innovative finance.
- Money paid in uses it; growth, dividends, interest and the Lifetime ISA
  bonus don't.
- Withdrawals don't give it back: allowance used is the sum of payments
  in (`deposits_minor`), NEVER deposits less withdrawals. The exception is a
  flexible ISA, where money taken out can be paid back in the same tax
  year without using more; the app can't tell which ISAs are flexible, so
  count deposits and say so if there were withdrawals.
- Transfers between ISAs, or from an earlier year's subscriptions, don't use
  it.
- Unused allowance is lost on 5 April.

Lifetime ISA:

- `lisa_allowance` (£4,000) is part of the £20,000, not extra.
- The government adds `lisa_bonus_rate` (25%) of each payment (up to
  £1,000 a year). It arrives in the account later, often as income
  (`type = 'income'`), and doesn't use the allowance: leave it out of money
  paid in.
- Withdrawals other than for a first home, from 60 or in terminal illness
  pay `lisa_withdrawal_charge` (25% of the amount withdrawn).

## Pensions

- `pension_annual_allowance` (£60,000 from 2023/24) caps gross pension
  saving each tax year: the person's own contributions, plus the tax relief
  added, plus employer contributions, across every pension.
- Unused allowance from the three tax years before can be carried forward,
  oldest first, once the current year's is used.
- `pension_mpaa` replaces it for money purchase saving once a person has
  taken taxable income flexibly from a pension.
- A high income tapers it (see `pension_taper_income`,
  `pension_taper_minimum`). The app can't know the user's income: mention
  the taper only when asked.
- Personal contributions only get relief up to 100% of relevant UK earnings
  (or `pension_no_earnings_limit`, £3,600 gross, with none).
- Relief at source (SIPPs, most personal pensions): the person pays 80% and
  the provider claims `pension_relief_at_source_rate` (20% of the gross)
  from HMRC, so 25% is added on top of what was paid. Gross = paid / 0.8.
  The relief arrives weeks later, often as income into the account.
- Workplace pensions taking contributions from pay before tax (net pay,
  salary sacrifice) count the full amount gross.
- Employer contributions count towards the annual allowance.

## Working out money paid in

In `account_periods`, a savings account's `deposits_minor - withdrawals_minor`
is money the user moved in and out. `income_minor` may hold a Lifetime ISA
bonus, pension tax relief or employer contributions, depending on how the
account was imported: look at the transactions (`type = 'income'` in that
account) before deciding whether to count them.

Paid into ISAs this tax year:

    SELECT COALESCE(SUM(p.deposits_minor), 0) AS paid_in
    FROM account_periods p, (SELECT start_date, end_date FROM uk_rules
      WHERE rule = 'isa_allowance' AND date('now') BETWEEN start_date AND end_date) y
    WHERE p.grain = 'day' AND p.start_date BETWEEN y.start_date AND y.end_date
      AND p.account IN ('Stocks and shares ISA', 'Lifetime ISA')

If a savings account has no transactions of its own (the user only records
its balance), money paid in can still be found from the other side: transfers
out of the user's current account to the provider (for example a description
naming the ISA's provider). Check with run_query, and say which was used.

## Showing allowances

- One allowance used: a `progress` widget (label, paid in, allowance).
- The ISA allowance shared between accounts: a `percent_bar` widget, one
  row per account with what it took, and the allowance as the total; the
  rest shows as left.
- Several years: bars per tax year with the allowance as a target line.

## Tax outside ISAs and pensions

For a general investment account only (ISAs and pensions are free of these):
`dividend_allowance`, `personal_savings_allowance_basic` / `_higher`,
`starting_rate_for_savings` and `cgt_annual_exempt`. The user's tax band
isn't known: say which band a figure assumes.

Dividend tax rates from 2026/27: 10.75% basic, 35.75% higher, 39.35%
additional. Rates on savings interest rise from 2027/28; check GOV.UK before
quoting them.
