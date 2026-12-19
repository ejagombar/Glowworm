package query

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ejagombar/Glowworm/internal/core/widgets"
	"github.com/ejagombar/Glowworm/internal/money"
	"github.com/ejagombar/Glowworm/internal/util"
)

// SpecVersion is the version of the saved format. A saved plan with any
// other version isn't read as a Spec.
const SpecVersion = 1

// Spec is a widget's saved recipe: one read-only query and how to show its
// result. The AI writes it on the Queries page; after that the app runs it on
// its own, so a pinned widget stays live without the AI.
//
// A query that uses :from and :to follows the date range the viewer has
// selected; one that names its own dates keeps them.
type Spec struct {
	V       int                   `json:"v"`
	SQL     string                `json:"sql"`
	Columns map[string]SpecColumn `json:"columns,omitempty"`
	Caption string                `json:"caption,omitempty"`
	// Series names a column of a bar or line chart's result whose values
	// split it into one series each (one line per account, say): the rows
	// are then label, series, value, rather than one column per series.
	Series string `json:"series,omitempty"`
	// Fill says what a series with no row for a label shows: "zero" (the
	// default, right for amounts per period) or "previous", which carries
	// the last value forward (right for balances).
	Fill string `json:"fill,omitempty"`
	// Stacked draws a bar chart's series on top of each other, so each bar
	// is the total split into its parts, instead of side by side.
	Stacked bool `json:"stacked,omitempty"`
	// Links lets each row of a table open the transactions behind it.
	Links *SpecLinks `json:"links,omitempty"`
	// Project carries a line, bar or number widget's time series on into
	// the future (see SpecProjection).
	Project *SpecProjection `json:"project,omitempty"`
	// Targets are reference lines across a line or bar chart.
	Targets []SpecTarget `json:"targets,omitempty"`
	// Of is the shape a number or table widget is worked out from when its
	// query was written for a percentage bar or progress widget
	// ("percent_bar" or "progress"): the number shows the share used, the
	// table each part with its share. Switching a widget's type sets it.
	Of string `json:"of,omitempty"`
	// HideKey draws a percentage bar without the list of parts under it.
	HideKey bool `json:"hide_key,omitempty"`

	extra *resolved // what Targets and the projection's queries said
}

// SpecLinks says what a table's first column names, so the dashboard can
// link each row to the Transactions page filtered to it. By is merchant,
// category or account; Type, when set, keeps the list to expense or income.
type SpecLinks struct {
	By   string `json:"by"`
	Type string `json:"type,omitempty"`
}

// maxChartSeries is how many series a chart shows; past it the smallest
// are added together as "Other".
const maxChartSeries = 8

// SpecColumn says how to show one result column. Format is money (integer
// minor units), percent (a ratio: 0.25 is 25%), number, or text.
type SpecColumn struct {
	Label  string `json:"label,omitempty"`
	Format string `json:"format,omitempty"`
}

// UnmarshalJSON also takes a bare format string: "spend": "money".
func (c *SpecColumn) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		c.Format = s
		return nil
	}
	type plain SpecColumn
	return json.Unmarshal(b, (*plain)(c))
}

var dateParamRE = regexp.MustCompile(`:(from|to)\b`)

// UsesDates reports whether the query follows the selected date range.
func (sp *Spec) UsesDates() bool { return dateParamRE.MatchString(sp.SQL) }

// ParseSpec reads a saved plan, returning nil when it isn't a Spec.
func ParseSpec(planJSON string) *Spec {
	var sp Spec
	if json.Unmarshal([]byte(planJSON), &sp) != nil || sp.V != SpecVersion || strings.TrimSpace(sp.SQL) == "" {
		return nil
	}
	return &sp
}

// dateArgs binds :from and :to to the window, open ends reaching past any
// transaction, so "all time" and half-open ranges need no special SQL.
func dateArgs(query string, win *TimeWindow) []any {
	from, to := "0000-01-01", "9999-12-31"
	if win != nil {
		if win.From != "" {
			from = win.From
		}
		if win.To != "" {
			to = win.To
		}
	}
	var args []any
	used := map[string]bool{}
	for _, m := range dateParamRE.FindAllStringSubmatch(query, -1) {
		used[m[1]] = true
	}
	if used["from"] {
		args = append(args, sql.Named("from", from))
	}
	if used["to"] {
		args = append(args, sql.Named("to", to))
	}
	return args
}

var grainParamRE = regexp.MustCompile(`:grain\b`)

