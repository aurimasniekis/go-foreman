// Package money counts US dollars exactly, in units of 1e-10 as go-x does.
package money

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/aurimasniekis/go-x/llm/core"

	"github.com/aurimasniekis/go-foreman/internal/event"
)

// USD is an amount of money.
type USD int64

const digits = 10

// Parse reads a decimal such as 2.50.
func Parse(s string) (USD, error) {
	whole, frac, _ := strings.Cut(s, ".")
	if len(frac) > digits || whole == "" || strings.Trim(whole+frac, "0123456789") != "" {
		return 0, fmt.Errorf("%q is not an amount such as 2.50", s)
	}
	n, err := strconv.ParseInt(whole+frac+strings.Repeat("0", digits-len(frac)), 10, 64)
	if err != nil {
		return 0, errors.New("the amount is too large")
	}
	return USD(n), nil
}

// String writes the amount with at least two decimals and no others that are
// zero.
func (u USD) String() string {
	sign := ""
	if u < 0 {
		sign, u = "-", -u
	}
	frac := strings.TrimRight(fmt.Sprintf("%010d", int64(u)%core.CostUnit), "0")
	for len(frac) < 2 {
		frac += "0"
	}
	return fmt.Sprintf("%s%d.%s", sign, int64(u)/core.CostUnit, frac)
}

// Price is a model's price per million tokens.
type Price struct {
	Model        string    `json:"model" maxLength:"200"`
	Input        core.Rate `json:"input"`
	Output       core.Rate `json:"output"`
	CacheRead    core.Rate `json:"cache_read"`
	CacheWrite   core.Rate `json:"cache_write" doc:"Five-minute cache"`
	CacheWrite1h core.Rate `json:"cache_write_1h" doc:"One-hour cache"`
}

// Cost prices tokens.
func (p Price) Cost(t event.Tokens) (USD, error) {
	short := t.CacheWrite - t.CacheWrite1h
	a, err := core.Pricing{Currency: "USD", Input: p.Input, Output: p.Output, CacheRead: p.CacheRead, CacheWrite: p.CacheWrite}.
		Cost(core.Usage{Input: &t.Input, Output: &t.Output, CacheRead: &t.CacheRead, CacheWrite: &short})
	if err != nil {
		return 0, err
	}
	var zero int64
	b, err := core.Pricing{Currency: "USD", Input: p.Input, Output: p.Output, CacheWrite: p.CacheWrite1h}.
		Cost(core.Usage{Input: &zero, Output: &zero, CacheRead: &zero, CacheWrite: &t.CacheWrite1h})
	return USD(a.Amount + b.Amount), err
}
