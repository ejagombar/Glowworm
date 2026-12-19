-- A savings account's tax wrapper, so ISAs, Lifetime ISAs and pensions can
-- be told apart without going by their names: '' for none (a plain savings
-- or general investment account), isa (cash or stocks and shares), lisa,
-- junior_isa, pension (relief at source: a SIPP or personal pension) or
-- workplace_pension (paid from salary). flexible marks an ISA whose
-- withdrawals can be paid back in the same tax year without using more of
-- the allowance. Both new, so every existing account starts as none.
ALTER TABLE accounts ADD COLUMN wrapper TEXT NOT NULL DEFAULT ''
  CHECK (wrapper IN ('', 'isa', 'lisa', 'junior_isa', 'pension', 'workplace_pension'));
ALTER TABLE accounts ADD COLUMN flexible INTEGER NOT NULL DEFAULT 0 CHECK (flexible IN (0, 1));
