package query

import (
	"embed"
	"encoding/csv"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"modernc.org/sqlite/vtab"

	"github.com/ejagombar/Glowworm/internal/core/ledger"
)

// References are notes the query assistant reads when a question needs
// them (read_reference), kept out of its prompt otherwise. uk_rules.csv is
// the UK allowances by tax year, which queries read as the uk_rules table.
//
//go:embed reference/*.md reference/uk_rules.csv
var referenceFS embed.FS

// reference is one note: its name, what it covers (shown in the prompt)
// and its file.
type reference struct {
	name, about, file string
	// when matches a question the note is sent with, without waiting to
	// be asked for: smaller models don't reliably ask.
	when *regexp.Regexp
}

var references = []reference{
	{"uk-savings", "UK ISAs, Lifetime ISAs, pensions and savings tax: what counts towards each allowance, tax years, " +
		"and how to work out money paid in from these tables (read it for any question about ISAs, pensions, " +
		"allowances, tax years or tax on savings)", "reference/uk-savings.md",
		regexp.MustCompile(`(?i)\b(isas?|lisa|lifetime isa|junior isa|pensions?|sipp|allowances?|tax[- ]years?|tax[- ]free|taxe?s?|taxed|cgt|capital gains|relief)\b`)},
}

// referenceList is the notes for the prompt, one line each.
func referenceList() string {
	var lines []string
	for _, r := range references {
		lines = append(lines, "- "+r.name+": "+r.about)
	}
	return strings.Join(lines, "\n")
}

// notesFor are the notes a question needs, to send with it, and their
// names.
func notesFor(question string) (string, []string) {
	var b strings.Builder
	var names []string
	for _, r := range references {
		if r.when == nil || !r.when.MatchString(question) {
			continue
		}
		text, err := readReference(r.name)
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "REFERENCE %s (already read for you):\n%s\n\n", r.name, text)
		names = append(names, r.name)
	}
	return b.String(), names
}

// readReference is the note called name.
func readReference(name string) (string, error) {
	var names []string
	for _, r := range references {
		if r.name == strings.TrimSpace(name) {
			b, err := referenceFS.ReadFile(r.file)
			return string(b), err
		}
		names = append(names, r.name)
	}
	return "", fmt.Errorf("no reference %q (there are: %s)", name, strings.Join(names, ", "))
}

// ukRule is one rule's figure for one tax year.
type ukRule struct {
	year        int // the year the tax year starts in
	rule        string
	amount      *int64
	rate        *float64
	description string
}

var (
	ukRulesOnce sync.Once
	ukRules     []ukRule
	ukRulesErr  error
)

// loadUKRules reads uk_rules.csv: a row per rule and span of tax years.
func loadUKRules() ([]ukRule, error) {
	ukRulesOnce.Do(func() {
		f, err := referenceFS.Open("reference/uk_rules.csv")
		if err != nil {
			ukRulesErr = err
			return
		}
		defer func() { _ = f.Close() }()
		recs, err := csv.NewReader(f).ReadAll()
		if err != nil {
			ukRulesErr = err
			return
		}
		for i, rec := range recs {
			if i == 0 {
				continue
			}
			if len(rec) != 6 {
				ukRulesErr = fmt.Errorf("uk_rules.csv line %d: %d fields", i+1, len(rec))
				return
			}
			from, err1 := strconv.Atoi(rec[1])
			to, err2 := strconv.Atoi(rec[2])
			if err1 != nil || err2 != nil || to < from {
				ukRulesErr = fmt.Errorf("uk_rules.csv line %d: bad years", i+1)
				return
			}
			r := ukRule{rule: rec[0], description: rec[5]}
			if rec[3] != "" {
				n, err := strconv.ParseInt(rec[3], 10, 64)
				if err != nil {
					ukRulesErr = fmt.Errorf("uk_rules.csv line %d: %w", i+1, err)
					return
				}
				r.amount = &n
			}
			if rec[4] != "" {
				x, err := strconv.ParseFloat(rec[4], 64)
				if err != nil {
					ukRulesErr = fmt.Errorf("uk_rules.csv line %d: %w", i+1, err)
					return
				}
				r.rate = &x
			}
			for y := from; y <= to; y++ {
				r.year = y
				ukRules = append(ukRules, r)
			}
		}
		sort.SliceStable(ukRules, func(i, j int) bool {
			if ukRules[i].rule != ukRules[j].rule {
				return ukRules[i].rule < ukRules[j].rule
			}
			return ukRules[i].year < ukRules[j].year
		})
	})
	return ukRules, ukRulesErr
}

// taxYear names the UK tax year starting in April of y, and its first and
// last days.
func taxYear(y int) (name, start, end string) {
	return fmt.Sprintf("%d/%02d", y, (y+1)%100), fmt.Sprintf("%d-04-06", y), fmt.Sprintf("%d-04-05", y+1)
}

// uk_rules: UK allowances and rates by tax year, from uk_rules.csv.
var ukRulesTable = &derivedTable{
	columns: []string{"tax_year TEXT", "start_date TEXT", "end_date TEXT", "rule TEXT",
		"amount_minor INTEGER", "rate REAL", "description TEXT"},
	filterable: map[int]bool{3: true},
	rows: func(_ *ledger.Book, f filters) [][]vtab.Value {
		rules, err := loadUKRules()
		if err != nil {
			return nil
		}
		want, only := f.eq(3)
		var out [][]vtab.Value
		for _, r := range rules {
			if only && r.rule != want {
				continue
			}
			name, start, end := taxYear(r.year)
			var amount, rate vtab.Value
			if r.amount != nil {
				amount = *r.amount
			}
			if r.rate != nil {
				rate = *r.rate
			}
			out = append(out, []vtab.Value{name, start, end, r.rule, amount, rate, r.description})
		}
		return out
	},
}
