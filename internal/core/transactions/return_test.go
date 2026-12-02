package transactions

import (
	"testing"

	"github.com/ejagombar/Glowworm/internal/core"
	"github.com/ejagombar/Glowworm/internal/core/audit"
	"github.com/ejagombar/Glowworm/internal/store"
	"github.com/ejagombar/Glowworm/internal/store/repos"
)

// A dividend stays a return when edited, and can't be given a category.
func TestReturnKeepsItsType(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at) VALUES ('isa','ISA','savings','#000','GBP','` + ts + `','` + ts + `')`,
		`INSERT INTO categories (id, name, color, type, created_at, updated_at) VALUES ('c-food','Food','#000','spend','` + ts + `','` + ts + `')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, dedupe_hash, created_at, updated_at)
			VALUES ('d1','isa','2026-06-01','Trust',120,'GBP','return','dividend','h','` + ts + `','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := &Service{DB: db, Repos: &repos.Transactions{DB: db}, Categories: &repos.Categories{DB: db}, Audit: &audit.Writer{DB: db}}
	got, err := s.Edit("d1", CreateInput{Description: "Trust dividend", AmountMinor: 130}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != core.TypeReturn || got.Kind != core.KindDividend || got.CategoryID != nil || got.AmountMinor != 130 {
		t.Errorf("after edit: %+v", got)
	}
	food := "c-food"
	if _, err := s.Edit("d1", CreateInput{CategoryID: &food}, ""); err == nil {
		t.Error("a dividend was given a category")
	}
	if err := s.SetCategory("d1", &food); err == nil {
		t.Error("a dividend was categorised")
	}
}
