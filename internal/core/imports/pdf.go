package imports

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/ejagombar/Glowworm/internal/ai"
	"github.com/ejagombar/Glowworm/internal/importer"
	"github.com/ejagombar/Glowworm/internal/util"
)

// PDF statements are read by an AI model that reads PDFs (DocProvider). One
// import can hold several, a month's statement each, say: they're kept
// together as a zip in the batch's file, and each is read into rows of one
// table with fixed columns. From there the import goes the way a CSV's does:
// staged, categorised and reviewed.

// NamedFile is one uploaded file.
type NamedFile struct {
	Name string
	Data []byte
}

// PDFStatement is how reading one PDF went: the rows found and, when the
// statement shows its opening and closing balances, whether the rows add up
// to the difference. Amounts are decimal strings in the statement's currency.
type PDFStatement struct {
	File        string `json:"file"`
	Rows        int    `json:"rows"`
	PeriodStart string `json:"period_start,omitempty"`
	PeriodEnd   string `json:"period_end,omitempty"`
	Currency    string `json:"currency,omitempty"`
	Opening     string `json:"opening,omitempty"`
	Closing     string `json:"closing,omitempty"`
	Sum         string `json:"sum,omitempty"`
	// Mismatch: the rows don't add up to closing − opening; Difference is
	// by how much (closing − opening − sum).
	Mismatch   bool   `json:"mismatch,omitempty"`
	Difference string `json:"difference,omitempty"`
	Error      string `json:"error,omitempty"`
}

// The columns every PDF's rows are put in, and the mapping that reads them.
var pdfHeader = []string{"Date", "Description", "Amount", "Currency", "Original amount", "Original currency", "Statement", "Type"}

// pdfKinds are the types the model gives a savings or investment
// statement's rows (see the statement_extraction prompt), and what each is.
var pdfKinds = map[string]string{
	"deposit": importer.KindDeposit, "withdrawal": importer.KindWithdrawal, "dividend": importer.KindDividend,
	"interest": importer.KindInterest, "fee": importer.KindFee, "trade": importer.KindSkip,
}

func pdfMapping() *importer.Mapping {
	return &importer.Mapping{
		Kind: importer.KindPDF, HasHeader: true, DateFormat: "2006-01-02", Confidence: 1,
		Columns: []importer.ColumnMap{
			{Source: "Date", Role: importer.RoleDate, DateFormat: "2006-01-02"},
			{Source: "Description", Role: importer.RoleDesc},
			{Source: "Amount", Role: importer.RoleAmount},
			{Source: "Currency", Role: importer.RoleCurrency},
			{Source: "Original amount", Role: importer.RoleOrigAmount},
			{Source: "Original currency", Role: importer.RoleOrigCurrency},
			{Source: "Statement", Role: importer.RoleIgnore},
			{Source: "Type", Role: importer.RoleTypeHint},
		},
		Kinds: pdfKinds,
	}
}

// ErrNoPDFModel: no AI model is set up to read PDFs with.
var ErrNoPDFModel = &ValidationError{Message: "Reading PDF statements needs an AI model. Set one up in Settings → AI."}

