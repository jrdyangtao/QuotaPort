package main

import (
	"encoding/json"
	"maps"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
)

type priceChange struct {
	At   int64 // First observed on this Mac, milliseconds, not a vendor effective date.
	Card rateCard
}

type priceStatus struct {
	Synced, RateAt int64
	CNY            float64
	Mode           string
	Busy           bool   `json:"-"`
	Problem        string `json:"-"`
}
type priceBook struct {
	priceStatus
	Cards   rateCatalog
	History map[string][]priceChange
}
type priceView struct {
	Synced, RateAt int64
	CNY            float64
	Mode, Problem  string
	Busy           bool
	Automatic      rateCatalog
	Current        rateCatalog
	History        map[string][]priceChange
	References     map[string][]string
	Unresolved     map[string]bool
}

var priceSuffix = regexp.MustCompile(`(?:-(?:xhigh|high|medium|low|thinking)|\((?:xhigh|high|medium|low|thinking)\))$`)

// Prefer an exact ID, including dated products. Only remove recognized
// wrappers; never translate an unknown model by guessing its closest family.
func priceCandidates(name string) []string {
	id := pricingID(name)
	candidates := []string{name}
	add := func(v string) {
		if v != "" && v != candidates[len(candidates)-1] {
			candidates = append(candidates, v)
		}
	}
	for {
		add(id)
		if _, bare, ok := strings.Cut(id, "/"); ok {
			add(bare)
		}
		next := priceSuffix.ReplaceAllString(datedModel.ReplaceAllString(id, ""), "")
		if id == next {
			return candidates
		}
		id = next
	}
}
func (cfg UsageConfig) validAliases() bool {
	if len(cfg.PriceAliases) > 500 {
		return false
	}
	for k, v := range cfg.PriceAliases {
		if strings.TrimSpace(k) == "" || modelName(k) != k || !safePriceID.MatchString(pricingID(v)) || modelName(v) != v || pricingID(v) == pricingID(k) {
			return false
		}
		if _, ok := cfg.PriceAliases[v]; ok {
			return false
		}
	}
	return true
}
func (b *priceBook) automatic(model string) rateCard {
	if temporaryReviewer(model) {
		return rateCard{}
	}
	keys := priceCandidates(model)
	for _, id := range keys {
		if v, ok := b.Cards[id]; ok {
			return v
		}
	}
	for _, id := range keys {
		if v, ok := builtinPrices[id]; ok {
			return rateCard{Source: sourceLocal, Model: id, unitPrice: unitPrice{Price: v}}
		}
	}
	return rateCard{}
}
func (b *priceBook) resolve(c UsageConfig, model string) rateCard {
	if p, ok := c.Prices[model]; ok {
		return rateCard{Source: sourceUser, Model: model, unitPrice: unitPrice{Price: p}}
	}
	if target := c.PriceAliases[model]; target != "" {
		model = target
	}
	for _, id := range priceCandidates(model) {
		if v, ok := c.Prices[id]; ok {
			return rateCard{Source: sourceUser, Model: id, unitPrice: unitPrice{Price: v}}
		}
	}
	return b.automatic(model)
}

func (u *usageIndex) priceNames(cfg UsageConfig) map[string]bool {
	names := map[string]bool{}
	for _, r := range u.events {
		names[r.Model] = true
		if r.Billed != "" {
			names[r.Billed] = true
		}
	}
	for m := range cfg.Prices {
		names[m] = true
	}
	for m, t := range cfg.PriceAliases {
		names[m] = true
		names[t] = true
	}
	return names
}

// A first price backfills earlier unpriced events. Subsequent changes start
// at the instant they were observed. Latest mode never edits this history.
func (b *priceBook) record(names map[string]bool, c UsageConfig, now time.Time) bool {
	changed := false
	for name := range names {
		line := b.History[name]
		q := b.resolve(c, name)
		at := now.UnixMilli()
		if n := len(line); n != 0 {
			last := line[n-1]
			if reflect.DeepEqual(last.Card, q) {
				continue
			}
			at = max(at, last.At)
		} else if q.Source == "" || q.Source == sourceLocal && b.Synced == 0 && c.AutoPrices {
			// The embedded fallback on first launch isn't an observed market
			// price. Let the first successful download backfill older events.
			continue
		}
		if !changed {
			b.History = maps.Clone(b.History)
			if b.History == nil {
				b.History = map[string][]priceChange{}
			}
			changed = true
		}
		b.History[name] = append(line[:len(line):len(line)], priceChange{at, q})
	}
	return changed
}

func (u *usageIndex) trackPrices(now time.Time) {
	next := u.book
	if !next.record(u.priceNames(u.config), u.config, now) {
		return
	}
	if u.db.write(false, func(put dbWrite) error { return put("rates", "history", next.History) }) != nil {
		u.book.Problem = "价格变更记录保存失败"
		return
	}
	u.book = next
}
func (u *usageIndex) loadRates() {
	var b priceBook
	err := u.db.read("rates", func(id string, raw []byte) error {
		switch id {
		case "catalog":
			return json.Unmarshal(raw, &b.Cards)
		case "status":
			return json.Unmarshal(raw, &b.priceStatus)
		case "history":
			return json.Unmarshal(raw, &b.History)
		}
		return nil
	})
	if err != nil {
		u.book.Problem = "价格缓存不可用，已回退到本机单价"
		return
	}
	u.book = b
}

