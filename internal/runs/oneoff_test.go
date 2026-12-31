package runs_test

import (
	"context"
	"log/slog"
	"testing"

	"github.com/aurimasniekis/go-x/sqlitedb/sqlitetest"

	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/storetest"
)

// A caller who leaves once the run is stored still gets it: an error would not
// keep the answer for a retry, which would start a second run.
func TestOneOffReportsARunStoredForACallerWhoLeft(t *testing.T) {
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	// The commit no longer listens to the caller once this is called.
	st := storetest.Open(t, sqlitetest.CommitFault(func(name string) error {
		if name == "run.create" {
			leave()
		}
		return nil
	}))
	if _, err := st.Write().Exec(`INSERT INTO images (id, ref, name, is_default, created_at, updated_at)
		VALUES ('img_1', 'foreman-claude:dev', 'Claude', 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	run, err := runs.New(st, t.TempDir(), slog.New(slog.DiscardHandler)).StartOneOff(ctx, spec.Task{Prompt: "Hi."})
	if ctx.Err() == nil {
		t.Fatal("the caller did not leave")
	}
	if err != nil || run.State != runs.StateQueued {
		t.Errorf("%+v, %v", run, err)
	}
}
