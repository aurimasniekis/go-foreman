// Package spec holds what a task asks for and what one run of it was resolved
// to. These documents are stored, sent between Foreman's parts and never
// contain secrets.
package spec

import (
	"encoding/json"
	"time"
)

// Run is the complete, immutable configuration of one run.
type Run struct {
	RunID    string `json:"run_id"`
	TaskID   string `json:"task_id"`
	TaskSlug string `json:"task_slug"`
	TaskName string `json:"task_name"`
	Number   int64  `json:"number"`
	Revision int64  `json:"revision"`
	// Prompt is the rendered task prompt, Harness the rendered instructions
	// about working under Foreman.
	Prompt    string          `json:"prompt"`
	Harness   string          `json:"harness"`
	Input     json.RawMessage `json:"input,omitempty"`
	Runtime   Runtime         `json:"runtime"`
	Container Container       `json:"container"`
	Tools     Tools           `json:"tools"`
	Result    Result          `json:"result"`
	Limits    Limits          `json:"limits"`
	// Persistence is what the run starts from and leaves for the next runs.
	Persistence Persistence `json:"persistence,omitzero"`
}

// Name is how people refer to a run, such as parse-feed/11.
func (r Run) Name() string { return r.TaskSlug + "/" + json.Number(itoa(r.Number)).String() }

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// RuntimeClaudeCode is the only AI runtime.
const RuntimeClaudeCode = "claude-code"

// MaxModelName is the longest model ID, in characters; the maxLength tags on
// model names say the same.
const MaxModelName = 200

// Runtime selects the AI runtime.
type Runtime struct {
	Name   string `json:"name,omitempty" enum:"claude-code"`
	Model  string `json:"model,omitempty" maxLength:"200" doc:"Model ID; empty uses the default of the settings"`
	Effort string `json:"effort,omitempty" enum:"low,medium,high,xhigh,max"`
}

// Network policies.
const (
	NetworkGateway   = "gateway"   // no network; only Foreman's gateways
	NetworkAllowlist = "allowlist" // also the listed hosts, through Foreman
	NetworkFull      = "full"      // unrestricted
)

// Container describes the sandbox.
type Container struct {
	Image string `json:"image,omitempty"`
	// Pull is when to look for a newer image.
	Pull      string            `json:"pull,omitempty" enum:"missing,always,never"`
	CPUMillis int64             `json:"cpu_millis,omitempty" minimum:"0" doc:"Thousandths of a CPU core"`
	MemoryMB  int64             `json:"memory_mb,omitempty" minimum:"0"`
	DiskMB    int64             `json:"disk_mb,omitempty" minimum:"0"`
	TmpMB     int64             `json:"tmp_mb,omitempty" minimum:"0"`
	PIDs      int64             `json:"pids,omitempty" minimum:"0"`
	Network   Network           `json:"network,omitzero"`
	Env       map[string]string `json:"env,omitempty" doc:"Not for secrets: values are shown to everyone who may see the task"`
}

// Network says what a container can reach.
type Network struct {
	Policy string   `json:"policy,omitempty" enum:"gateway,allowlist,full"`
	Hosts  []string `json:"hosts,omitempty" doc:"Reachable hosts with the allowlist policy; a leading *. matches subdomains"`
}

// Tools lists what the runtime may use. Everything else is refused.
type Tools struct {
	Builtin []string   `json:"builtin,omitempty" doc:"Claude Code tools, optionally with a specifier such as Bash(git *)"`
	MCP     []MCPGrant `json:"mcp,omitempty"`
}

// MCPGrant allows named tools of one MCP server.
type MCPGrant struct {
	Server string   `json:"server"`
	Tools  []string `json:"tools"`
}

// Result types.
const (
	ResultNone     = "none"
	ResultText     = "text"
	ResultMarkdown = "markdown"
	ResultJSON     = "json"
	ResultFile     = "file"
	ResultFiles    = "files"
	ResultReport   = "report"
)

