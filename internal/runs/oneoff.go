package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/internal/task"
)

// A one-off run chooses its own prompt, image, credential, network and tools,
// as a task does. So whoever calls these two checks that the caller may both
// write and run tasks; nothing else starts a one-off run.

// StartOneOff queues a run of a definition that is no task's.
func (s *Service) StartOneOff(ctx context.Context, def spec.Task) (Run, error) {
	return s.oneOff(ctx, Trigger{Kind: "manual"}, "", func(*sqlitedb.Tx) (spec.Task, error) { return def, nil })
}

// CheckCaller refuses a caller who may no longer make the change that ctx
// names the permissions of. It is for an answer that is given again without
// storing anything.
func (s *Service) CheckCaller(ctx context.Context) error {
	return s.st.Tx(ctx, "run.create", func(*sqlitedb.Tx) error { return nil })
}

// RerunOneOff starts a one-off run again from the definition it keeps.
func (s *Service) RerunOneOff(ctx context.Context, id string) (Run, error) {
	return s.oneOff(ctx, Trigger{Kind: "rerun", ID: id}, id, func(tx *sqlitedb.Tx) (spec.Task, error) {
		var def spec.Task
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT definition FROM runs WHERE id = ? AND task_id = ?`, id, task.OneOffID).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return def, apperr.New(apperr.CodeNotFound, "no such run")
		}
		if err != nil {
			return def, err
		}
		return def, json.Unmarshal([]byte(raw), &def)
	})
}

func (s *Service) oneOff(ctx context.Context, trigger Trigger, rerunOf string, definition func(*sqlitedb.Tx) (spec.Task, error)) (Run, error) {
	id, err := ulid.NewPrefixed("run")
	if err != nil {
		return Run{}, err
	}
	err = s.st.Tx(ctx, "run.create", func(tx *sqlitedb.Tx) error {
		def, err := definition(tx)
		if err != nil {
			return err
		}
		// Also a stored definition: today's policy may refuse it.
		if err := task.CheckOneOff(ctx, tx, &def); err != nil {
			return err
		}
		raw, err := json.Marshal(def)
		if err != nil {
			return err
		}
		number, err := nextNumber(ctx, tx, task.OneOffID)
		if err != nil {
			return err
		}
		run, policy, err := task.ResolveOneOff(ctx, tx, def, task.RunMeta{ID: id, Number: number, TriggerKind: trigger.Kind, TriggerName: trigger.ID})
		if err != nil {
			return err
		}
		if err := insert(ctx, tx, newRun{run: run, policy: policy, trigger: trigger, rerunOf: rerunOf, state: StateQueued, definition: string(raw)}); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "run", Action: "create", ID: id, Name: run.Name(), Version: 1, Details: oneOffDetails(def, run, trigger)})
	})
	if err != nil {
		return Run{}, err
	}
	// The run is stored, so it is reported also to a caller who has gone: a
	// failure would not keep the answer for a retry, which would start another.
	return s.created(context.WithoutCancel(ctx), id)
}

// oneOffDetails is what the audit log keeps of a one-off run, whose definition
// goes with the run: never the prompt, also not as a name, or the environment.
func oneOffDetails(def spec.Task, run spec.Run, trigger Trigger) map[string]any {
	servers := []string{}
	for _, g := range run.Tools.MCP {
		servers = append(servers, g.Server)
	}
	d := map[string]any{
		"task": run.TaskSlug, "number": run.Number, "trigger": trigger.Kind, "state": StateQueued, "one_off": true,
		"image": run.Container.Image, "network": run.Container.Network.Policy, "mcp_servers": servers,
	}
	if !task.NamedByPrompt(def) {
		d["name"] = def.Name
	}
	return d
}
