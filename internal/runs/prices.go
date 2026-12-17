package runs

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/llm/core"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/money"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// ModelPrice is a model's price and where it comes from.
type ModelPrice struct {
	money.Price
	// Custom is set for a price stored here; the rest are Anthropic's list
	// prices that ship with Foreman.
	Custom bool `json:"custom"`
	// ListPrice says the model has a list price: removing a stored price
	// brings it back.
	ListPrice bool       `json:"list_price"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// Prices lists the stored prices and the list prices of the other models.
func (s *Service) Prices(ctx context.Context) ([]ModelPrice, error) {
	rows, err := s.st.Read().QueryContext(ctx, `SELECT model, input, output, cache_read, cache_write, cache_write_1h, updated_at FROM prices`)
	out, err := store.Collect(rows, err, func(r *sql.Rows) (ModelPrice, error) {
		p := ModelPrice{Custom: true}
		var at int64
		err := r.Scan(&p.Model, &p.Input, &p.Output, &p.CacheRead, &p.CacheWrite, &p.CacheWrite1h, &at)
		p.UpdatedAt = millis(at)
		return p, err
	})
	if err != nil {
		return nil, err
	}
	for _, d := range money.Defaults {
		if !slices.ContainsFunc(out, func(p ModelPrice) bool { return p.Model == d.Model }) {
			out = append(out, ModelPrice{Price: d})
		}
	}
	for i := range out {
		_, out[i].ListPrice = money.DefaultPrice(out[i].Model)
	}
	slices.SortFunc(out, func(a, b ModelPrice) int { return strings.Compare(a.Model, b.Model) })
	return out, nil
}

// SetPrice stores a model's price, in place of its list price.
func (s *Service) SetPrice(ctx context.Context, p money.Price) (ModelPrice, error) {
	var v apperr.Validation
	p.Model = strings.TrimSpace(p.Model)
	v.Check(p.Model != "" && !strings.ContainsAny(p.Model, " \t"), "model", "must be a model ID, such as claude-opus-5-5")
	for _, f := range []struct {
		name string
		r    *core.Rate
		need bool
	}{{"input", &p.Input, true}, {"output", &p.Output, true}, {"cache_read", &p.CacheRead, false}, {"cache_write", &p.CacheWrite, false}, {"cache_write_1h", &p.CacheWrite1h, false}} {
		*f.r = core.Rate(strings.TrimSpace(string(*f.r)))
		if *f.r == "" && !f.need {
			continue
		}
		u, err := money.Parse(string(*f.r))
		v.Check(err == nil && u >= 0, f.name, "must be US dollars per million tokens, such as 3 or 0.30")
	}
	if err := v.Err(); err != nil {
		return ModelPrice{}, err
	}
	err := s.st.Tx(ctx, "price.set", func(tx *sqlitedb.Tx) error {
		now := tx.NowMillis()
		if _, err := tx.ExecContext(ctx, `INSERT INTO prices (model, input, output, cache_read, cache_write, cache_write_1h, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (model) DO UPDATE SET input = excluded.input, output = excluded.output, cache_read = excluded.cache_read,
			cache_write = excluded.cache_write, cache_write_1h = excluded.cache_write_1h, updated_at = excluded.updated_at`,
			p.Model, string(p.Input), string(p.Output), string(p.CacheRead), string(p.CacheWrite), string(p.CacheWrite1h), now); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "price", Action: "update", ID: p.Model, Name: p.Model,
			Details: map[string]any{"input": p.Input, "output": p.Output}})
	})
	if err != nil {
		return ModelPrice{}, err
	}
	now := time.Now().UTC()
	_, listed := money.DefaultPrice(p.Model)
	return ModelPrice{Price: p, Custom: true, ListPrice: listed, UpdatedAt: &now}, nil
}

// DeletePrice removes a stored price; the list price, if any, applies again.
func (s *Service) DeletePrice(ctx context.Context, model string) error {
	return s.st.Tx(ctx, "price.delete", func(tx *sqlitedb.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM prices WHERE model = ?`, model)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return apperr.New(apperr.CodeNotFound, "no stored price for %s", model)
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "price", Action: "delete", ID: model, Name: model})
	})
}
