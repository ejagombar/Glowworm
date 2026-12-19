package holdings

import (
	"database/sql"
	"strings"
	"unicode"
)

// Querier runs queries, in a transaction or not.
type Querier interface {
	QueryRow(query string, args ...any) *sql.Row
	Query(query string, args ...any) (*sql.Rows, error)
}

// InUse is an SQL condition on instruments: the investment has a buy, sell
// or recorded holding left, or a dividend linked to it. One whose entries
// have all been deleted or undone isn't offered or matched any more.
const InUse = `(EXISTS (SELECT 1 FROM holding_events e WHERE e.instrument_id = instruments.id AND e.deleted_at IS NULL)
	OR EXISTS (SELECT 1 FROM transactions t WHERE t.instrument_id = instruments.id AND t.deleted_at IS NULL))`

// MatchDividend is the investment a dividend was paid by, however the
// statement it came from was laid out, or ok false when nothing fits
// well enough to link it without asking. Only investments in use (InUse)
// count. In order:
//
//   - the ISIN, then the ticker, when the statement gives them;
//   - an earlier dividend with the same description that's linked (by
//     hand, at an import's review or by any of these), the one paid into
//     the same account first;
//   - an investment of exactly that name;
//   - an investment whose name the description abbreviates ("Murray Int"
//     for "Murray International Trust"), when only one does.
func MatchDividend(q Querier, accountID string, id Ident, description string) (instID string, ok bool, err error) {
	id = id.clean()
	one := func(query string, args ...any) bool {
		e := q.QueryRow(query, args...).Scan(&instID)
		if e != nil && e != sql.ErrNoRows {
			err = e
		}
		return e == nil
	}
	switch {
	case id.ISIN != "" && one(`SELECT id FROM instruments WHERE isin = ? AND `+InUse+` ORDER BY created_at LIMIT 1`, id.ISIN):
	case id.Ticker != "" && one(`SELECT id FROM instruments WHERE ticker = ? COLLATE NOCASE AND `+InUse+` ORDER BY created_at LIMIT 1`, id.Ticker):
	case description != "" && one(`SELECT t.instrument_id FROM transactions t JOIN instruments i ON i.id = t.instrument_id
		WHERE t.kind = 'dividend' AND t.deleted_at IS NULL AND t.description = ? COLLATE NOCASE
		ORDER BY t.account_id = ? DESC, t.date DESC LIMIT 1`, strings.TrimSpace(description), accountID):
	case description != "" && one(`SELECT id FROM instruments WHERE name = ? COLLATE NOCASE AND `+InUse+` ORDER BY created_at LIMIT 1`, strings.TrimSpace(description)):
	default:
		if err != nil {
			return "", false, err
		}
		return abbreviated(q, description)
	}
	return instID, err == nil, err
}

// abbreviated is the one investment whose name description abbreviates.
func abbreviated(q Querier, description string) (string, bool, error) {
	short := nameWords(description, true)
	if len(short) == 0 {
		return "", false, nil
	}
	rows, err := q.Query(`SELECT id, name FROM instruments WHERE ` + InUse)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	var found string
	n := 0
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return "", false, err
		}
		if abbreviates(short, nameWords(name, false)) {
			found = id
			n++
		}
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	return found, n == 1, nil
}

// abbreviates is whether each of short's words starts one of long's, in
// order, the first starting its first: "murray int" for "murray
// international trust", "f c trust" for "f c investment trust".
func abbreviates(short, long []string) bool {
	if len(short) == 0 || len(long) == 0 || !strings.HasPrefix(long[0], short[0]) {
		return false
	}
	j := 1
	for _, w := range short[1:] {
		for j < len(long) && !strings.HasPrefix(long[j], w) {
			j++
		}
		if j == len(long) {
			return false
		}
		j++
	}
	return true
}

// Words statements add around an investment's name for a dividend.
var dividendNoise = map[string]bool{
	"div": true, "divs": true, "dividend": true, "dividends": true, "distribution": true,
	"payment": true, "interim": true, "final": true, "special": true,
}

// nameWords are s's words, lower case; for a description, without the
// words statements add around a name.
func nameWords(s string, description bool) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if description && dividendNoise[w] {
			continue
		}
		out = append(out, w)
	}
	return out
}