// Time-series bucket sizes, chosen by how many days the period spans.
const (
	grainDayMaxDays  = 62
	grainWeekMaxDays = 400
)

// queryArgs binds :from and :to (see dateArgs) and, when the query uses it,
// :grain: 'day', 'week' or 'month', whichever gives a readable number of
// points over the period. The period is clamped to the dates the data
// covers, so "all time" over five months of data still gets weeks.
func (s *Service) queryArgs(query string, win *TimeWindow) []any {
	args := dateArgs(query, win)
	if grainParamRE.MatchString(query) {
		args = append(args, sql.Named("grain", s.grain(win)))
	}
	return args
}

func (s *Service) grain(win *TimeWindow) string {
	var from, to string
	if win != nil {
		from, to = win.From, win.To
	}
	var lo, hi sql.NullString
	_ = s.DB.QueryRow(`SELECT MIN(date), MAX(date) FROM transactions WHERE deleted_at IS NULL`).Scan(&lo, &hi)
	if lo.Valid && lo.String > from {
		from = lo.String
	}
	if hi.Valid && (to == "" || hi.String < to) {
		to = hi.String
	}
	return grainFor(from, to)
}

func grainFor(from, to string) string {
	f, err1 := time.Parse("2006-01-02", from)
	t, err2 := time.Parse("2006-01-02", to)
	if err1 != nil || err2 != nil {
		return "month"
	}
	switch days := t.Sub(f).Hours() / 24; {
	case days <= grainDayMaxDays:
		return "day"
	case days <= grainWeekMaxDays:
		return "week"
	}
	return "month"
}

func (sp *Spec) format(col string) string {
	if c, ok := sp.Columns[col]; ok && c.Format != "" {
		return strings.ToLower(c.Format)
	}
	return ""
}

func (sp *Spec) label(col string) string {
	if c, ok := sp.Columns[col]; ok && c.Label != "" {
		return c.Label
	}
	return col
}

// heading is a column's label for a table header: a column without one is
// named in words ("paid_in_minor" is "Paid in").
func (sp *Spec) heading(col string) string {
	if c, ok := sp.Columns[col]; ok && c.Label != "" {
		return c.Label
	}
	h := strings.TrimSpace(strings.ReplaceAll(strings.TrimSuffix(col, "_minor"), "_", " "))
	if h == "" || strings.ContainsAny(h, "()*,") {
		return col
	}
	return strings.ToUpper(h[:1]) + h[1:]
}

// RunSpec runs the widget's query over win and shapes the result for its
// type. A number widget's caption gains the period it covers when the query
// follows the selected range.
func (s *Service) RunSpec(sp *Spec, typ string, win *TimeWindow) (*widgets.Widget, error) {
	w, _, err := s.runSpec(sp, typ, win)
	return w, err
}

func (s *Service) runSpec(sp *Spec, typ string, win *TimeWindow) (*widgets.Widget, *QueryResult, error) {
	run := func(q string) (*QueryResult, error) {
		return runReadonlyQueryMax(s.DB, s.today(), q, WidgetMaxRows, s.queryArgs(q, win)...)
	}
	res, err := run(sp.SQL)
	if err != nil {
		return nil, nil, err
	}
	full, err := resolve(sp, run)
	if err != nil {
		return nil, nil, err
	}
	w, err := shapeSpec(full, typ, win, res, s.currency())
	if w != nil {
		w.Plan = sp
	}
	return w, res, err
}

// SpecBatch runs the queries of widgets drawn together, a dashboard's, over
// one window. A query several of them share is run once and shaped for each.
// It is for one rendering: nothing in it is refreshed.
type SpecBatch struct {
	s       *Service
	win     *TimeWindow
	cur     string
	results map[string]batchResult
}

type batchResult struct {
	res *QueryResult
	err error
}

// Batch starts a batch of widget queries over win.
func (s *Service) Batch(win *TimeWindow) *SpecBatch {
	return &SpecBatch{s: s, win: win, cur: s.currency(), results: map[string]batchResult{}}
}

// Run is RunSpec for one widget of the batch.
func (b *SpecBatch) Run(sp *Spec, typ string) (*widgets.Widget, error) {
	res, err := b.query(sp.SQL)
	if err != nil {
		return nil, err
	}
	full, err := resolve(sp, b.query)
	if err != nil {
		return nil, err
	}
	w, err := shapeSpec(full, typ, b.win, res, b.cur)
	if w != nil {
		w.Plan = sp
	}
	return w, err
}

