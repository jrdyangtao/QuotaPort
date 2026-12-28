package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	modelsFeed   = "https://models.dev/api.json"
	liteFeed     = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"
	currencyFeed = "https://open.er-api.com/v6/latest/USD"
	sourceModels = "models.dev"
	sourceLite   = "LiteLLM"
	sourceLocal  = "内置"
	sourceUser   = "自定义"
)

var errPriceData = errors.New("价格源未返回有效数据")

// The network worker only receives a choice of public feeds, never a log,
// model, credential, site URL or user-provided address.
type priceFetcher func(context.Context, string) ([]byte, error)

func getPriceFeed(ctx context.Context, endpoint string) ([]byte, error) {
	limit := int64(24 << 20)
	switch endpoint {
	case currencyFeed:
		limit = 128 << 10
	case modelsFeed, liteFeed:
	default:
		return nil, errPriceData
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Accept", "application/json")
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength > limit {
		return nil, errPriceData
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if e != nil || len(b) == 0 || int64(len(b)) > limit {
		return nil, errPriceData
	}
	return b, nil
}

func validUnit(v float64) bool { return v >= 0 && v <= 1e7 && !math.IsInf(v, 0) }
func parseCNY(b []byte) (float64, error) {
	var d struct {
		Result string
		Base   string `json:"base_code"`
		Rates  struct{ CNY float64 }
	}
	if json.Unmarshal(b, &d) != nil || d.Result != "success" || d.Base != "USD" || !(d.Rates.CNY >= 0.0001 && d.Rates.CNY <= 10000) {
		return 0, errPriceData
	}
	return d.Rates.CNY, nil
}

// Input and output are required. A missing component is different from an
// explicit free rate. Only tokens using the missing component stay unpriced.
type unitPrice struct {
	Price   Price
	Missing uint8 `json:",omitempty"`
}
type volumePrice struct {
	Above int64
	unitPrice
}
type rateCard struct {
	unitPrice
	Higher                  []volumePrice `json:",omitempty"`
	Priority                *unitPrice    `json:",omitempty"`
	Source, Provider, Model string
}
type rateCatalog map[string]rateCard
type devRate struct {
	Input  *float64 `json:"input"`
	Cached *float64 `json:"cache_read"`
	Output *float64 `json:"output"`
	Write  *float64 `json:"cache_write"`
	Short  *float64 `json:"cache_write_5m"`
	Hour   *float64 `json:"cache_write_1h"`
}

func (r devRate) units(factor float64) (v unitPrice, ok bool) {
	if r.Input == nil || r.Output == nil {
		return v, false
	}
	if r.Short == nil {
		r.Short = r.Write
	}
	for i, p := range []*float64{r.Input, r.Cached, r.Output, r.Short, r.Hour} {
		if p == nil {
			v.Missing |= 1 << i
			continue
		}
		if !validUnit(*p * factor) {
			return v, false
		}
		v.Price[i] = *p * factor
	}
	return v, true
}

type devModel struct {
	ID   string
	Cost *struct {
		devRate
		Tiers []struct {
			devRate
			Tier struct {
				Type string
				Size int64
			}
		}
	}
	Experimental struct {
		Modes map[string]struct {
			Cost     *devRate
			Provider struct {
				Body struct {
					Service string `json:"service_tier"`
					Speed   string
				}
			}
		}
	}
}
type liteRate struct {
	Provider string `json:"litellm_provider"`
	Mode     string
	Input    *float64 `json:"input_cost_per_token"`
	Cached   *float64 `json:"cache_read_input_token_cost"`
	Output   *float64 `json:"output_cost_per_token"`
	Write    *float64 `json:"cache_creation_input_token_cost"`
	Hour     *float64 `json:"cache_creation_input_token_cost_above_1hr"`
}

var safePriceID = regexp.MustCompile(`^[a-z0-9][a-z0-9_.:/@+-]{0,159}$`)

func pricingID(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
func primaryVendor(name string) string {
	switch {
	case strings.HasPrefix(name, "claude-"):
		return "anthropic"
	case strings.HasPrefix(name, "gpt-"), strings.HasPrefix(name, "o1"), strings.HasPrefix(name, "o3"), strings.HasPrefix(name, "o4"), strings.HasPrefix(name, "codex-"):
		return "openai"
	case strings.HasPrefix(name, "gemini-"):
		return "google"
	case strings.HasPrefix(name, "deepseek-"):
		return "deepseek"
	}
	return ""
}

// Keep provider-qualified records. For a bare ID require either the first
// party, or an unambiguous provider. Never pick a random reseller's price.
func (c rateCatalog) put(r rateCard) {
	r.Provider = pricingID(r.Provider)
	r.Model = strings.TrimPrefix(pricingID(r.Model), r.Provider+"/")
	if !safePriceID.MatchString(r.Provider) || !safePriceID.MatchString(r.Model) || strings.Contains(r.Provider, "/") {
		return
	}
	key := r.Provider + "/" + r.Model
	if _, ok := c[key]; !ok {
		c[key] = r
	}
}
func (c rateCatalog) index() rateCatalog {
	counts := map[string]int{}
	for _, v := range c {
		counts[v.Model]++
	}
	bare := rateCatalog{}
	for _, v := range c {
		if strings.Contains(v.Model, "/") {
			continue
		}
		vendor := primaryVendor(v.Model)
		if vendor == v.Provider || vendor == "" && counts[v.Model] == 1 {
			bare[v.Model] = v
		}
	}
	for k, v := range bare {
		c[k] = v
	}
	return c
}

func readModelsDev(b []byte) (rateCatalog, error) {
	var d map[string]struct{ Models map[string]json.RawMessage }
	if json.Unmarshal(b, &d) != nil || len(d) > 2000 {
		return nil, errPriceData
	}
	c := rateCatalog{}
	count := 0
	for vendor, p := range d {
		count += len(p.Models)
		if count > 40000 {
			return nil, errPriceData
		}
		for _, id := range sortedPriceKeys(p.Models) {
			var m devModel
			if json.Unmarshal(p.Models[id], &m) != nil || m.Cost == nil {
				continue
			}
			v, ok := m.Cost.units(1)
			if !ok {
				continue
			}
			if m.ID == "" {
				m.ID = id
			}
			card := rateCard{unitPrice: v, Source: sourceModels, Provider: vendor, Model: m.ID}
			for _, t := range m.Cost.Tiers {
				if t.Tier.Type != "context" || t.Tier.Size <= 0 || len(card.Higher) >= 12 {
					continue
				}
				if tier, ok := t.units(1); ok {
					card.Higher = append(card.Higher, volumePrice{t.Tier.Size, tier})
				}
			}
			slices.SortStableFunc(card.Higher, func(a, b volumePrice) int { return cmp.Compare(a.Above, b.Above) })
			for _, name := range sortedPriceKeys(m.Experimental.Modes) {
				mode := m.Experimental.Modes[name]
				if mode.Cost != nil && (mode.Provider.Body.Service == "priority" || mode.Provider.Body.Speed == "fast") {
					if priority, ok := mode.Cost.units(1); ok {
						card.Priority = &priority
						break
					}
				}
			}
			c.put(card)
		}
	}
	if len(c) == 0 {
		return nil, errPriceData
	}
	return c.index(), nil
}

func sortedPriceKeys[T any](m map[string]T) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}
func readLiteLLM(b []byte) (rateCatalog, error) {
	var d map[string]json.RawMessage
	if json.Unmarshal(b, &d) != nil || len(d) > 40000 {
		return nil, errPriceData
	}
	c := rateCatalog{}
	for _, id := range sortedPriceKeys(d) {
		var p liteRate
		if json.Unmarshal(d[id], &p) != nil || p.Mode != "" && p.Mode != "chat" && p.Mode != "responses" && p.Mode != "completion" {
			continue
		}
		r := devRate{Input: p.Input, Cached: p.Cached, Output: p.Output, Write: p.Write, Hour: p.Hour}
		v, ok := r.units(1e6)
		if !ok {
			continue
		}
		if p.Provider == "" {
			p.Provider = primaryVendor(id)
		}
		c.put(rateCard{unitPrice: v, Source: sourceLite, Provider: p.Provider, Model: id})
	}
	if len(c) == 0 {
		return nil, errPriceData
	}
	return c.index(), nil
}

// Fill gaps (notably Claude one-hour cache writes) only for the same
// publisher, exact model and identical base prices.
func fillRates(a, b rateCard) rateCard {
	if a.Provider != b.Provider || a.Model != b.Model || a.Price[0] != b.Price[0] || a.Price[2] != b.Price[2] {
		return a
	}
	for i := range a.Price {
		if a.Missing&(1<<i) != 0 && b.Missing&(1<<i) == 0 {
			a.Price[i] = b.Price[i]
			a.Missing &^= 1 << i
		}
	}
	return a
}

type priceJob struct{ Prices, FX, Manual bool }
type priceResult struct {
	priceJob
	Main, Backup rateCatalog
	Rate         float64
}

func downloadRates(ctx context.Context, job priceJob, get priceFetcher) priceResult {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	type part struct {
		source string
		prices rateCatalog
		fx     float64
	}
	out := make(chan part, 3)
	n := 0
	fetch := func(source string) {
		n++
		go func() {
			p := part{source: source}
			if b, e := get(ctx, source); e == nil {
				switch source {
				case modelsFeed:
					p.prices, _ = readModelsDev(b)
				case liteFeed:
					p.prices, _ = readLiteLLM(b)
				case currencyFeed:
					p.fx, _ = parseCNY(b)
				}
			}
			out <- p
		}()
	}
	if job.Prices {
		fetch(modelsFeed)
		fetch(liteFeed)
	}
	if job.FX {
		fetch(currencyFeed)
	}
	result := priceResult{priceJob: job}
	for range n {
		p := <-out
		switch p.source {
		case modelsFeed:
			result.Main = p.prices
		case liteFeed:
			result.Backup = p.prices
		case currencyFeed:
			result.Rate = p.fx
		}
	}
	return result
}
