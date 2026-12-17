// Package event defines what happens during a run, in one form for the live
// view, the history and every AI runtime.
package event

import (
	"encoding/json"
	"fmt"
	"time"
)

// Version is the envelope version. Readers accept older ones; a change that
// would break them raises it.
const Version = 1

// Type names what happened. The payload type is given with each constant.
type Type string

// Event types.
const (
	TypeRunState       Type = "run.state"       // RunState
	TypeLog            Type = "log"             // Log
	TypeSession        Type = "session.started" // Session
	TypeMessage        Type = "message"         // Text: Markdown written by the model
	TypeThinking       Type = "thinking"        // Text
	TypePrompt         Type = "prompt"          // Text: what was typed into the session
	TypeToolCall       Type = "tool.call"       // ToolCall
	TypeToolResult     Type = "tool.result"     // ToolResult
	TypeUsage          Type = "usage"           // Usage
	TypeResultAccepted Type = "result.accepted" // Submission
	TypeResultRejected Type = "result.rejected" // Submission
	TypeError          Type = "error"           // Failure
)

// Source says which component produced an event.
type Source string

// Sources.
const (
	SourceServer  Source = "server"
	SourceAgent   Source = "agent"
	SourceRunner  Source = "runner"
	SourceRuntime Source = "runtime"
)

// Event is the envelope. Sequence numbers start at 1 and have no gaps: while
// an event travels from the runner they count within the attempt, once the
// server stored it they count within the run.
type Event struct {
	V       int       `json:"v"`
	RunID   string    `json:"run_id,omitempty"`
	Attempt int       `json:"attempt,omitempty"`
	Seq     int64     `json:"seq"`
	Time    time.Time `json:"time"`
	Type    Type      `json:"type"`
	Source  Source    `json:"source"`
	// Correlation links the events of one thing: a tool call and its result,
	// or the parts of one message.
	Correlation string          `json:"correlation_id,omitempty"`
	Payload     json.RawMessage `json:"payload"`
}

// Draft is an event before it has an envelope.
type Draft struct {
	Time        time.Time // zero: when it is recorded
	Type        Type
	Source      Source
	Correlation string
	Payload     any
}

// Seal gives a draft its envelope.
func (d Draft) Seal(seq int64, now time.Time) (Event, error) {
	body, err := json.Marshal(d.Payload)
	if err != nil {
		return Event{}, fmt.Errorf("encode %s event: %w", d.Type, err)
	}
	if d.Time.IsZero() {
		d.Time = now
	}
	return Event{V: Version, Seq: seq, Time: d.Time.UTC(), Type: d.Type, Source: d.Source, Correlation: d.Correlation, Payload: body}, nil
}

// MaxText is how much of one text an event carries. The complete transcript
// is kept as a log of the run.
const MaxText = 128 << 10

// Text is a piece of text, cut to MaxText.
type Text struct {
	Text string `json:"text"`
	// Size is the original length in bytes when the text was cut.
	Size int `json:"size,omitempty"`
}

// Cut makes a Text, shortening it at a character boundary when necessary.
func Cut(s string) Text {
	if len(s) <= MaxText {
		return Text{Text: s}
	}
	n := MaxText
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return Text{Text: s[:n], Size: len(s)}
}

