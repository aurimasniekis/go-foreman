// Package runtime is the boundary between Foreman's runner and an AI runtime.
package runtime

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// TerminalDir is where, under the state directory, a runtime records its
// terminal (a go-x term/recording directory) for the live view and replay.
const TerminalDir = "terminal"

// TerminalSegmentBytes keeps recording segments small, so the runner reads
// only the newest when it is asked for what is new.
const TerminalSegmentBytes = 1 << 20

// Runtime runs one attempt with an AI program.
type Runtime interface {
	// Name is the value of spec.Runtime.Name.
	Name() string
	// Validate refuses what the runtime cannot do, before anything starts.
	Validate(run spec.Run) error
	// Execute works until the task is done, has failed, or ctx ends. When ctx
	// was cancelled with a *Stop cause, the outcome is the one it names.
	Execute(ctx context.Context, env Env) spec.Outcome
}

// Results is what a runtime needs to know about the submitted result.
type Results interface {
	Missing() []string
	Failure() string
	// Events returns what happened to submissions since the last call; the
	// runtime emits it.
	Events() []event.Draft
}

// Env is what the runner provides to a runtime.
type Env struct {
	Run     spec.Run
	Secrets spec.Secrets
	// Emit records an event.
	Emit func(event.Draft)
	// Tools is the MCP server with Foreman's result tools.
	Tools   *mcp.Server
	Results Results
	// Gateway is the base URL of Foreman's gateways inside the container.
	Gateway string
	// Self is the runner binary, which the runtime calls back.
	Self string
	// Dirs.
	Work, Output string
	State        string // kept with the run
	Private      string // memory-backed, for sockets and secrets
	// Memory and Storage are kept between the task's runs, when
	// Run.Persistence asks for them.
	Memory, Storage string
}

// Stop is the cause a run's context is cancelled with.
type Stop struct{ Outcome spec.Outcome }

func (s *Stop) Error() string { return "stopped: " + s.Outcome.State }