func (b *SpecBatch) query(q string) (*QueryResult, error) {
	r, ok := b.results[q]
	if !ok {
		r.res, r.err = runReadonlyQueryMax(b.s.DB, b.s.today(), q, WidgetMaxRows, b.s.queryArgs(q, b.win)...)
		b.results[q] = r
	}
	return r.res, r.err
}

func shapeSpec(sp *Spec, typ string, win *TimeWindow, res *QueryResult, cur string) (*widgets.Widget, error) {
	w := &widgets.Widget{ID: "w-" + util.NewID(), Type: typ, Plan: sp}
	if err := sp.Project.check(); err != nil {
		return nil, err
	}
	if sp.Project != nil && typ != "number" && typ != "bar" && typ != "line" {
		return nil, fmt.Errorf("only line, bar and number widgets can show a projection")
	}
	if len(sp.Targets) > 0 && typ != "bar" && typ != "line" {
		return nil, fmt.Errorf("only line and bar charts can show target lines")
	}
	if (typ == "number" || typ == "table") && (sp.Of == "percent_bar" || sp.Of == "progress") {
		if sp.Project != nil {
			return nil, fmt.Errorf("a projection needs a time series, not parts of a whole")
		}
		return shapeFromParts(w, sp, typ, res, cur)
	}
	switch typ {
	case "number":
		if sp.Project != nil {
			return shapeProjectedNumber(w, sp, res, cur)
		}
		value := "—"
		if len(res.Rows) > 0 && len(res.Columns) > 0 {
			value = formatCell(res.Rows[0][0], sp.format(res.Columns[0]), cur)
		}
		caption := sp.Caption
		if sp.UsesDates() && win != nil && win.Label != "" {
			caption = strings.TrimPrefix(caption+" · "+win.Label, " · ")
		}
		w.Data = map[string]any{"value": value, "caption": caption}
	case "bar", "line":
		labels, series, format, err := chartSeries(sp, typ, res)
		if err != nil {
			return nil, err
		}
		if sp.Project != nil {
			if labels, series, err = sp.Project.projectChart(typ, labels, series); err != nil {
				return nil, err
			}
		}
		d := map[string]any{"labels": labels, "series": series, "format": format}
		if sp.extra != nil && len(sp.extra.targets) > 0 {
			d["targets"] = sp.extra.targets
		}
		if typ == "bar" && sp.Stacked && len(series) > 1 {
			d["stacked"] = true
		}
		w.Data = d
	case "progress":
		return shapeProgress(w, sp, res, cur)
	case "percent_bar":
		return shapePercentBar(w, sp, res, cur)
	case "pie":
		if len(res.Columns) < 2 {
			return nil, fmt.Errorf("a pie chart needs a label column and a value column")
		}
		var labels []string
		var values []float64
		for _, row := range res.Rows {
			if len(labels) >= 12 {
				break
			}
			v, _ := cellNumber(row[1])
			labels = append(labels, cellText(row[0]))
			values = append(values, math.Max(v, 0))
		}
		w.Data = map[string]any{"labels": labels, "values": values, "format": chartFormat(sp.format(res.Columns[1]))}
	case "table":
		cols := make([]string, len(res.Columns))
		for j, c := range res.Columns {
			cols[j] = sp.heading(c)
		}
		rows := [][]string{}
		for _, row := range res.Rows {
			if len(rows) >= 50 {
				break
			}
			cells := make([]string, len(row))
			for j, cell := range row {
				cells[j] = formatCell(cell, sp.format(res.Columns[j]), cur)
			}
			rows = append(rows, cells)
		}
		w.Data = map[string]any{"columns": cols, "rows": rows}
	case "transactions":
		idx := map[string]int{}
		for j, c := range res.Columns {
			idx[strings.ToLower(c)] = j
		}
		get := func(row []any, names ...string) any {
			for _, n := range names {
				if j, ok := idx[n]; ok {
					return row[j]
				}
			}
			return nil
		}
		txs := []map[string]any{}
		for _, row := range res.Rows {
			if len(txs) >= 50 {
				break
			}
			amount, _ := cellNumber(get(row, "amount_minor", "amount"))
			typ := cellText(get(row, "type"))
			if typ != "income" && typ != "transfer" && typ != "return" {
				typ = "expense"
			}
			currency := cellText(get(row, "currency"))
			if currency == "" {
				currency = cur
			}
			txs = append(txs, map[string]any{
				"date":         truncateChars(cellText(get(row, "date")), 10),
				"description":  truncateChars(cellText(get(row, "description", "merchant")), 80),
				"category":     truncateChars(cellText(get(row, "category")), 40),
				"amount_minor": int64(amount),
				"currency":     currency,
				"type":         typ,
			})
		}
		w.Data = map[string]any{"transactions": txs}
	default:
		return nil, fmt.Errorf("unknown widget type %q", typ)
	}
	return w, nil
}

