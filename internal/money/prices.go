package money

import (
	"strings"

	"github.com/aurimasniekis/go-x/llm/core"
)

// price builds a list price: a five-minute cache write costs 1.25 times the
// input, a one-hour write twice the input.
func price(model, input, output, cacheRead string) Price {
	in := mustParse(input)
	return Price{
		Model: model, Input: core.Rate(input), Output: core.Rate(output), CacheRead: core.Rate(cacheRead),
		CacheWrite: core.Rate((in * 5 / 4).String()), CacheWrite1h: core.Rate((in * 2).String()),
	}
}

func mustParse(s string) USD {
	u, err := Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

// Defaults are Anthropic's list prices in US dollars per million tokens, used
// for models the prices table does not name.
//
//nolint:gochecknoglobals // read-only table
var Defaults = []Price{
	price("claude-fable-5-2", "8", "40", "0.20"),
	price("claude-mythos-5-2", "8", "40", "0.20"),
	price("claude-fable-5-1", "10", "50", "1"),
	price("claude-mythos-5-1", "10", "50", "1"),
	price("claude-fable-5", "10", "50", "1"),
	price("claude-opus-5-5", "4", "20", "0.20"),
	price("claude-opus-5", "5", "25", "0.50"),
	price("claude-opus-4-8", "5", "25", "0.50"),
	price("claude-opus-4-7", "5", "25", "0.50"),
	price("claude-opus-4-6", "5", "25", "0.50"),
	price("claude-sonnet-5-5", "2", "10", "0.10"),
	price("claude-sonnet-5", "2", "10", "0.20"),
	price("claude-sonnet-4-6", "3", "15", "0.30"),
	price("claude-haiku-5-5", "0.10", "0.50", "0.01"),
	price("claude-haiku-4-5", "1", "5", "0.10"),
}

// DefaultPrice finds the list price of a model. Dated or suffixed IDs, such as
// claude-opus-5-5[1m], match their base model.
func DefaultPrice(model string) (Price, bool) {
	var best Price
	for _, p := range Defaults {
		if (model == p.Model || strings.HasPrefix(model, p.Model+"-") || strings.HasPrefix(model, p.Model+"[")) && len(p.Model) > len(best.Model) {
			best = p
		}
	}
	return best, best.Model != ""
}
