package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sampleModels = `{"openai":{"models":{
  "gpt-sample":{"cost":{"input":8,"output":40,"cache_read":0.4,"tiers":[{"tier":{"type":"context","size":272000},"input":16,"output":60,"cache_read":0.8}]},"experimental":{"modes":{"fast":{"cost":{"input":16,"output":80,"cache_read":0.8},"provider":{"body":{"service_tier":"priority"}}}}}},
  "bad":{"cost":{"input":-8,"output":10}},"empty":{},"partial":{"cost":{"input":1}},"free":{"cost":{"input":0,"output":0,"cache_read":0}}
}},"anthropic":{"models":{"claude-extra":{"cost":{"input":3,"output":15,"cache_read":0.3,"cache_write":3.75}}}},
 "reseller":{"models":{"gpt-sample":{"cost":{"input":40,"output":90}},"ambiguous":{"cost":{"input":1,"output":1}}}},
 "other":{"models":{"ambiguous":{"cost":{"input":2,"output":2}}}}}`
const sampleLite = `{
 "gpt-legacy":{"mode":"chat","litellm_provider":"openai","input_cost_per_token":0.000008,"output_cost_per_token":0.00004},
 "gpt-sample":{"litellm_provider":"openai","input_cost_per_token":0.0001,"output_cost_per_token":0.0004},
 "claude-extra":{"litellm_provider":"anthropic","input_cost_per_token":0.000003,"output_cost_per_token":0.000015,"cache_creation_input_token_cost_above_1hr":0.000006},
 "nope":{"mode":"image_generation","input_cost_per_token":1,"output_cost_per_token":2}
}`
const sampleCNY = `{"result":"success","base_code":"USD","rates":{"CNY":6.7}}`

func fixtureRateFetch(ctx context.Context, source string) ([]byte, error) {
	switch source {
	case modelsFeed:
		return []byte(sampleModels), nil
	case liteFeed:
		return []byte(sampleLite), nil
	case currencyFeed:
		return []byte(sampleCNY), nil
	}
	return nil, errors.New("unexpected request")
}
func fixtureRates() priceResult {
	return downloadRates(context.Background(), priceJob{true, true, true}, fixtureRateFetch)
}

func TestUsagePricesMatch(t *testing.T) {
	u := indexFixture(t, t.TempDir())
	if e := u.applyPrices(fixtureRates(), time.Now()); e != nil {
		t.Fatal(e)
	}
	c := u.config
	find := func(m string) rateCard { return u.book.resolve(c, m) }
	for _, name := range []string{"gpt-sample", "OpenAI/GPT-SAMPLE", "gpt-sample-high", "gpt-sample(xhigh)", "gpt-sample-2026-11-05", "gpt-sample-20260301-high"} {
		p := find(name)
		if p.Source != sourceModels || p.Price != (Price{8, .4, 40}) {
			t.Errorf("%s %#v", name, p)
		}
	}
	if find("reseller/gpt-sample").Price[0] != 40 || find("gpt-legacy").Price[0] != 8 || find("gpt-legacy").Source != sourceLite || find("gpt-5.4").Source != sourceLocal {
		t.Fatal("provider/fallback")
	}
	if find("free").Source == "" || find("free").estimate(usageRecord{In: 50, Cached: 30}).Missing != 0 {
		t.Fatal("explicit zero")
	}
	for _, m := range []string{"bad", "empty", "partial", "nope", "ambiguous", "gpt-sample-mini", "codex-auto-review"} {
		if find(m).Source != "" {
			t.Fatal("unverified", m)
		}
	}
	x := find("claude-extra").estimate(usageRecord{In: 4000000, Cached: 1000000, Write: 2000000, HourWrite: 1000000, Out: 1000000})
	if math.Abs(x.USD-28.05) > .00001 || x.Missing != 0 {
		t.Fatal("cache writes", x)
	}
	if got := find("gpt-legacy").estimate(usageRecord{In: 100, Cached: 80}); got.Missing != 80 || got.USD != .00016 {
		t.Fatal("missing cache component", got)
	}
	if got := find("gpt-sample").estimate(usageRecord{In: 300000, Out: 100000}); got.USD != 10.8 {
		t.Fatal("context", got)
	}
	if got := find("gpt-sample").estimate(usageRecord{In: 100000, Out: 100000, Fast: true}); got.USD != 9.6 {
		t.Fatal("fast", got)
	}
	c.PriceAliases["my-model"] = "gpt-sample"
	if find("my-model").Price[0] != 8 {
		t.Fatal("alias")
	}
	c.Prices["my-model"] = Price{4, 1, 15}
	if find("my-model").Source != sourceUser || find("my-model").Price[0] != 4 {
		t.Fatal("manual precedence")
	}
	c.PriceAliases["gpt-sample"] = "my-model"
	if c.valid() {
		t.Fatal("alias loop")
	}
}