// UploadPDFs starts an import of one or more PDF statements. They're read
// by ExtractPDFs, which the page runs next so it can show the progress.
func (s *Service) UploadPDFs(files []NamedFile, accountID *string) (*Batch, error) {
	if len(files) == 0 {
		return nil, &ValidationError{Message: "No files provided"}
	}
	if s.DocProvider == nil {
		return nil, ErrNoPDFModel
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	seen := map[string]int{}
	for _, f := range files {
		if len(f.Data) == 0 {
			return nil, &ValidationError{Message: fmt.Sprintf("%s is empty.", f.Name)}
		}
		if importer.Sniff(f.Name, f.Data) != importer.KindPDF || !bytes.HasPrefix(f.Data, []byte("%PDF")) {
			return nil, &ValidationError{Message: fmt.Sprintf("%s isn't a PDF. Import PDFs together, and other files one at a time.", f.Name)}
		}
		name := zipName(seen, f.Name)
		// A fixed time, so the same PDFs make the same zip (and hash).
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)})
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(f.Data); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	var prior string
	if err := s.DB.QueryRow(`SELECT b.status FROM import_batches b WHERE b.sha256 = ? AND b.status = 'confirmed'
		AND EXISTS (SELECT 1 FROM transactions t WHERE t.import_batch_id = b.id AND t.deleted_at IS NULL) LIMIT 1`, sha).Scan(&prior); err == nil {
		return nil, ErrDuplicateFile
	}
	filename := names[0]
	if len(names) > 1 {
		filename = fmt.Sprintf("%d PDF statements", len(names))
	}
	det := &Detection{Kind: string(importer.KindPDF), Files: names}
	detJSON, _ := json.Marshal(det)
	id := util.NewID()
	err := s.DB.WithTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO import_batches (id, filename, size_bytes, sha256, mime, account_id, status, detection, created_at)
			VALUES (?,?,?,?,?,?,?,?,?)`,
			id, filename, int64(len(data)), sha, string(importer.KindPDF), nullStr(accountID), "detecting", string(detJSON), util.NowStr()); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO import_files (batch_id, content) VALUES (?,?)`, id, data)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(id)
}

// pdfReadTimeout is how long one PDF may take to read; a long statement
// can take a model a minute or two, and a local model far longer.
const pdfReadTimeout = 10 * time.Minute

// ExtractPDFs reads each PDF of a batch with the AI, a few at a time,
// reporting each one as it starts and finishes ("pdf_start", "pdf_done",
// "pdf_failed"), then stages the rows for review as a CSV's would be. A PDF
// that can't be read is noted against it; the import fails only when none
// could be.
//
// The reading isn't stopped by ctx: a page closed part way doesn't waste
// what's been paid for, and the import is ready for review when it's opened
// again. A second call while one is reading waits for it (or for ctx).
func (s *Service) ExtractPDFs(ctx context.Context, batchID string, progress func(Progress)) (*Batch, error) {
	s.pdfMu.Lock()
	if running, ok := s.pdfRunning[batchID]; ok {
		s.pdfMu.Unlock()
		select {
		case <-running:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return s.Get(batchID)
	}
	if s.pdfRunning == nil {
		s.pdfRunning = map[string]chan struct{}{}
	}
	done := make(chan struct{})
	s.pdfRunning[batchID] = done
	s.pdfMu.Unlock()
	defer func() {
		s.pdfMu.Lock()
		delete(s.pdfRunning, batchID)
		s.pdfMu.Unlock()
		close(done)
	}()
	return s.extractPDFs(batchID, progress)
}

func (s *Service) extractPDFs(batchID string, progress func(Progress)) (*Batch, error) {
	batch, err := s.getBatch(batchID)
	if err != nil {
		return nil, err
	}
	if batch.Mime != string(importer.KindPDF) {
		return nil, &ValidationError{Message: "This import isn't of PDFs"}
	}
	if batch.Status != "detecting" {
		return s.Get(batchID) // read already (a reload of the page, say)
	}
	provider := s.DocProvider
	if provider == nil {
		return nil, ErrNoPDFModel
	}
	var data []byte
	if err := s.DB.QueryRow(`SELECT content FROM import_files WHERE batch_id = ?`, batchID).Scan(&data); err != nil {
		return nil, err
	}
	files, err := unzipPDFs(data)
	if err != nil {
		return s.markFailed(batchID, "Couldn't open the uploaded PDFs.")
	}
	det := &Detection{}
	if batch.Detection != nil {
		_ = json.Unmarshal([]byte(*batch.Detection), det)
	}
	det.Kind = string(importer.KindPDF)
	total := len(files)
	results := make([]pdfResult, total)
	var mu sync.Mutex
	report := func(p Progress) {
		mu.Lock()
		defer mu.Unlock()
		if progress != nil {
			progress(p)
		}
	}
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i, f := range files {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			report(Progress{Phase: "pdf_start", Index: i, Total: total, Message: f.Name})
			results[i] = readPDF(provider, s.DocReadsPDF, f)
			if e := results[i].statement.Error; e != "" {
				report(Progress{Phase: "pdf_failed", Index: i, Total: total, Message: f.Name + ": " + e})
			} else {
				report(Progress{Phase: "pdf_done", Index: i, Total: total, Rows: results[i].statement.Rows, Message: f.Name})
			}
		}()
	}
	wg.Wait()
	table := [][]string{pdfHeader}
	det.Statements = make([]PDFStatement, 0, total)
	var failed []string
	for _, r := range results {
		det.Statements = append(det.Statements, r.statement)
		table = append(table, r.rows...)
		if r.statement.Error != "" {
			failed = append(failed, r.statement.File+": "+r.statement.Error)
		}
	}
	if len(table) == 1 {
		msg := "No transactions were found in the PDF."
		if len(failed) > 0 {
			msg = "Couldn't read the PDF: " + strings.Join(failed, "; ")
		}
		if err := s.storeDetection(batchID, det); err != nil {
			return nil, err
		}
		return s.markFailed(batchID, msg)
	}
	det.Extracted = table
	m := pdfMapping()
	det.Columns, det.HasHeader, det.DateFormat, det.Confidence = m.Columns, true, m.DateFormat, 1
	return s.applyMapping(batchID, m, nil, nil, det)
}