// shapeProjectedNumber shows where a number widget's series ends up: its
// rows are label, value, oldest first, as for a line chart, and the value
// shown is the projection's last.
func shapeProjectedNumber(w *widgets.Widget, sp *Spec, res *QueryResult, cur string) (*widgets.Widget, error) {
	if len(res.Columns) < 2 {
		return nil, fmt.Errorf("a projected number needs a series: a date label column and a value column")
	}
	if len(res.Rows) == 0 {
		w.Data = map[string]any{"value": "—", "caption": sp.Caption}
		return w, nil
	}
	labels := make([]string, len(res.Rows))
	vals := make([]*float64, len(res.Rows))
	for i, row := range res.Rows {
		labels[i] = cellText(row[0])
		if v, ok := cellNumber(row[1]); ok {
			vals[i] = &v
		}
	}
	value, until, err := sp.Project.projectNumber(labels, vals)
	if err != nil {
		return nil, err
	}
	caption := strings.TrimPrefix(sp.Caption+" · projected to "+until, " · ")
	w.Data = map[string]any{"value": formatCell(value, sp.format(res.Columns[1]), cur), "caption": caption}
	return w, nil
}

// chartSeries shapes a bar or line chart's result: one row per label with a
// column per series, or, when the spec names a series column, rows of label,
// series and value, pivoted to a series per distinct value.
func chartSeries(sp *Spec, typ string, res *QueryResult) ([]string, []map[string]any, string, error) {
	if sp.Series == "" {
		if len(res.Columns) < 2 {
			return nil, nil, "", fmt.Errorf("a %s chart needs a label column and at least one value column", typ)
		}
		labels := make([]string, len(res.Rows))
		for i, row := range res.Rows {
			labels[i] = cellText(row[0])
		}
		var series []map[string]any
		for j := 1; j < len(res.Columns) && len(series) < maxChartSeries; j++ {
			vals := make([]float64, len(res.Rows))
			for i, row := range res.Rows {
				vals[i], _ = cellNumber(row[j])
			}
			series = append(series, map[string]any{"name": sp.label(res.Columns[j]),
				"color": widgets.PaletteAt(j - 1), "values": vals})
		}
		return labels, series, chartFormat(sp.format(res.Columns[1])), nil
	}

	by := -1
	for j, c := range res.Columns {
		if strings.EqualFold(c, sp.Series) {
			by = j
		}
	}
	if by < 0 {
		return nil, nil, "", fmt.Errorf("series column %q is not in the result (columns: %s)", sp.Series, strings.Join(res.Columns, ", "))
	}
	var rest []int
	for j := range res.Columns {
		if j != by {
			rest = append(rest, j)
		}
	}
	if len(rest) != 2 {
		return nil, nil, "", fmt.Errorf("a %s chart with a series column needs exactly three columns: label, series and value", typ)
	}
	lc, vc := rest[0], rest[1]

	// Labels and series keep the order they first appear in, so the
	// query's ORDER BY decides both.
	var labels, names []string
	labelAt, nameAt := map[string]int{}, map[string]int{}
	cells := map[[2]int]float64{}
	for _, row := range res.Rows {
		l, n := cellText(row[lc]), cellText(row[by])
		if n == "" {
			n = "(none)"
		}
		li, ok := labelAt[l]
		if !ok {
			li = len(labels)
			labelAt[l] = li
			labels = append(labels, l)
		}
		ni, ok := nameAt[n]
		if !ok {
			ni = len(names)
			nameAt[n] = ni
			names = append(names, n)
		}
		v, _ := cellNumber(row[vc])
		cells[[2]int{ni, li}] += v
	}

	carry := strings.EqualFold(sp.Fill, "previous")
	vals := make([][]*float64, len(names))
	weight := make([]float64, len(names))
	for ni := range names {
		vals[ni] = make([]*float64, len(labels))
		var last *float64
		for li := range labels {
			if v, ok := cells[[2]int{ni, li}]; ok {
				last = &v
				weight[ni] += math.Abs(v)
			} else if !carry {
				zero := 0.0
				last = &zero
			}
			vals[ni][li] = last
		}
	}

	// Too many to tell apart: keep the largest, add up the rest as Other.
	keep := make([]int, len(names))
	for i := range keep {
		keep[i] = i
	}
	var other []*float64
	if len(names) > maxChartSeries {
		sort.SliceStable(keep, func(a, b int) bool { return weight[keep[a]] > weight[keep[b]] })
		other = make([]*float64, len(labels))
		for _, ni := range keep[maxChartSeries-1:] {
			for li, v := range vals[ni] {
				if v != nil {
					sum := *v
					if other[li] != nil {
						sum += *other[li]
					}
					other[li] = &sum
				}
			}
		}
		keep = keep[:maxChartSeries-1]
		sort.Ints(keep)
	}
	var series []map[string]any
	for i, ni := range keep {
		series = append(series, map[string]any{"name": names[ni], "color": widgets.PaletteAt(i), "values": vals[ni]})
	}
	if other != nil {
		series = append(series, map[string]any{"name": "Other", "color": widgets.PaletteAt(len(series)), "values": other})
	}
	return labels, series, chartFormat(sp.format(res.Columns[vc])), nil
}

