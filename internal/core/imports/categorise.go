package imports

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ejagombar/Glowworm/internal/ai"
	"github.com/ejagombar/Glowworm/internal/core"
	"github.com/ejagombar/Glowworm/internal/core/normalize"
)

// Rows sharing a key must always share a category. Direction is part of the key
// because categories are type-masked.
func GroupKey(desc, dest string, amount int64) string {
	d := normalize.Text(desc)
	if d == "" {
		d = strings.ToLower(strings.TrimSpace(desc))
	}
	// Destinations are often account numbers, which normalize.Text would
	// collapse to "#".
	return typeFor(amount) + "|" + d + "|" + strings.Join(strings.Fields(strings.ToLower(dest)), " ")
}

type Progress struct {
	Phase    string `json:"phase"`
	Index    int    `json:"index,omitempty"`
	Total    int    `json:"total,omitempty"`
	GroupKey string `json:"group_key,omitempty"`
	Rows     int    `json:"rows,omitempty"`

	CategoryID  string  `json:"category_id,omitempty"`
	Category    string  `json:"category,omitempty"`
	Source      string  `json:"source,omitempty"`
	Confidence  float64 `json:"confidence,omitempty"`
	NeedsReview bool    `json:"needs_review,omitempty"`

	SuggestedCategoryID string  `json:"suggested_category_id,omitempty"`
	SuggestedCategory   string  `json:"suggested_category,omitempty"`
	SuggestedConfidence float64 `json:"suggested_confidence,omitempty"`

	Categorised int    `json:"categorised,omitempty"`
	Pending     int    `json:"pending,omitempty"`
	Batches     int    `json:"batches,omitempty"`
	Message     string `json:"message,omitempty"`
}

type stagedGroup struct {
	Key         string
	RowIDs      []string
	Type        string
	Description string
	Destination string
	AmountMinor int64
	Date        string
	CategoryID  string
	Source      string
}

func (s *Service) AIAvailable() bool {
	return s.Cat != nil && s.Cat.Provider != nil
}

func (s *Service) Categorise(ctx context.Context, batchID string, emit func(Progress)) error {
	if err := s.CategoriseLocal(ctx, batchID, emit); err != nil {
		return err
	}
	if s.AIAvailable() {
		if err := s.CategoriseAI(ctx, batchID, emit); err != nil {
			return err
		}
	} else {
		emit(Progress{Phase: "ai_skipped", Message: "AI is not configured"})
	}
	groups, err := s.loadGroups(batchID)
	if err != nil {
		return err
	}
	done, pending := countGroups(groups)
	emit(Progress{Phase: "done", Total: len(groups), Categorised: done, Pending: pending})
	return nil
}