type pdfResult struct {
	statement PDFStatement
	rows      [][]string
}

func unzipPDFs(data []byte) ([]NamedFile, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	out := make([]NamedFile, 0, len(zr.File))
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, NamedFile{Name: zf.Name, Data: b})
	}
	return out, nil
}

// pdfReply is what the model sends back for one statement. Each transaction
// is [date, description, amount, original amount, original currency, type],
// amounts as decimal strings, so a long statement fits the reply.
type pdfReply struct {
	Statement struct {
		Institution string      `json:"institution"`
		Currency    string      `json:"currency"`
		PeriodStart string      `json:"period_start"`
		PeriodEnd   string      `json:"period_end"`
		Opening     json.Number `json:"opening_balance"`
		Closing     json.Number `json:"closing_balance"`
	} `json:"statement"`
	Transactions [][]any `json:"transactions"`
}

// readPDF has the model read one statement. A model that reads PDFs is
// sent the file; any other is sent the text read out of it, as is one that
// turns the file down after all.
func readPDF(provider ai.Provider, readsPDF bool, f NamedFile) pdfResult {
	st := PDFStatement{File: f.Name}
	req := func(withFile bool) (string, error) {
		r := &ai.StructuredRequest{
			Capability: "statement_extraction",
			PromptJSON: map[string]any{"filename": f.Name},
			MaxTokens:  8192,
			Timeout:    pdfReadTimeout,
		}
		if withFile {
			r.Files = []ai.File{{Name: f.Name, MIME: "application/pdf", Data: f.Data}}
		} else {
			text, err := pdfText(f.Data)
			if err != nil {
				return "", err
			}
			r.PromptJSON["statement_text"] = text
		}
		out, _, err := provider.CompleteStructured(r)
		return out, err
	}
	out, err := req(readsPDF)
	if readsPDF && refusedFile(err) {
		out, err = req(false)
	}
	if err != nil {
		var te *pdfTextError
		if errors.As(err, &te) {
			st.Error = te.Error()
			return pdfResult{statement: st}
		}
		e := ai.Explain(err)
		st.Error = e.Summary
		if e.Detail != "" {
			st.Error += " " + e.Detail
		}
		return pdfResult{statement: st}
	}
	rows, st, err := parsePDFReply(out, f.Name)
	if err != nil {
		st.Error = "The model's reply couldn't be read: " + err.Error()
		return pdfResult{statement: st}
	}
	return pdfResult{statement: st, rows: rows}
}

