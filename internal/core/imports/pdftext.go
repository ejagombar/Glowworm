package imports

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/ledongthuc/pdf"
)

// pdfTextError is a PDF whose text couldn't be read out, said for the user.
type pdfTextError struct{ msg string }

func (e *pdfTextError) Error() string { return e.msg }

// maxPDFText caps the text sent for one statement: far more than any
// statement holds, short of a file that isn't one.
const maxPDFText = 400_000

// pdfText is the text of a PDF, a line per row of text as laid out on the
// page, for models that can't read PDFs themselves. A scan has no text to
// read: that needs a model that reads PDFs.
func pdfText(data []byte) (text string, err error) {
	defer func() {
		// The reader panics on some malformed files.
		if r := recover(); r != nil {
			text, err = "", &pdfTextError{"The PDF couldn't be opened to read its text."}
		}
	}()
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "encrypt") {
			return "", &pdfTextError{"The PDF is password protected. Save a copy without the password and import that."}
		}
		return "", &pdfTextError{"The PDF couldn't be opened to read its text."}
	}
	var b strings.Builder
	words := 0
	for i := 1; i <= r.NumPage(); i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		rows, err := p.GetTextByRow()
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "--- Page %d\n", i)
		for _, row := range rows {
			var parts []string
			for _, w := range row.Content {
				if s := strings.TrimSpace(w.S); s != "" {
					parts = append(parts, s)
				}
			}
			if len(parts) == 0 {
				continue
			}
			line := strings.Join(parts, " ")
			words += len(strings.Fields(line))
			b.WriteString(line)
			b.WriteByte('\n')
		}
		if b.Len() > maxPDFText {
			return "", &pdfTextError{"The PDF holds far more text than a statement would."}
		}
	}
	if words < 5 {
		return "", &pdfTextError{"The PDF has no text to read: it may be a scan. Choose a PDF import model that reads PDFs themselves in Settings → AI."}
	}
	return b.String(), nil
}
