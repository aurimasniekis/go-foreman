# Acceptance: Scenarios A–J

Each scenario of the specification's definition of done, and what proves it. Go tests are in `internal/app` unless
named otherwise; tests marked **docker** run real containers with the real Claude Code (`go test -tags docker`, after
`make image-claude`); browser tests are in `web/e2e`. In every test the model is `internal/fakeclaude`, a scripted
Messages API: runs against Anthropic's own API are not part of these checks.

| | Scenario | Proof |
| --- | --- | --- |
| A | A manual run of Parse feed: input checked against its schema, a report as result, budgets, a live view | `TestAgentEndToEnd` (**docker**: server, agent, container, Claude Code, broker, tokens counted, report stored); `TestRunLifecycle`, `TestValidation`, `TestResultCheckedAgain`; `runs.spec.ts`, `terminal.spec.ts` (the screen live) |
| B | A Pulse event starts a run | `TestPulseTrigger` (once per event, durable, follows trigger changes, survives a bus restart), `TestPulsePublish`; `settings-pulse.spec.ts` |
| C | A schedule, without duplicates across a restart | `TestSchedule` (once per time, a server restart included, missed runs skipped or caught up); `triggers.spec.ts` |
| D | A webhook with authentication | `TestWebhook` (secret or HMAC, mapped input, a delivery once); `triggers.spec.ts` |
| E | MCP tools by permission, fully autonomous | `TestMCPGateway` (only granted tools, credentials held by Foreman, calls counted), `TestNoApprovalSurface`, `TestEveryOperationIsGuarded`; `settings-mcp.spec.ts` |
| F | Inspecting a past run | `TestRecordedSession` (`internal/claude`), `TestTerminal`, `TestRetention`; `terminal.spec.ts` (replay), `home.spec.ts`, `usage.spec.ts` |
| G | Two agents, draining, a disconnect | `TestSeveralHosts` (spread, placement, draining), `TestLostAttemptIsRetried`, `TestLostContainer` (**docker**); `settings-execution.spec.ts` |
| H | TerraLink: drift and reconcile | `TestTerraLinkTask` (drift, deleted elsewhere), `TestTerraLinkConformance` (70 checks), `TestTerraLinkSecrets`; a real `terraform apply` with provider 0.2.0 from the registry: clean second plan, drift, destroy, secret absent from state |
| I | A budget runs out | `TestBudget` (the broker stops the run and refuses further calls); `TestLimits` in `internal/sandbox` (**docker**: a real run over its token budget ends `budget_exceeded`); `TestMCPGateway` (over its MCP call budget) |
| J | The server restarts mid-run | `TestServerRestart`, `TestServerDownPastTheLease`, `TestAgentRestart` (**docker**) |

Also: `TestStateAcrossRuns` (**docker**) for memory and storage between runs (D12).
