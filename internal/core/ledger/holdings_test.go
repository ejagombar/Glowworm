package ledger

import (
	"context"
	"strconv"
	"testing"

	"github.com/ejagombar/Glowworm/internal/store"
)

func TestHoldings(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ts := "2026-01-01T00:00:00Z"
	const unit = quantityScale
	for _, q := range []string{
		`INSERT INTO accounts (id, name, type, color, currency, created_at, updated_at) VALUES ('isa','ISA','savings','#000','GBP','` + ts + `','` + ts + `')`,
		`INSERT INTO instruments (id, name, isin, ticker, created_at, updated_at) VALUES
			('fund','World Fund','GB0000000001','','` + ts + `','` + ts + `'),
			('trust','Example Trust','','EXT','` + ts + `','` + ts + `'),
			('gone','Sold Out plc','','','` + ts + `','` + ts + `')`,
		// 10 held at £50 to begin with; 5 bought for £30; 3 sold for £25.
		// A buy on the day of a recorded holding is in it already.
		`INSERT INTO holding_events (id, account_id, instrument_id, date, type, quantity, amount_minor, price, source, created_at, updated_at) VALUES
			('e1','isa','fund','2026-01-01','holding',` + strconv.FormatInt(10*unit, 10) + `,5000,'','manual','` + ts + `','` + ts + `'),
			('e2','isa','fund','2026-02-01','buy',` + strconv.FormatInt(5*unit, 10) + `,3000,'6.00','import','` + ts + `','` + ts + `'),
			('e3','isa','fund','2026-03-01','sell',` + strconv.FormatInt(3*unit, 10) + `,2500,'8.3333','import','` + ts + `','` + ts + `'),
			('e4','isa','trust','2026-02-10','buy',` + strconv.FormatInt(2*unit, 10) + `,1001,'','import','` + ts + `','` + ts + `'),
			('e5','isa','gone','2026-02-10','buy',` + strconv.FormatInt(1*unit, 10) + `,100,'','import','` + ts + `','` + ts + `'),
			('e6','isa','gone','2026-02-11','sell',` + strconv.FormatInt(1*unit, 10) + `,120,'','import','` + ts + `','` + ts + `'),
			('e7','isa','fund','2026-04-01','buy',` + strconv.FormatInt(1*unit, 10) + `,999,'','import','` + ts + `','` + ts + `'),
			('e8','isa','fund','2026-04-01','holding',` + strconv.FormatInt(24*unit, 10) + `,NULL,'','manual','` + ts + `','` + ts + `')`,
		`INSERT INTO instrument_prices (id, instrument_id, date, price, currency, source, created_at) VALUES
			('p1','fund','2026-03-10','6.00','GBP','manual','` + ts + `'),
			('p2','fund','2026-03-01','1.00','USD','manual','` + ts + `')`,
		`INSERT INTO transactions (id, account_id, date, description, amount_minor, currency, type, kind, instrument_id, dedupe_hash, created_at, updated_at) VALUES
			('t1','isa','2026-03-15','World Fund',150,'GBP','income','dividend','fund','h1','` + ts + `','` + ts + `')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b, err := Load(context.Background(), db, "2026-11-30")
	if err != nil {
		t.Fatal(err)
	}
	a := b.Account("isa")
	if hs := b.Holdings(a, "2025-12-31"); len(hs) != 0 {
		t.Errorf("before anything: %+v", hs)
	}

	hs := b.Holdings(a, "2026-03-31")
	if len(hs) != 2 || hs[0].Instrument.ID != "trust" || hs[1].Instrument.ID != "fund" {
		t.Fatalf("holdings on 31 Mar = %+v", hs)
	}
	fund, trust := hs[1], hs[0]
	// 12 left; cost 80 less 3/15 of it = 64; worth 12 × £6 = 72.
	if fund.Quantity != 12*unit || !fund.CostKnown || fund.Cost != 6400 || !fund.Valued || fund.Value != 7200 ||
		fund.Price != "6.00" || fund.PriceDate != "2026-03-10" || fund.PriceFrom != "manual" || fund.Dividends != 150 || fund.Since != "2026-01-01" {
		t.Errorf("fund = %+v", fund)
	}
	if g, ok := fund.Gain(); !ok || g != 800 {
		t.Errorf("fund gain = %d %v", g, ok)
	}
	// No recorded price: the trade's (£10.01 for 2).
	if trust.Quantity != 2*unit || trust.Cost != 1001 || !trust.Valued || trust.Value != 1001 || trust.PriceFrom != "trade" {
		t.Errorf("trust = %+v", trust)
	}

	// A holding recorded without a cost (a split, say) keeps the cost; the
	// buy on its day is in it already, and its price is the latest.
	hs = b.Holdings(a, "2026-11-30")
	if hs[1].Quantity != 24*unit || hs[1].Cost != 6400 || hs[1].Value != 23976 || hs[1].PriceFrom != "trade" {
		t.Errorf("fund after the split = %+v", hs[1])
	}
}