func (s *Service) CategoriseLocal(ctx context.Context, batchID string, emit func(Progress)) error {
	if err := s.requireReview(batchID); err != nil {
		return err
	}
	if s.Cat == nil {
		return &ValidationError{Message: "Categoriser is not configured"}
	}
	groups, err := s.loadGroups(batchID)
	if err != nil {
		return err
	}
	emit(Progress{Phase: "local_start", Total: len(groups)})

	rules, err := s.loadRulesTable()
	if err != nil {
		return err
	}
	examples, err := s.loadExampleCounts()
	if err != nil {
		return err
	}
	cats, err := s.Cat.Categories.List()
	if err != nil {
		return err
	}
	catByID := map[string]*core.Category{}
	for _, c := range cats {
		catByID[c.ID] = c
	}
	localThresh, _, minExamples := s.catThresholds()

	events := make([]Progress, 0, len(groups))
	err = s.DB.WithTx(func(tx *sql.Tx) error {
		for i, g := range groups {
			ev := Progress{Phase: "group", Index: i + 1, Total: len(groups), GroupKey: g.Key, Rows: len(g.RowIDs)}
			if g.Source == core.CategorySourceUser {
				ev.CategoryID, ev.Category, ev.Source = g.CategoryID, nameOf(catByID, g.CategoryID), g.Source
				events = append(events, ev)
				continue
			}
			catID, conf := s.decideLocal(g, rules, examples, catByID, localThresh, minExamples)
			if catID == "" {
				ev.NeedsReview = true
				groups[i].CategoryID, groups[i].Source = "", core.CategorySourceNone
				if err := writeGroup(tx, g.RowIDs, "", core.CategorySourceNone, 0); err != nil {
					return err
				}
			} else {
				ev.CategoryID, ev.Category, ev.Source, ev.Confidence = catID, nameOf(catByID, catID), core.CategorySourceLocal, conf
				groups[i].CategoryID, groups[i].Source = catID, core.CategorySourceLocal
				if err := writeGroup(tx, g.RowIDs, catID, core.CategorySourceLocal, conf); err != nil {
					return err
				}
			}
			events = append(events, ev)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, ev := range events {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		emit(ev)
	}
	done, pending := countGroups(groups)
	emit(Progress{Phase: "local_done", Total: len(groups), Categorised: done, Pending: pending})
	return nil
}

// Small chunks answer quickly and keep replies well under the token limit.
const (
	aiChunkSize   = 5
	aiConcurrency = 4
	// Slow models (reasoning or free-tier) can take well over the provider's
	// 30s default even for a five-item chunk.
	aiChunkTimeout = 90 * time.Second
	// Reasoning models think before answering; at 4000 tokens some ran out
	// and replied with nothing.
	aiChunkMaxTokens = 12000
	// A chunk is asked again for what it didn't answer; the run stops only
	// once several chunks have failed outright, as the provider is then down.
	aiChunkAttempts  = 3
	aiFailedChunkCap = 3
	// aiExamples caps the user's past choices sent with each chunk.
	aiExamples = 60
)

func (s *Service) CategoriseAI(ctx context.Context, batchID string, emit func(Progress)) error {
	if !s.AIAvailable() {
		return &ValidationError{Message: "AI provider is not configured"}
	}
	if err := s.requireReview(batchID); err != nil {
		return err
	}
	groups, err := s.loadGroups(batchID)
	if err != nil {
		return err
	}
	var pending []stagedGroup
	for _, g := range groups {
		if g.CategoryID == "" {
			pending = append(pending, g)
		}
	}
	if len(pending) == 0 {
		emit(Progress{Phase: "ai_skipped", Message: "Nothing left for the AI"})
		return nil
	}
	cats, err := s.Cat.Categories.List()
	if err != nil {
		return err
	}
	catalogue := map[string]map[string]string{}
	nameToID := map[string]map[string]string{}
	descriptions := map[string]map[string]string{}
	// canonical maps a lower-cased name to the category's own spelling.
	canonical := map[string]map[string]string{}
	add := func(txType string, c *core.Category) {
		if catalogue[txType] == nil {
			catalogue[txType] = map[string]string{}
			nameToID[txType] = map[string]string{}
			descriptions[txType] = map[string]string{}
			canonical[txType] = map[string]string{}
		}
		if _, taken := nameToID[txType][c.Name]; taken {
			return
		}
		catalogue[txType][c.ID] = c.Name
		nameToID[txType][c.Name] = c.ID
		canonical[txType][strings.ToLower(c.Name)] = c.Name
		if c.Description != "" {
			descriptions[txType][c.Name] = c.Description
		}
	}
	// Income categories go in first so they win a name clash; spend categories
	// follow because money in may be a refund.
	for _, c := range cats {
		if c.Type == core.CategoryIncome {
			add(core.TypeIncome, c)
		}
	}
	for _, c := range cats {
		if c.Type == core.CategorySpend {
			add(core.TypeExpense, c)
			add(core.TypeIncome, c)
		}
	}
	_, aiThresh, _ := s.catThresholds()

	// Same order as the review list (biggest groups first), so the top of the
	// list resolves first. Chunks are single-type: the catalogue is per type.
	sort.SliceStable(pending, func(i, j int) bool { return len(pending[i].RowIDs) > len(pending[j].RowIDs) })
	var chunks [][]stagedGroup
	open := map[string]int{}
	for _, g := range pending {
		ci, ok := open[g.Type]
		if !ok {
			ci = len(chunks)
			open[g.Type] = ci
			chunks = append(chunks, nil)
		}
		chunks[ci] = append(chunks[ci], g)
		if len(chunks[ci]) == aiChunkSize {
			delete(open, g.Type)
		}
	}
	log := s.log().With("batch", batchID, "provider", s.Cat.Provider.Name(), "model", ai.EffectiveModel(s.Cat.Provider))
	log.Info("ai categorise start", "groups", len(pending), "chunks", len(chunks), "chunk_size", aiChunkSize, "concurrency", aiConcurrency)
	started := time.Now()
	emit(Progress{Phase: "ai_start", Total: len(pending), Batches: len(chunks)})

	type aiItem struct {
		Index       int    `json:"index"`
		Date        string `json:"date"`
		Description string `json:"description"`
		Destination string `json:"destination,omitempty"`
		AmountMinor int64  `json:"amount_minor"`
		Type        string `json:"type"`
		Count       int    `json:"count"`
	}
	// mu serialises emit (the SSE writer isn't goroutine-safe), DB writes and
	// the shared counters below.
	var mu sync.Mutex
	aiCount, answered, finished, failedChunks := 0, 0, 0, 0
	var fatal error
	examples := s.pastChoices()
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	warnedTypes := map[string]bool{}

	runChunk := func(ci int, chunk []stagedGroup) {
		txType := chunk[0].Type
		clog := log.With("chunk", ci+1, "of", len(chunks), "groups", len(chunk), "type", txType)
		progress := func() {
			finished++
			emit(Progress{Phase: "ai_progress", Index: finished, Total: len(chunks)})
		}
		if len(catalogue[txType]) == 0 {
			mu.Lock()
			defer mu.Unlock()
			if !warnedTypes[txType] {
				warnedTypes[txType] = true
				emit(Progress{Phase: "warning", Message: fmt.Sprintf("No %s categories exist yet, so those groups are left for you", txType)})
			}
			clog.Warn("ai categorise chunk skipped: no categories for type")
			progress()
			return
		}
		type aiAnswer struct {
			Index      int     `json:"index"`
			Category   string  `json:"category"`
			Confidence float64 `json:"confidence"`
		}
		// ask sends the groups not yet answered, so a reply that leaves some
		// out, or none at all, is followed by a request for just the rest.
		answers := map[int]aiAnswer{}
		var err error
		for attempt := 1; attempt <= aiChunkAttempts && len(answers) < len(chunk) && runCtx.Err() == nil; attempt++ {
			var ask []int
			for i := range chunk {
				if _, ok := answers[i]; !ok {
					ask = append(ask, i)
				}
			}
			items := make([]aiItem, len(ask))
			for j, i := range ask {
				g := chunk[i]
				items[j] = aiItem{Index: j, Date: g.Date, Description: g.Description, Destination: g.Destination,
					AmountMinor: g.AmountMinor, Type: g.Type, Count: len(g.RowIDs)}
			}
			prompt := map[string]any{"transactions": items, "allowed_categories": catalogue[txType]}
			if len(descriptions[txType]) > 0 {
				prompt["category_descriptions"] = descriptions[txType]
			}
			if len(examples[txType]) > 0 {
				prompt["past_choices"] = examples[txType]
			}
			t0 := time.Now()
			var resp string
			var usage *ai.Usage
			resp, usage, err = s.Cat.Provider.CompleteStructured(&ai.StructuredRequest{
				Capability: "categorisation",
				PromptJSON: prompt,
				Timeout:    aiChunkTimeout,
				MaxTokens:  aiChunkMaxTokens,
			})
			var parsed struct {
				Items []aiAnswer `json:"items"`
			}
			if err == nil {
				if uerr := json.Unmarshal([]byte(resp), &parsed); uerr != nil {
					err = &ai.ErrBadReply{Reason: "reply didn't match the categorisation schema: " + uerr.Error(), Reply: resp}
				}
			}
			attrs := []any{"attempt", attempt, "asked", len(ask), "ms", time.Since(t0).Milliseconds()}
			if usage != nil {
				attrs = append(attrs, "prompt_tokens", usage.PromptTokens, "completion_tokens", usage.CompletionTokens)
			}
			if err != nil {
				attrs = append(attrs, "err", err)
				var bad *ai.ErrBadReply
				if errors.As(err, &bad) {
					attrs = append(attrs, "reply", bad.Reply)
				}
				clog.Warn("ai categorise attempt failed", attrs...)
				continue
			}
			// A category that isn't one of the user's (a near miss like
			// "Eating out", or an invented one) is asked again.
			var unknown []string
			for _, it := range parsed.Items {
				if it.Index < 0 || it.Index >= len(ask) {
					continue
				}
				name, ok := canonical[txType][strings.ToLower(strings.TrimSpace(it.Category))]
				if !ok {
					unknown = append(unknown, it.Category)
					continue
				}
				it.Index, it.Category = ask[it.Index], name
				answers[it.Index] = it
			}
			if len(unknown) > 0 {
				attrs = append(attrs, "unknown_categories", unknown)
			}
			clog.Info("ai categorise attempt done", append(attrs, "answered", len(parsed.Items))...)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(answers) == 0 {
			clog.Error("ai categorise chunk failed", "err", err)
			failedChunks++
			// One bad chunk leaves only its groups for the user; several in a
			// row mean the provider is failing, so the rest aren't sent.
			if failedChunks >= aiFailedChunkCap && runCtx.Err() == nil {
				emit(Progress{Phase: "warning", Message: aiStoppedMessage(err)})
				stop()
			}
			progress()
			return
		}
		parsed := struct{ Items []aiAnswer }{}
		for _, a := range answers {
			parsed.Items = append(parsed.Items, a)
		}
		if fatal != nil {
			return
		}
		answered++
		var events []Progress
		err = s.DB.WithTx(func(tx *sql.Tx) error {
			for _, it := range parsed.Items {
				if it.Index < 0 || it.Index >= len(chunk) {
					continue
				}
				g := chunk[it.Index]
				ev := Progress{Phase: "group", GroupKey: g.Key, Rows: len(g.RowIDs), NeedsReview: true}
				catID := nameToID[txType][it.Category]
				switch {
				case catID == "":
					ev.Message = "The AI couldn't place this"
				case it.Confidence >= aiThresh:
					if err := writeGroup(tx, g.RowIDs, catID, core.CategorySourceAI, it.Confidence); err != nil {
						return err
					}
					ev.NeedsReview = false
					ev.CategoryID, ev.Category, ev.Source, ev.Confidence = catID, it.Category, core.CategorySourceAI, it.Confidence
					aiCount++
				default:
					if err := writeSuggestion(tx, g.RowIDs, catID, it.Confidence); err != nil {
						return err
					}
					ev.SuggestedCategoryID, ev.SuggestedCategory, ev.SuggestedConfidence = catID, it.Category, it.Confidence
				}
				events = append(events, ev)
			}
			return nil
		})
		if err != nil {
			clog.Error("ai categorise chunk save failed", "err", err)
			fatal = err
			stop()
			return
		}
		for _, ev := range events {
			emit(ev)
		}
		progress()
	}

	// Several small requests in flight: each finishes in seconds, so groups
	// move across steadily instead of all at once after one long request.
	next := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < min(aiConcurrency, len(chunks)); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ci := range next {
				runChunk(ci, chunks[ci])
			}
		}()
	}
feed:
	for ci := range chunks {
		select {
		case next <- ci:
		case <-runCtx.Done():
			break feed
		}
	}
	close(next)
	wg.Wait()

	if fatal != nil {
		return fatal
	}
	if ctx.Err() != nil {
		log.Info("ai categorise cancelled", "ms", time.Since(started).Milliseconds())
		return ctx.Err()
	}
	log.Info("ai categorise done", "ms", time.Since(started).Milliseconds(), "chunks_answered", answered,
		"placed", aiCount, "left", len(pending)-aiCount)
	emit(Progress{Phase: "ai_done", Total: len(pending), Categorised: aiCount, Pending: len(pending) - aiCount})
	return nil
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) requireReview(batchID string) error {
	batch, err := s.getBatch(batchID)
	if err != nil {
		return err
	}
	if batch.Status != "awaiting_review" {
		return &ValidationError{Message: "This import is not ready for categorisation"}
	}
	return nil
}

func countGroups(groups []stagedGroup) (categorised, pending int) {
	for _, g := range groups {
		if g.CategoryID != "" {
			categorised++
		} else {
			pending++
		}
	}
	return categorised, pending
}

func nameOf(catByID map[string]*core.Category, id string) string {
	if c, ok := catByID[id]; ok {
		return c.Name
	}
	return ""
}

func (s *Service) decideLocal(
	g stagedGroup,
	rules map[string]string,
	examples map[string]int,
	catByID map[string]*core.Category,
	localThresh float64,
	minExamples int,
) (categoryID string, confidence float64) {
	if g.Type == core.TypeTransfer {
		return core.InternalTransferCategoryID, 1.0
	}
	allowed := map[string]bool{}
	for id, cat := range catByID {
		switch g.Type {
		case core.TypeExpense:
			if cat.Type == core.CategorySpend {
				allowed[id] = true
			}
		case core.TypeIncome:
			if cat.Type == core.CategoryIncome || cat.Type == core.CategorySpend {
				allowed[id] = true
			}
		}
	}
	key := normalize.Text(g.Description)
	if catID, ok := rules[key]; ok && allowed[catID] {
		return catID, 1.0
	}
	if s.Cat != nil && s.Cat.Model != nil {
		preds := s.Cat.Model.Predict(key, allowed)
		if len(preds) > 0 && examples[preds[0].CategoryID] >= minExamples && preds[0].Confidence >= localThresh {
			return preds[0].CategoryID, preds[0].Confidence
		}
	}
	return "", 0
}

func (s *Service) loadGroups(batchID string) ([]stagedGroup, error) {
	rows, err := s.DB.Query(`SELECT id, date, description, destination_text, amount_minor,
		COALESCE(proposed_category_id, ''), category_source
		FROM import_staging WHERE batch_id = ? AND duplicate_of IS NULL AND kind NOT IN ('buy', 'sell', 'dividend', 'interest', 'fee')
		ORDER BY line_no ASC`, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stagedGroup
	index := map[string]int{}
	for rows.Next() {
		var id, date, desc, dest, catID, source string
		var amount int64
		if err := rows.Scan(&id, &date, &desc, &dest, &amount, &catID, &source); err != nil {
			return nil, err
		}
		key := GroupKey(desc, dest, amount)
		i, ok := index[key]
		if !ok {
			i = len(out)
			index[key] = i
			out = append(out, stagedGroup{Key: key, Type: typeFor(amount), Description: desc,
				Destination: dest, AmountMinor: amount, Date: date, CategoryID: catID, Source: source})
		}
		out[i].RowIDs = append(out[i].RowIDs, id)
		if source == core.CategorySourceUser && out[i].Source != core.CategorySourceUser {
			out[i].CategoryID, out[i].Source = catID, source
		}
	}
	return out, rows.Err()
}

func writeGroup(tx *sql.Tx, rowIDs []string, categoryID, source string, confidence float64) error {
	var catID, conf any
	needs := 1
	if categoryID != "" {
		catID, needs = categoryID, 0
		if confidence > 0 {
			conf = confidence
		}
	}
	for _, id := range rowIDs {
		if _, err := tx.Exec(`UPDATE import_staging SET proposed_category_id = ?, category_source = ?,
			category_confidence = ?, needs_review = ?, suggested_category_id = NULL, suggested_confidence = NULL
			WHERE id = ? AND category_source != 'user'`, catID, source, conf, needs, id); err != nil {
			return err
		}
	}
	return nil
}

func writeSuggestion(tx *sql.Tx, rowIDs []string, categoryID string, confidence float64) error {
	for _, id := range rowIDs {
		if _, err := tx.Exec(`UPDATE import_staging SET proposed_category_id = NULL, category_source = 'none',
			category_confidence = NULL, needs_review = 1, suggested_category_id = ?, suggested_confidence = ?
			WHERE id = ? AND category_source != 'user'`, categoryID, confidence, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) loadRulesTable() (map[string]string, error) {
	rows, err := s.DB.Query(`SELECT pattern, category_id FROM category_rules`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var p, c string
		if err := rows.Scan(&p, &c); err != nil {
			return nil, err
		}
		out[p] = c
	}
	return out, rows.Err()
}

func (s *Service) loadExampleCounts() (map[string]int, error) {
	rows, err := s.DB.Query(`SELECT category_id, COUNT(*) FROM transactions
		WHERE deleted_at IS NULL AND category_source = 'user' AND category_id IS NOT NULL GROUP BY category_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

func (s *Service) catThresholds() (local, aiT float64, minExamples int) {
	if s.Cat == nil || s.Cat.Settings == nil {
		return 0.75, 0.8, 3
	}
	return s.Cat.Settings.GetFloat("cat_local_threshold", 0.75),
		s.Cat.Settings.GetFloat("cat_ai_threshold", 0.8),
		int(s.Cat.Settings.GetFloat("cat_min_examples", 3))
}

type pastChoice struct {
	Description string `json:"description"`
	Category    string `json:"category"`
}

// pastChoices is how the user categorised earlier transactions, by type:
// the most recent distinct descriptions, taken in turn from each category
// so every category has examples. The AI follows the user's habits from
// them (pubs under Drinks, a gym under Health).
func (s *Service) pastChoices() map[string][]pastChoice {
	rows, err := s.DB.Query(`SELECT t.type, t.description, c.name FROM transactions t
		JOIN categories c ON c.id = t.category_id AND c.deleted_at IS NULL
		WHERE t.deleted_at IS NULL AND t.category_source = 'user' AND t.type IN ('expense', 'income')
		GROUP BY t.type, t.description, c.name ORDER BY MAX(t.date) DESC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	byCat := map[string]map[string][]pastChoice{}
	var order = map[string][]string{}
	for rows.Next() {
		var typ string
		var p pastChoice
		if rows.Scan(&typ, &p.Description, &p.Category) != nil {
			continue
		}
		if byCat[typ] == nil {
			byCat[typ] = map[string][]pastChoice{}
		}
		if byCat[typ][p.Category] == nil {
			order[typ] = append(order[typ], p.Category)
		}
		byCat[typ][p.Category] = append(byCat[typ][p.Category], p)
	}
	out := map[string][]pastChoice{}
	for typ, cats := range order {
		for i := 0; len(out[typ]) < aiExamples; i++ {
			took := false
			for _, c := range cats {
				if i < len(byCat[typ][c]) && len(out[typ]) < aiExamples {
					out[typ] = append(out[typ], byCat[typ][c][i])
					took = true
				}
			}
			if !took {
				break
			}
		}
	}
	return out
}

// aiStoppedMessage says why the AI pass gave up, in the words ai.Explain
// uses on the AI settings page rather than the provider's raw reply.
func aiStoppedMessage(err error) string {
	why := "the AI requests kept failing"
	if err != nil {
		e := ai.Explain(err)
		why = e.Summary
		// A summary that doesn't say what happened needs the detail.
		switch e.Summary {
		case "Something went wrong", "Couldn't reach the provider", "The provider refused the request":
			if e.Detail != "" {
				why = e.String()
			}
		}
		if strings.Contains(e.Summary, "API key") || e.Summary == "Out of credit" {
			why += " (check Settings → AI)"
		}
	}
	return "AI categorising stopped: " + why
}