// Result says what the run must deliver.
type Result struct {
	Type        string          `json:"type,omitempty" enum:"none,text,markdown,json,file,files,report"`
	Description string          `json:"description,omitempty" doc:"Tells the runtime what the result should contain"`
	Schema      json.RawMessage `json:"schema,omitempty" doc:"JSON Schema (draft 2020-12 or draft-07) for type json"`
	// Required names the files that must be submitted.
	Required []string `json:"required,omitempty"`
	MaxBytes int64    `json:"max_bytes,omitempty" minimum:"0" doc:"Largest size of all submissions together"`
	MaxFiles int      `json:"max_files,omitempty" minimum:"0"`
}

// Limits bound a run. In a run zero means no limit; every run has a timeout.
type Limits struct {
	TimeoutSeconds int64 `json:"timeout_seconds,omitempty" minimum:"0" maximum:"604800"`
	InputTokens    int64 `json:"input_tokens,omitempty" minimum:"-1"`
	OutputTokens   int64 `json:"output_tokens,omitempty" minimum:"-1"`
	TotalTokens    int64 `json:"total_tokens,omitempty" minimum:"-1" doc:"Input, output and cache writes; cache reads are not counted"`
	MaxTurns       int   `json:"max_turns,omitempty" minimum:"-1"`
	MCPCalls       int   `json:"mcp_calls,omitempty" minimum:"-1"`
	// CostUSD is a decimal such as "2.50", or "-1".
	CostUSD string `json:"cost_usd,omitempty" pattern:"^(-1|[0-9]{1,6}(\\.[0-9]{1,6})?)$"`
}

// Timeout is the longest the runtime may work.
func (l Limits) Timeout() time.Duration { return time.Duration(l.TimeoutSeconds) * time.Second }

// Final states of a run.
const (
	StateSucceeded      = "succeeded"
	StateFailed         = "failed"
	StateCancelled      = "cancelled"
	StateTimedOut       = "timed_out"
	StateBudgetExceeded = "budget_exceeded"
	StateLost           = "lost"
)

// Failure codes of a runner.
const (
	CodeTaskFailed          = "task_failed"          // the runtime reported that it cannot do the task
	CodeResultMissing       = "result_missing"       // it stopped without the required result
	CodeInteractionRequired = "interaction_required" // it waited for a person
	CodeStartTimeout        = "start_timeout"        // it never started working
	CodeStalled             = "stalled"              // it stopped showing signs of life
	CodeRuntimeExited       = "runtime_exited"       // it ended by itself
	CodeProviderError       = "provider_error"       // the AI provider refused the request or failed
	CodeProviderLimited     = "provider_limited"     // the credential reached a limit of the provider
	CodeCredentialRejected  = "credential_rejected"  //nolint:gosec // a code: the provider does not accept the credential
	CodeDiskExceeded        = "disk_exceeded"
	CodeImageIncompatible   = "image_incompatible" // the image lacks what the task needs, such as /storage
	CodeInternal            = "internal_error"
)

// StartFailed begins the message of a run whose runtime did not start.
const StartFailed = "Claude Code could not be started: "

// Outcome is how an attempt ended, as the runner sees it.
type Outcome struct {
	State   string `json:"state"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	// Retryable is true when the cause lies outside the task, so that a new
	// attempt may succeed.
	Retryable bool   `json:"retryable,omitempty"`
	Files     []File `json:"files"`
	Turns     int    `json:"turns"`
}

// File is a submitted result.
type File struct {
	Name        string `json:"name"`
	Kind        string `json:"kind" enum:"text,markdown,json,file,report"`
	MediaType   string `json:"media_type"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	Description string `json:"description,omitempty"`
}

// Secrets are given to the runner next to the Run and are never stored.
type Secrets struct {
	// Token identifies the run to Foreman's gateways.
	Token string `json:"token"`
	// OAuthToken is set when the runtime signs in to the provider itself.
	OAuthToken string `json:"oauth_token,omitempty"`
}
