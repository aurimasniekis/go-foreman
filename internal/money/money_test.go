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
