// Package claude turns Claude Code into Foreman's AI runtime: it starts an
// interactive session, follows it and translates its transcript into events.
package claude

import (
	"encoding/json"
	"maps"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/claude/transcript"

	"github.com/aurimasniekis/go-foreman/internal/event"
)

// ResultServer is the name of Foreman's own MCP server in the session.
const ResultServer = "foreman"

const (
	maxInput     = 64 << 10
	maxDiffLines = 2000
	maxTitle     = 200
)

// Normalizer translates transcript records into events. It keeps the state
// that links calls to results; feed it every record once, in order.
type Normalizer struct {
	usage   transcript.UsageCounter
	last    map[string]transcript.TokenCounts
	started map[string]time.Time // call ID to time
	turns   map[string]struct{}  // message IDs of the model's answers
	context float64
}

// Turns is how many times the model answered.
func (n *Normalizer) Turns() int { return len(n.turns) }

// Tokens is the consumption of all models so far.
func (n *Normalizer) Tokens() event.Tokens { return tokens(n.usage.Usage().Total()) }

// SetContext notes how full the context window is, for the next usage event.
func (n *Normalizer) SetContext(percent float64) { n.context = percent }

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// extra holds the fields of a user record that the transcript module does not
// decode.
type extra struct {
	IsMeta             bool            `json:"isMeta"`
	ToolUseResult      json.RawMessage `json:"toolUseResult"`
	ToolDenialKind     string          `json:"toolDenialKind"`
	PermissionDecision struct {
		Decision string `json:"decision"`
	} `json:"permissionDecision"`
	APIErrorStatus int `json:"apiErrorStatus"`
}

// Feed translates one record.
func (n *Normalizer) Feed(r transcript.Record) []event.Draft {
	if n.started == nil {
		n.started = map[string]time.Time{}
	}
	at, _ := r.Time()
	n.usage.Feed(r)
	var out []event.Draft
	add := func(t event.Type, correlation string, payload any) {
		out = append(out, event.Draft{Time: at, Type: t, Source: event.SourceRuntime, Correlation: correlation, Payload: payload})
	}
	switch {
	case r.Message == nil:
	case r.IsAPIErrorMessage:
		var x extra
		_ = json.Unmarshal(r.Raw, &x)
		add(event.TypeError, r.Message.ID, event.Failure{Code: orDefault(r.APIError, "api_error"), Message: event.Cut(r.Message.Text()).Text, Status: x.APIErrorStatus})
	case r.Type == "assistant":
		n.assistant(r, at, add)
	case r.Type == "user":
		n.user(r, at, add)
	}
	if u, changed := n.currentUsage(r); changed {
		add(event.TypeUsage, "", u)
	}
	return out
}

func blocks(raw json.RawMessage) []block {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return []block{{Type: "text", Text: text}}
	}
	var bs []block
	_ = json.Unmarshal(raw, &bs)
	return bs
}

func (n *Normalizer) assistant(r transcript.Record, at time.Time, add func(event.Type, string, any)) {
	if n.turns == nil {
		n.turns = map[string]struct{}{}
	}
	n.turns[r.Message.ID] = struct{}{}
	for _, b := range blocks(r.Message.Content) {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				add(event.TypeMessage, r.Message.ID, event.Cut(b.Text))
			}
		case "thinking":
			if strings.TrimSpace(b.Thinking) != "" {
				add(event.TypeThinking, r.Message.ID, event.Cut(b.Thinking))
			}
		case "tool_use", "server_tool_use":
			n.started[b.ID] = at
			add(event.TypeToolCall, b.ID, describe(b.Name, b.Input))
		}
	}
}

func (n *Normalizer) user(r transcript.Record, at time.Time, add func(event.Type, string, any)) {
	var x extra
	_ = json.Unmarshal(r.Raw, &x)
	for _, b := range blocks(r.Message.Content) {
		switch b.Type {
		case "text":
			if !x.IsMeta && !strings.HasPrefix(b.Text, "[Request interrupted by user") {
				add(event.TypePrompt, "", event.Cut(b.Text))
			}
		case "tool_result":
			res := result(b, x)
			if t, ok := n.started[b.ToolUseID]; ok && !at.IsZero() && at.After(t) {
				res.DurationMS = at.Sub(t).Milliseconds()
			}
			delete(n.started, b.ToolUseID)
			add(event.TypeToolResult, b.ToolUseID, res)
		}
	}
}