func TestUsagePricesHistory(t *testing.T) {
	home := t.TempDir()
	u := indexFixture(t, home)
	at := time.Now().Add(-48 * time.Hour)
	name := "gpt-sample"
	for _, i := range []int{0, 2} {
		ts := at.Add(time.Duration(i) * time.Hour)
		u.events[ts.String()] = usageRecord{At: ts.UnixMilli(), Model: name, Tool: "Codex", Project: "/demo", In: 100000}
	}
	first := u.snapshot(time.Now())
	if first.panel(time.Now()).Windows["all"].Missing != 200000 {
		t.Fatal("unknown")
	}
	r := fixtureRates()
	if err := u.applyPrices(r, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := u.snapshot(time.Now()).panel(time.Now()).Windows["all"]; got.USD != 1.6 || got.Missing != 0 {
		t.Fatal("initial backfill", got)
	}
	r.Main[name] = rateCard{Source: sourceModels, Model: name, unitPrice: unitPrice{Price: Price{10, .4, 40}}}
	u.applyPrices(r, at.Add(90*time.Minute))
	u.applyPrices(r, at.Add(95*time.Minute))
	if len(u.book.History[name]) != 2 {
		t.Fatal("duplicates")
	}
	u.config.Currency = "CNY"
	s := u.snapshot(time.Now())
	if got := s.panel(time.Now()); got.Rate != 6.7 || got.Windows["all"].USD != 1.8 {
		t.Fatal("historical", got)
	}
	file, e := s.export(u.db.dir, usageFilter{})
	if e != nil {
		t.Fatal(e)
	}
	csv, _ := os.ReadFile(file)
	if !strings.Contains(string(csv), "12.060000") {
		t.Fatal("csv", string(csv))
	}
	u.config.LatestPrices = true
	if got := u.snapshot(time.Now()).panel(time.Now()).Windows["all"].USD; got != 2 {
		t.Fatal("latest", got)
	}
	u.config.LatestPrices = false
	u.applyPrices(priceResult{priceJob: priceJob{true, true, true}}, time.Now())
	if u.book.CNY != 6.7 || u.book.Problem == "" || u.book.Cards[name].Price[0] != 10 {
		t.Fatal("offline fallback")
	}
	re := indexFixture(t, home)
	if re.book.Cards[name].Price[0] != 10 || len(re.book.History[name]) != 2 || re.book.CNY != 6.7 {
		t.Fatal("restart")
	}
	if e := re.save(re.config, true); e != nil {
		t.Fatal(e)
	}
	after := indexFixture(t, home)
	if len(after.book.History) > 0 || len(after.book.Cards) == 0 {
		t.Fatal("clear")
	}
}
func TestUsagePriceScheduleAndMigration(t *testing.T) {
	u := indexFixture(t, t.TempDir())
	b := &u.book
	t0 := time.Now().Truncate(time.Second)
	c := defaultUsage()
	if j := b.due(c, t0, false); !j.Prices || j.FX {
		t.Fatal("initial")
	}
	c.Currency = "CNY"
	b.Synced = t0.Unix()
	if j := b.due(c, t0.Add(23*time.Hour), false); j.Prices || !j.FX {
		t.Fatal("fresh")
	}
	if j := b.due(c, t0.Add(24*time.Hour), false); !j.Prices || !j.FX {
		t.Fatal("renewal")
	}
	c.AutoPrices = false
	c.AutoRate = false
	if j := b.due(c, t0, false); j.Prices || j.FX {
		t.Fatal("disabled")
	}
	if j := b.due(c, t0, true); !j.Prices || !j.FX {
		t.Fatal("manual")
	}
	if err := u.db.write(false, func(put dbWrite) error {
		return put("config", "settings", map[string]any{"Currency": "CNY", "Rate": 6.66, "Prices": map[string]Price{"gpt-sample": {1, 2, 3}}})
	}); err != nil {
		t.Fatal(err)
	}
	re := indexFixture(t, u.home)
	if re.config.AutoRate || !re.config.AutoPrices {
		t.Fatal("legacy")
	}
	re.applyPrices(fixtureRates(), t0)
	if re.snapshot(t0).rate() != 6.66 || re.book.resolve(re.config, "gpt-sample").Price[0] != 1 {
		t.Fatal("overwrote manual price or rate")
	}
	for _, s := range []string{`{}`, `{"openai":{"models":{"bad":{"cost":{"input":-1,"output":0}}}}}`, sampleModels + " trailing"} {
		if _, e := readModelsDev([]byte(s)); e == nil {
			t.Fatal("corrupt catalog")
		}
	}
	if _, e := parseCNY([]byte(strings.Replace(sampleCNY, "USD", "EUR", 1))); e == nil {
		t.Fatal("base")
	}
	if _, e := getPriceFeed(context.Background(), modelsFeed+"?model=private"); e == nil {
		t.Fatal("dynamic URL")
	}
}

func TestUsagePricesLogs(t *testing.T) {
	c := usageCursor{Model: "codex-auto-review"}
	line := `{"timestamp":"2026-03-07T16:05:00Z","type":"event_msg","payload":{"type":"token_count","info":{"actual_model":"gpt-sample","service_tier":"priority","last_token_usage":{"input_tokens":100,"output_tokens":10}}}}`
	_, r := c.parse([]byte(line), rootCache{})
	if !r.Fast || r.Billed != "gpt-sample" || r.Model != "codex-auto-review" {
		t.Fatal(r)
	}
	u := indexFixture(t, t.TempDir())
	u.events["x"] = r
	_, other := c.parse([]byte(strings.Replace(line, "gpt-sample", "", 1)), rootCache{})
	u.events["y"] = other
	u.applyPrices(fixtureRates(), time.Now())
	got := u.snapshot(time.Now()).panel(time.Now()).Windows["all"]
	if got.Missing != 110 || got.USD != .0024 || got.Total != 220 {
		t.Fatal(got)
	}
}
func TestUsagePricesLocalCatalogs(t *testing.T) {
	dir := os.Getenv("QP_CATALOG_SAMPLES")
	if dir == "" {
		t.Skip("optional local catalog snapshots")
	}
	r := downloadRates(context.Background(), priceJob{true, true, true}, func(ctx context.Context, endpoint string) ([]byte, error) {
		return os.ReadFile(filepath.Join(dir, map[string]string{modelsFeed: "models.json", liteFeed: "lite.json", currencyFeed: "fx.json"}[endpoint]))
	})
	u := indexFixture(t, t.TempDir())
	if e := u.applyPrices(r, time.Now()); e != nil || len(r.Main) < 100 || len(r.Backup) < 100 || r.Rate == 0 {
		t.Fatal(e, len(r.Main), len(r.Backup), r.Rate)
	}
	for _, m := range []string{"gpt-6.3-astra", "gpt-6.2-astra", "gpt-6-luna", "claude-sonnet-4-6", "gpt-5.1-codex", "codex-auto-review"} {
		t.Log(m, u.book.resolve(u.config, m))
	}
	raw, _ := json.Marshal(u.snapshot(time.Now()))
	t.Log("UI bytes", len(raw), "rates", len(u.book.Cards))
}

func TestUsagePriceWorker(t *testing.T) {
	home := t.TempDir()
	fixtureFile(t, filepath.Join(home, ".codex", "sessions", "sample.jsonl"), strings.ReplaceAll(day1, "gpt-5.4", "gpt-sample"))
	commands := make(chan usageCommand, 4)
	replies := make(chan usageUpdate, 24)
	done := make(chan struct{})
	requests := make(chan string, 8)
	gate := make(chan struct{})
	get := func(ctx context.Context, endpoint string) ([]byte, error) {
		requests <- endpoint
		select {
		case <-gate:
			return fixtureRateFetch(ctx, endpoint)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	go func() {
		defer close(done)
		monitorPricedUsage(filepath.Join(home, "support"), home, commands, replies, get)
	}()
	defer func() {
		close(commands)
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			t.Error("worker did not stop")
		}
	}()
	next := func() *usagePanel {
		t.Helper()
		timer := time.After(5 * time.Second)
		for {
			select {
			case r := <-replies:
				if r.panel != nil {
					return r.panel
				}
			case <-timer:
				t.Fatal("missing snapshot")
			}
		}
	}
	initial := next()
	if initial.Windows["all"].Missing == 0 {
		t.Fatal("expected unpriced input")
	}
	// The local usage worker remains responsive even if both price sources stall.
	commands <- usageCommand{Action: "usagePrices"}
	next()
	close(gate)
	if got := next().Windows["all"]; got.Missing != 0 || got.USD <= 0 {
		t.Fatal("first sync", got)
	}
	if len(requests) != 2 {
		t.Fatal("overlapping or unexpected requests", len(requests))
	}
	for range 2 {
		endpoint := <-requests
		if endpoint != modelsFeed && endpoint != liteFeed {
			t.Fatal("unexpected endpoint")
		}
	}
	cfg := defaultUsage()
	cfg.Currency = "CNY"
	cfg.LatestPrices = true
	cfg.Prices["gpt-sample"] = Price{1, 1, 1}
	commands <- usageCommand{Action: "usageSave", Config: cfg}
	next()
	panel := next()
	if len(requests) != 1 || <-requests != currencyFeed || panel.Rate != 6.7 {
		t.Fatal("exchange rate")
	}
	all := panel.Windows["all"]
	if math.Abs(all.USD-float64(all.Total)/1e6) > 1e-9 {
		t.Fatal("manual price lost", all)
	}
}

func TestUsagePricePrimaryFallback(t *testing.T) {
	u := indexFixture(t, t.TempDir())
	now := time.Now()
	name := "gpt-5.4"
	u.events["past"] = usageRecord{At: now.Add(-24 * time.Hour).UnixMilli(), Model: name, In: 100000}
	u.trackPrices(now)
	if len(u.book.History[name]) != 0 {
		t.Fatal("first sync masked by embedded rates")
	}
	r := fixtureRates()
	r.Main[name] = r.Main["gpt-sample"]
	if e := u.applyPrices(r, now); e != nil {
		t.Fatal(e)
	}
	if u.snapshot(now).Rows[0].USD != 0.8 {
		t.Fatal("no backfill")
	}
	r.Main = nil
	u.applyPrices(r, now.Add(time.Hour))
	if u.book.Cards["gpt-sample"].Source != sourceModels || u.book.Problem == "" {
		t.Fatal("lost verified cached rate")
	}
	fresh := indexFixture(t, t.TempDir())
	fresh.applyPrices(r, now)
	if fresh.book.Cards["gpt-sample"].Source != sourceLite {
		t.Fatal("no fallback")
	}
	fresh.events["new"] = usageRecord{At: now.UnixMilli(), Model: "openai/gpt-legacy-high", In: 10000}
	if row := fresh.snapshot(now).Rows[0]; row.USD != .08 || row.Missing != 0 {
		t.Fatal("new model not matched from local cache")
	}
}
