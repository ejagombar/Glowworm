package imports

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"fmt"
	"slices"

	"github.com/ejagombar/Glowworm/internal/importer"
)

// UploadCSVs builds one ordinary CSV so detection, saved account selection,
// mapping, review and confirmation all use the single-statement path.
func (s *Service) UploadCSVs(files []NamedFile, accountID *string) (*Batch, error) {
	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	var header []string
	var delimiter string
	seen := make(map[[32]byte]bool)
	rows := 0
	for i, file := range files {
		if importer.Sniff(file.Name, file.Data) != importer.KindCSV {
			return nil, &ValidationError{Message: "Upload matching CSV statements together, or upload PDFs together. Other file types must be imported individually."}
		}
		if why := importer.Unsupported(importer.KindCSV, file.Data); why != "" {
			return nil, &ValidationError{Message: why}
		}
		hash := sha256.Sum256(file.Data)
		if seen[hash] {
			return nil, &ValidationError{Message: "The same statement was selected twice. Remove the duplicate and try again."}
		}
		seen[hash] = true
		table, delim, err := importer.ReadStatementCSV(file.Data)
		if err != nil {
			return nil, &ValidationError{Message: fmt.Sprintf("Could not combine %s: %v.", file.Name, err)}
		}
		if i == 0 {
			header, delimiter = normHeaders(table[0]), delim
			writer.Comma = rune(delim[0])
			if err := writer.Write(table[0]); err != nil {
				return nil, err
			}
		} else if delimiter != delim || !slices.Equal(header, normHeaders(table[0])) {
			return nil, &ValidationError{Message: fmt.Sprintf("%s has a different format from %s. Use CSVs with the same separator and columns in the same order.", file.Name, files[0].Name)}
		}
		for _, row := range table[1:] {
			if len(row) != len(header) {
				return nil, &ValidationError{Message: fmt.Sprintf("%s has rows that don't match its columns. Import it separately.", file.Name)}
			}
			if err := writer.Write(row); err != nil {
				return nil, err
			}
			rows++
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	// Delimiter and preamble detection run again when the stored file is staged.
	table, delim, err := importer.ReadCSV(buf.Bytes())
	if err != nil || len(table) != rows+1 || delim != delimiter || !slices.Equal(header, normHeaders(table[0])) {
		return nil, &ValidationError{Message: "Could not combine these CSVs reliably. Import them separately."}
	}
	return s.Upload(fmt.Sprintf("%d statements.csv", len(files)), buf.Bytes(), accountID)
}