func (b *priceBook) due(c UsageConfig, now time.Time, manual bool) priceJob {
	if b.Busy || c.Paused && !manual {
		return priceJob{}
	}
	expired := func(t int64) bool { return t <= 0 || t > now.Unix() || now.Sub(time.Unix(t, 0)) >= 24*time.Hour }
	return priceJob{Prices: manual || c.AutoPrices && expired(b.Synced), FX: manual || c.AutoRate && c.Currency == "CNY" && expired(b.RateAt), Manual: manual}
}

func (u *usageIndex) applyPrices(result priceResult, at time.Time) error {
	next := u.book
	next.Busy = false
	var issues []string
	saveCards := false
	if result.Prices && (result.Manual || u.config.AutoPrices) {
		if len(result.Main)+len(result.Backup) == 0 {
			issues = append(issues, "价格同步失败，沿用本机单价")
		} else {
			saveCards = true
			next.Cards = maps.Clone(u.book.Cards)
			if next.Cards == nil {
				next.Cards = rateCatalog{}
			}
			for k, r := range result.Backup {
				if len(result.Main) == 0 && next.Cards[k].Source == sourceModels {
					continue
				}
				next.Cards[k] = r
			}
			for k, r := range result.Main {
				if alt, ok := result.Backup[k]; ok {
					r = fillRates(r, alt)
				} else if old, ok := u.book.Cards[k]; ok {
					r = fillRates(r, old)
				}
				next.Cards[k] = r
			}
			next.Synced = at.Unix()
			next.Mode = "models.dev · LiteLLM"
			if len(result.Main) == 0 {
				next.Mode = "LiteLLM · 本机缓存"
				issues = append(issues, "主价格源不可用")
			}
			if len(result.Backup) == 0 {
				next.Mode = "models.dev"
				issues = append(issues, "备用价格源不可用")
			}
		}
	}
	if result.FX && (result.Manual || u.config.AutoRate) {
		if result.Rate > 0 {
			next.CNY = result.Rate
			next.RateAt = at.Unix()
		} else {
			issues = append(issues, "汇率同步失败，沿用本机汇率")
		}
	}
	next.Problem = strings.Join(issues, " · ")
	changed := next.record(u.priceNames(u.config), u.config, at)
	err := u.db.write(false, func(put dbWrite) error {
		if saveCards {
			if e := put("rates", "catalog", next.Cards); e != nil {
				return e
			}
		}
		if changed {
			if e := put("rates", "history", next.History); e != nil {
				return e
			}
		}
		return put("rates", "status", next.priceStatus)
	})
	if err == nil {
		u.book = next
	} else {
		u.book.Busy = false
		u.book.Problem = "无法保存同步结果，沿用本机单价"
	}
	return err
}

func (u *usageIndex) priceView() priceView {
	b := &u.book
	v := priceView{Synced: b.Synced, RateAt: b.RateAt, CNY: b.CNY, Mode: b.Mode, Problem: b.Problem, Busy: b.Busy, Automatic: rateCatalog{}, Current: rateCatalog{}, History: map[string][]priceChange{}, References: map[string][]string{}, Unresolved: map[string]bool{}}
	names := u.priceNames(u.config)
	for name := range builtinPrices {
		names[name] = true
	}
	// Only send relevant quotes and common alias destinations to the WebView.
	for name, q := range b.Cards {
		if !strings.Contains(name, "/") && (q.Provider == "openai" || q.Provider == "anthropic") {
			names[name] = true
		}
	}
	for name := range names {
		if q := b.automatic(name); q.Source != "" {
			v.Automatic[name] = q
		}
		if q := b.resolve(u.config, name); q.Source != "" {
			v.Current[name] = q
		}
		if line := b.History[name]; len(line) > 0 {
			v.History[name] = line
		}
	}
	return v
}
func (s *usageSnapshot) rate() float64 {
	if s.Config.AutoRate && s.Pricing.CNY > 0 {
		return s.Pricing.CNY
	}
	return s.Config.Rate
}
func (s *usageSnapshot) quote(name string, at int64) rateCard {
	now := s.Pricing.Current[name]
	line := s.Pricing.History[name]
	if s.Config.LatestPrices || len(line) < 2 {
		return now
	}
	idx := sort.Search(len(line), func(i int) bool { return line[i].At > at })
	return line[max(0, idx-1)].Card
}
func (v rateCard) estimate(r usageRecord) tokenTotals {
	if v.Source == "" {
		return r.totals(Price{}, false)
	}
	rate := v.unitPrice
	for _, tier := range v.Higher {
		if r.In > tier.Above {
			rate = tier.unitPrice
		}
	}
	if r.Fast {
		// Do not invent a combined long-context/priority multiplier.
		if v.Priority != nil && (len(v.Higher) == 0 || r.In <= v.Higher[0].Above) {
			rate = *v.Priority
		} else if v.Source != sourceUser {
			return r.totals(Price{}, false)
		}
	}
	t := r.totals(rate.Price, true)
	if rate.Missing&2 != 0 {
		t.Missing += r.Cached
	}
	if rate.Missing&8 != 0 {
		t.Missing += r.Write - r.HourWrite
	}
	if rate.Missing&16 != 0 {
		t.Missing += r.HourWrite
	}
	return t
}