// RunState is a change of the run's state.
type RunState struct {
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// Log is a line about what Foreman itself is doing.
type Log struct {
	Level   string `json:"level"`
	Message string `json:"message"`
}

// Session describes the started AI runtime.
type Session struct {
	Runtime string `json:"runtime"`
	Version string `json:"version,omitempty"`
	Model   string `json:"model,omitempty"`
}

// ToolKind groups tools the interface shows alike.
type ToolKind string

// Tool kinds.
const (
	ToolCommand ToolKind = "command"
	ToolRead    ToolKind = "read"
	ToolEdit    ToolKind = "edit"
	ToolWrite   ToolKind = "write"
	ToolSearch  ToolKind = "search"
	ToolWeb     ToolKind = "web"
	ToolMCP     ToolKind = "mcp"
	ToolResults ToolKind = "result" // Foreman's own result tools
	ToolAgent   ToolKind = "subagent"
	ToolPlan    ToolKind = "plan"
	ToolOther   ToolKind = "other"
)

// ToolCall is a tool the model asked for.
type ToolCall struct {
	Kind ToolKind `json:"kind"`
	// Tool is the name; for MCP without the server.
	Tool   string `json:"tool"`
	Server string `json:"server,omitempty"`
	// Title is one line that says what the call does.
	Title string `json:"title"`
	// Input is the complete input, or cut JSON text in InputText.
	Input     json.RawMessage `json:"input,omitempty"`
	InputText *Text           `json:"input_text,omitempty"`
}

// ToolStatus is how a tool call ended.
type ToolStatus string

// Tool statuses. Denied means the task's policy refused the call, interrupted
// that the run was stopped during it.
const (
	ToolOK          ToolStatus = "ok"
	ToolFailed      ToolStatus = "error"
	ToolDenied      ToolStatus = "denied"
	ToolInterrupted ToolStatus = "interrupted"
)

// ToolResult is the outcome of a tool call.
type ToolResult struct {
	Status ToolStatus `json:"status"`
	// Output is what the model saw.
	Output Text `json:"output"`
	// Stderr is set for commands that wrote to it.
	Stderr *Text `json:"stderr,omitempty"`
	// File is set when the call changed a file.
	File *FileChange `json:"file,omitempty"`
	// DurationMS is the time since the call.
	DurationMS int64 `json:"duration_ms,omitempty"`
}

// FileChange is a file the runtime created or changed.
type FileChange struct {
	Path    string `json:"path"`
	Created bool   `json:"created,omitempty"`
	Hunks   []Hunk `json:"hunks,omitempty"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	// Cut is true when the hunks do not show the whole change.
	Cut bool `json:"cut,omitempty"`
}

// Hunk is a part of a unified diff. Every line starts with " ", "+" or "-".
type Hunk struct {
	OldStart int      `json:"old_start"`
	OldLines int      `json:"old_lines"`
	NewStart int      `json:"new_start"`
	NewLines int      `json:"new_lines"`
	Lines    []string `json:"lines"`
}

// Tokens counts tokens.
type Tokens struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	// CacheWrite1h is the part of CacheWrite that is kept for an hour, which
	// costs more. Only the provider broker knows it.
	CacheWrite1h int64 `json:"cache_write_1h,omitempty"`
}

// Add is the sum.
func (t Tokens) Add(o Tokens) Tokens {
	return Tokens{
		Input: t.Input + o.Input, Output: t.Output + o.Output, CacheRead: t.CacheRead + o.CacheRead,
		CacheWrite: t.CacheWrite + o.CacheWrite, CacheWrite1h: t.CacheWrite1h + o.CacheWrite1h,
	}
}

// Total is the sum of all four.
func (t Tokens) Total() int64 { return t.Input + t.Output + t.CacheRead + t.CacheWrite }

// Counted is what token limits count. Tokens read from the cache are left out:
// every request repeats them, at a tenth of the price. The cost includes them.
func (t Tokens) Counted() int64 { return t.Input + t.Output + t.CacheWrite }

// Usage is the run's consumption so far, not since the last event.
type Usage struct {
	Models map[string]Tokens `json:"models"`
	// ContextPercent is how full the context window is.
	ContextPercent float64 `json:"context_percent,omitempty"`
	// Final is true for the count the runtime reports at its end, which
	// includes requests that no message shows.
	Final bool `json:"final,omitempty"`
}

// Submission is a result the runtime submitted.
type Submission struct {
	Kind string `json:"kind"`
	// Name is the file name for files.
	Name string `json:"name,omitempty"`
	Size int64  `json:"size,omitempty"`
	// Problems say why a submission was rejected.
	Problems []string `json:"problems,omitempty"`
}

// Failure is an error of the runtime or its provider.
type Failure struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
	// Status is the HTTP status of a provider's error, when there was one.
	Status int `json:"status,omitempty"`
	// Retrying is true when the runtime tries again by itself.
	Retrying bool `json:"retrying,omitempty"`
}