// parsePDFReply turns the model's reply into table rows (pdfHeader's
// columns) and checks them against the statement's balances.
func parsePDFReply(out, file string) ([][]string, PDFStatement, error) {
	st := PDFStatement{File: file}
	dec := json.NewDecoder(strings.NewReader(out))
	dec.UseNumber()
	var rep pdfReply
	if err := dec.Decode(&rep); err != nil {
		return nil, st, err
	}
	cc := strings.ToUpper(strings.TrimSpace(rep.Statement.Currency))
	st.Currency, st.PeriodStart, st.PeriodEnd = cc, rep.Statement.PeriodStart, rep.Statement.PeriodEnd
	sum := new(big.Rat)
	var rows [][]string
	for i, t := range rep.Transactions {
		cell := func(j int) string {
			if j >= len(t) || t[j] == nil {
				return ""
			}
			return strings.TrimSpace(fmt.Sprint(t[j]))
		}
		date, desc, amount := cell(0), cell(1), cell(2)
		if _, err := time.Parse("2006-01-02", date); err != nil {
			return nil, st, fmt.Errorf("transaction %d has the date %q", i+1, date)
		}
		amt, ok := new(big.Rat).SetString(strings.ReplaceAll(amount, ",", ""))
		if !ok {
			return nil, st, fmt.Errorf("transaction %d has the amount %q", i+1, amount)
		}
		sum.Add(sum, amt)
		if desc == "" {
			desc = "(no description)"
		}
		orig, origCC := cell(3), strings.ToUpper(cell(4))
		if orig == "" || origCC == "" || origCC == cc {
			orig, origCC = "", ""
		}
		typ := strings.ToLower(cell(5))
		if _, ok := pdfKinds[typ]; !ok {
			typ = ""
		}
		rows = append(rows, []string{date, desc, amt.FloatString(2), cc, orig, origCC, file, typ})
	}
	st.Rows = len(rows)
	st.Sum = sum.FloatString(2)
	opening, okO := new(big.Rat).SetString(rep.Statement.Opening.String())
	closing, okC := new(big.Rat).SetString(rep.Statement.Closing.String())
	if okO && okC && rep.Statement.Opening != "" && rep.Statement.Closing != "" {
		st.Opening, st.Closing = opening.FloatString(2), closing.FloatString(2)
		diff := new(big.Rat).Sub(closing, opening)
		diff.Sub(diff, sum)
		if d := diff.FloatString(2); d != "0.00" && d != "-0.00" {
			st.Mismatch, st.Difference = true, d
		}
	}
	return rows, st, nil
}

// pdfTable is a PDF import's rows, as read when it was uploaded.
func pdfTable(det *Detection) ([][]string, error) {
	if det == nil || len(det.Extracted) < 2 {
		return nil, &ValidationError{Message: "This PDF import has no rows to read; upload the PDFs again."}
	}
	return det.Extracted, nil
}

// refusedFile is a provider turning down the request itself (a model the
// heuristics took for one that reads PDFs, say) rather than failing.
func refusedFile(err error) bool {
	var u *ai.ErrUnavailable
	if !errors.As(err, &u) {
		return false
	}
	switch u.Status {
	case 400, 404, 413, 415, 422:
		return true
	}
	return false
}

// zipName is a PDF's name in the zip, each once: a repeat becomes
// "2-a.pdf", or the next number free if a file already has that name.
func zipName(seen map[string]int, raw string) string {
	base := path.Base(strings.ReplaceAll(raw, "\\", "/"))
	name := base
	for n := 2; seen[name] > 0; n++ {
		name = fmt.Sprintf("%d-%s", n, base)
	}
	seen[name]++
	return name
}
