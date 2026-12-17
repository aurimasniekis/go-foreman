package spec

import "encoding/json"

// Task is what a revision of a task says. A zero number takes the default of
// the settings and -1 means no limit, where having none is possible.
type Task struct {
	Name        string            `json:"name" maxLength:"200"`
	Description string            `json:"description,omitempty" maxLength:"4000"`
	Icon        string            `json:"icon,omitempty" maxLength:"64"`
	Labels      map[string]string `json:"labels,omitempty"`

	// Prompt is Markdown with {{ input.name }} placeholders.
	Prompt string `json:"prompt" doc:"Markdown. {{ input.name }}, {{ run.id }}, {{ task.slug }} and {{ trigger.kind }} are replaced."`
	// Instructions are added to Foreman's own system instructions.
	Instructions string          `json:"instructions,omitempty" doc:"Added to Foreman's system instructions"`
	InputSchema  json.RawMessage `json:"input_schema,omitempty" doc:"JSON Schema (draft 2020-12 or draft-07) of an object; empty: the task takes no input"`

	Runtime     TaskRuntime `json:"runtime,omitzero"`
	Container   Container   `json:"container,omitzero"`
	Placement   Placement   `json:"placement,omitzero"`
	Tools       Tools       `json:"tools,omitzero"`
	Result      Result      `json:"result,omitzero"`
	Limits      Limits      `json:"limits,omitzero"`
	Concurrency Concurrency `json:"concurrency,omitzero"`
	Retry       Retry       `json:"retry,omitzero"`
	Retention   Retention   `json:"retention,omitzero"`
	Persistence Persistence `json:"persistence,omitzero"`
}

// TaskRuntime adds the choice of a credential to Runtime.
type TaskRuntime struct {
	Runtime
	// Pool and Credential are IDs; at most one is set. Neither uses the
	// default pool.
	Pool       string `json:"pool,omitempty" doc:"Credential pool ID; empty: the default pool"`
	Credential string `json:"credential,omitempty" doc:"One credential's ID, instead of a pool"`
}

// Placement restricts which execution agents may take the runs.
type Placement struct {
	Agents []string          `json:"agents,omitempty" doc:"IDs of allowed execution agents; empty: any"`
	Labels map[string]string `json:"labels,omitempty" doc:"Labels the agent must have"`
}

// Overlap policies.
const (
	OverlapQueue    = "queue"
	OverlapParallel = "parallel"
	OverlapSkip     = "skip"
	OverlapReplace  = "replace"
)

// Concurrency says what happens when runs of a task overlap.
type Concurrency struct {
	MaxRuns int    `json:"max_runs,omitempty" minimum:"0" doc:"Runs of this task at once; 0: one, or no limit with the parallel policy"`
	Overlap string `json:"overlap,omitempty" enum:"queue,parallel,skip,replace" doc:"queue: wait; parallel: run together; skip: start nothing; replace: cancel the older runs"`
}

// Limit is how many runs may be active, or 0 for any number.
func (c Concurrency) Limit() int {
	if c.MaxRuns == 0 && c.Overlap != OverlapParallel {
		return 1
	}
	return c.MaxRuns
}

// Retry says how often infrastructure failures are tried again. What the
// model reports as failed is never retried.
type Retry struct {
	MaxAttempts    int   `json:"max_attempts,omitempty" minimum:"0" maximum:"10" doc:"Attempts in total"`
	BackoffSeconds int64 `json:"backoff_seconds,omitempty" minimum:"0" maximum:"86400" doc:"Pause before the second attempt; it doubles each time"`
}

// Retention says how many days files are kept after a run ended.
type Retention struct {
	LogsDays      int  `json:"logs_days,omitempty" minimum:"-1" doc:"Days to keep events, transcript and terminal recording; 0: the default, -1: forever"`
	ArtifactsDays int  `json:"artifacts_days,omitempty" minimum:"-1" doc:"Days to keep submitted results; 0: the default, -1: forever"`
	WorkspaceDays int  `json:"workspace_days,omitempty" minimum:"-1" doc:"Days to keep the archive of /workspace, when one is kept; 0: the default, -1: forever"`
	KeepWorkspace bool `json:"keep_workspace,omitempty" doc:"Archive /workspace after the run"`
}

// Policy is the part of a run's configuration that the server acts on. The
// container never sees it.
type Policy struct {
	Pool        string      `json:"pool,omitempty"`
	Credential  string      `json:"credential,omitempty"`
	Placement   Placement   `json:"placement"`
	Concurrency Concurrency `json:"concurrency"`
	Retry       Retry       `json:"retry"`
	Retention   Retention   `json:"retention"`
}

// Kinds of what a task keeps between its runs.
const (
	StateMemory  = "memory"
	StateStorage = "storage"
)

// When a run's memory and storage are kept.
const (
	SaveSuccess = "success" // only from succeeded runs
	SaveAlways  = "always"  // also from failed, timed-out and over-budget runs
)

// Limits of what a task keeps.
const (
	MemoryMaxMB      = 16
	MemoryMaxFiles   = 1000
	StorageDefaultMB = 256
	StorageMaxMB     = 1024
	StorageMaxFiles  = 100_000
	// StateFormat is how kept versions are stored: a tar stream compressed
	// with zstd.
	StateFormat = "tar+zstd"
)

// Persistence says what a task keeps between its runs. Each kept directory
// is stored on the server as versions; a run starts from the newest one.
type Persistence struct {
	Memory    bool   `json:"memory,omitempty" doc:"Keep Claude Code's auto memory (/memory) between runs"`
	Storage   bool   `json:"storage,omitempty" doc:"Keep the files in /storage between runs"`
	StorageMB int64  `json:"storage_mb,omitempty" minimum:"0" maximum:"1024" doc:"Most /storage may hold; 0: 256"`
	Save      string `json:"save,omitempty" enum:"success,always" doc:"success: keep what succeeded runs leave; always: also failed, timed-out and over-budget runs. Cancelled runs never save"`
}

// Kinds lists what is kept, in a stable order.
func (p Persistence) Kinds() []string {
	var out []string
	if p.Memory {
		out = append(out, StateMemory)
	}
	if p.Storage {
		out = append(out, StateStorage)
	}
	return out
}

// Enabled reports whether anything is kept.
func (p Persistence) Enabled() bool { return p.Memory || p.Storage }

// Limit is the most a kind may hold, in bytes before compression and in
// entries.
func (p Persistence) Limit(kind string) (bytes int64, files int) {
	if kind == StateMemory {
		return MemoryMaxMB << 20, MemoryMaxFiles
	}
	mb := p.StorageMB
	if mb <= 0 {
		mb = StorageDefaultMB
	}
	return min(mb, StorageMaxMB) << 20, StorageMaxFiles
}

// Saves reports whether a run that ended in state keeps its memory and
// storage.
func (p Persistence) Saves(state string) bool {
	switch state {
	case StateSucceeded:
		return true
	case StateFailed, StateTimedOut, StateBudgetExceeded:
		return p.Save == SaveAlways
	}
	return false
}
