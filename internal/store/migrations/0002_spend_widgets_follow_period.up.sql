-- The example "Spending by category" and "Spending mix" widgets that v2.0
-- pinned on a fresh dashboard always showed the calendar month to date. Move
-- them onto the selected date range (:from/:to), like the other examples.
-- Only widgets whose SQL is still exactly the seeded one are changed; a
-- widget the user has since edited keeps their query. Its title loses the
-- "— this month" suffix only if the user hasn't renamed it.
UPDATE pinned_widgets
SET plan = replace(plan,
      'AND t.date BETWEEN date(''now'', ''start of month'') AND date(''now'')',
      'AND t.date BETWEEN :from AND :to'),
    title = CASE title
      WHEN 'Spending by category — this month' THEN 'Spending by category'
      WHEN 'Spending mix — this month' THEN 'Spending mix'
      ELSE title END,
    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
WHERE instr(plan, '"sql":"SELECT COALESCE(c.name, ''Uncategorised'') AS category, SUM(-t.amount_minor) AS spend\nFROM transactions t LEFT JOIN categories c ON c.id = t.category_id\nWHERE t.deleted_at IS NULL AND t.type = ''expense''\n  AND t.date BETWEEN date(''now'', ''start of month'') AND date(''now'')\nGROUP BY t.category_id ORDER BY spend DESC LIMIT 8"') > 0;
