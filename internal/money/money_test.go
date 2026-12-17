package money_test

import (
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/money"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]string{"2": "2.00", "2.5": "2.50", "0.000001": "0.000001", "10.00": "10.00"} {
		if u, err := money.Parse(in); err != nil || u.String() != want {
			t.Errorf("%s: %s, %v", in, u, err)
		}
	}
	for _, bad := range []string{"", ".5", "-1", "1e3", "1,5", "99999999999", "0.12345678901"} {
		if u, err := money.Parse(bad); err == nil {
			t.Errorf("%q gave %s", bad, u)
		}
	}
}

func TestCost(t *testing.T) {
	p := money.Price{Input: "4", Output: "20", CacheRead: "0.20", CacheWrite: "5", CacheWrite1h: "8"}
	got, err := p.Cost(event.Tokens{Input: 1000, Output: 500, CacheRead: 10_000, CacheWrite: 3000, CacheWrite1h: 1000})
	// 0.004 + 0.01 + 0.002 + 0.01 + 0.008
	if err != nil || got.String() != "0.034" {
		t.Errorf("%s, %v", got, err)
	}
}

func TestDefaultPrice(t *testing.T) {
	p, ok := money.DefaultPrice("claude-opus-5-5[1m]")
	if !ok || p.Model != "claude-opus-5-5" || p.CacheWrite != "5.00" || p.CacheWrite1h != "8.00" {
		t.Fatalf("%+v %v", p, ok)
	}
	if p, _ := money.DefaultPrice("claude-opus-5"); p.Model != "claude-opus-5" {
		t.Errorf("%+v", p)
	}
	if _, ok := money.DefaultPrice("gpt-5"); ok {
		t.Error("priced an unknown model")
	}
	cost, err := p.Cost(event.Tokens{Input: 1_000_000, Output: 100_000})
	if err != nil || cost.String() != "6.00" {
		t.Errorf("%s %v", cost, err)
	}
}