func result(b block, x extra) event.ToolResult {
	res := event.ToolResult{Status: event.ToolOK, Output: event.Cut(contentText(b.Content))}
	switch {
	case x.ToolDenialKind == "user-rejected": // there is no user; the runner stopped the session
		res.Status, res.Output = event.ToolInterrupted, event.Cut("The run was stopped during this call.")
	case x.ToolDenialKind != "" || x.PermissionDecision.Decision == "reject":
		res.Status = event.ToolDenied
	case b.IsError:
		res.Status = event.ToolFailed
	}
	var u struct {
		Stderr          string `json:"stderr"`
		FilePath        string `json:"filePath"`
		Type            string `json:"type"`
		Content         string `json:"content"`
		StructuredPatch []struct {
			OldStart int      `json:"oldStart"`
			OldLines int      `json:"oldLines"`
			NewStart int      `json:"newStart"`
			NewLines int      `json:"newLines"`
			Lines    []string `json:"lines"`
		} `json:"structuredPatch"`
	}
	if res.Status != event.ToolOK || json.Unmarshal(x.ToolUseResult, &u) != nil {
		return res
	}
	if u.Stderr != "" {
		t := event.Cut(u.Stderr)
		res.Stderr = &t
	}
	if u.FilePath == "" || u.StructuredPatch == nil {
		return res
	}
	f := &event.FileChange{Path: u.FilePath, Created: u.Type == "create"}
	if f.Created && len(u.StructuredPatch) == 0 && u.Content != "" {
		lines := strings.Split(strings.TrimSuffix(u.Content, "\n"), "\n")
		h := event.Hunk{NewStart: 1, NewLines: len(lines)}
		for _, l := range lines {
			h.Lines = append(h.Lines, "+"+l)
		}
		f.Hunks = append(f.Hunks, h)
	}
	for _, p := range u.StructuredPatch {
		f.Hunks = append(f.Hunks, event.Hunk(p))
	}
	shown := 0
	for i, h := range f.Hunks {
		for _, l := range h.Lines {
			switch {
			case strings.HasPrefix(l, "+"):
				f.Added++
			case strings.HasPrefix(l, "-"):
				f.Removed++
			}
		}
		if room := max(maxDiffLines-shown, 0); len(h.Lines) > room {
			f.Hunks[i].Lines, f.Cut = h.Lines[:room], true
		}
		shown += len(f.Hunks[i].Lines)
	}
	res.File = f
	return res
}

func contentText(raw json.RawMessage) string {
	var parts []string
	for _, b := range blocks(raw) {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "tool_reference", "":
		default:
			parts = append(parts, "["+b.Type+"]")
		}
	}
	return strings.Join(parts, "\n")
}

func (n *Normalizer) currentUsage(r transcript.Record) (event.Usage, bool) {
	u := n.usage.Usage()
	out := event.Usage{Models: map[string]event.Tokens{}, ContextPercent: n.context}
	if r.ModelUsage != nil {
		for model, m := range r.ModelUsage {
			out.Models[model] = tokens(m.Tokens)
		}
		out.Final = true
		return out, true
	}
	if maps.Equal(u.Models, n.last) {
		return out, false
	}
	n.last = u.Models
	for model, c := range u.Models {
		out.Models[model] = tokens(c)
	}
	return out, true
}

func tokens(c transcript.TokenCounts) event.Tokens {
	return event.Tokens{Input: c.Input, Output: c.Output, CacheRead: c.CacheRead, CacheWrite: c.CacheCreation}
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// kinds maps Claude Code's tools to how they are shown, and to the input
// field that says most about a call.
//
//nolint:gochecknoglobals // read-only table
var kinds = map[string]struct {
	kind  event.ToolKind
	title string
}{
	"Bash":         {event.ToolCommand, "command"},
	"BashOutput":   {event.ToolCommand, "bash_id"},
	"KillShell":    {event.ToolCommand, "shell_id"},
	"Monitor":      {event.ToolCommand, "command"},
	"Read":         {event.ToolRead, "file_path"},
	"Edit":         {event.ToolEdit, "file_path"},
	"MultiEdit":    {event.ToolEdit, "file_path"},
	"NotebookEdit": {event.ToolEdit, "notebook_path"},
	"Write":        {event.ToolWrite, "file_path"},
	"Glob":         {event.ToolSearch, "pattern"},
	"Grep":         {event.ToolSearch, "pattern"},
	"LS":           {event.ToolSearch, "path"},
	"ToolSearch":   {event.ToolSearch, "query"},
	"WebFetch":     {event.ToolWeb, "url"},
	"WebSearch":    {event.ToolWeb, "query"},
	"Agent":        {event.ToolAgent, "description"},
	"Task":         {event.ToolAgent, "description"},
	"TodoWrite":    {event.ToolPlan, ""},
	"TaskCreate":   {event.ToolPlan, "subject"},
	"TaskUpdate":   {event.ToolPlan, "taskId"},
	"Skill":        {event.ToolOther, "skill"},
}

// SplitMCP splits the name of an MCP tool, mcp__server__tool.
func SplitMCP(name string) (server, tool string, ok bool) {
	rest, ok := strings.CutPrefix(name, "mcp__")
	if !ok {
		return "", "", false
	}
	return strings.Cut(rest, "__")
}

func describe(name string, input json.RawMessage) event.ToolCall {
	c := event.ToolCall{Kind: event.ToolOther, Tool: name, Title: name}
	if server, tool, ok := SplitMCP(name); ok {
		c.Kind, c.Server, c.Tool, c.Title = event.ToolMCP, server, tool, server+" · "+tool
		if server == ResultServer {
			c.Kind = event.ToolResults
		}
	} else if k, ok := kinds[name]; ok {
		c.Kind = k.kind
		var fields map[string]any
		if k.title != "" && json.Unmarshal(input, &fields) == nil {
			if s, ok := fields[k.title].(string); ok && s != "" {
				c.Title = oneLine(s)
			}
		}
	}
	if len(input) <= maxInput {
		c.Input = input
	} else {
		t := event.Cut(string(input))
		c.InputText = &t
	}
	return c
}

func oneLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	if r := []rune(s); len(r) > maxTitle {
		s = string(r[:maxTitle]) + "…"
	}
	return s
}