// checkSpec catches what would run but show wrongly: a numeric column with
// no format would print pence as pounds, or a ratio as 0.2.
func checkSpec(sp *Spec, typ string, res *QueryResult) error {
	if typ == "transactions" || res == nil || len(res.Rows) == 0 {
		return nil
	}
	first, last := 0, len(res.Columns)
	if typ == "bar" || typ == "line" || typ == "pie" || typ == "progress" || typ == "percent_bar" || (typ == "number" && sp.Project != nil) {
		first = 1
	}
	if typ == "percent_bar" {
		last = min(last, 2) // a total shares the value's format
	}
	var missing []string
	for j := first; j < last; j++ {
		if _, ok := cellNumber(res.Rows[0][j]); ok && sp.format(res.Columns[j]) == "" {
			missing = append(missing, res.Columns[j])
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("give a format (money, percent or number) for column(s) %s", strings.Join(missing, ", "))
	}
	return nil
}

// yearInLabel finds a year ("2026") or tax year ("2026/27") in a label.
var yearInLabel = regexp.MustCompile(`\b(19|20)\d\d(/\d\d)?\b`)

// labelsFollowSQL refuses a title or caption naming a year the widget's
// SQL doesn't: a pinned widget works its period out afresh each time (from
// today, or the period being viewed), so the label would go stale.
func labelsFollowSQL(title, caption, query string) error {
	for _, label := range []string{title, caption} {
		for _, y := range yearInLabel.FindAllString(label, -1) {
			if !strings.Contains(query, y[:4]) {
				return fmt.Errorf("%q names %s but the sql doesn't: it works out its period each time it runs, so the label "+
					"would be wrong once the year changes. Name the period as the sql does (\"this tax year\", \"this year\", "+
					"\"this month\") or leave it out", label, y)
			}
		}
	}
	return nil
}

func chartFormat(f string) string {
	switch f {
	case "percent", "number":
		return f
	}
	return "money"
}

func formatCell(v any, format, currency string) string {
	if v == nil {
		return "—"
	}
	n, isNum := cellNumber(v)
	if !isNum {
		return cellText(v)
	}
	switch format {
	case "money":
		return money.Format(int64(math.Round(n)), currency)
	case "percent":
		return formatPercent(n)
	case "number":
		return formatNumber(n)
	}
	return cellText(v)
}

func formatPercent(ratio float64) string {
	p := ratio * 100
	if math.Abs(p) >= 10 {
		return strconv.FormatFloat(math.Round(p), 'f', 0, 64) + "%"
	}
	return strings.TrimSuffix(strconv.FormatFloat(math.Round(p*10)/10, 'f', 1, 64), ".0") + "%"
}

func formatNumber(n float64) string {
	if n == math.Trunc(n) && math.Abs(n) < 1e15 {
		neg := n < 0
		s := groupThousands(strconv.FormatInt(int64(math.Abs(n)), 10))
		if neg {
			return "-" + s
		}
		return s
	}
	return strconv.FormatFloat(math.Round(n*100)/100, 'f', -1, 64)
}

func groupThousands(digits string) string {
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

func cellNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case int:
		return float64(n), true
	}
	return 0, false
}

func cellText(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}
