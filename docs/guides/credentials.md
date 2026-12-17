# Credentials and pools

A credential is what runs use to reach the model: an Anthropic API key, or a Claude subscription token. Add them under
**Settings → Credentials** (`credentials:manage`; `credentials:read` to see them). The secret is encrypted with the
master key and never shown again: the list shows only its last four characters.

![Credentials: the demo's API key credential, healthy, showing only the end of its secret, and the Team pool, the default, with that credential at priority 10](../../site/public/screenshots/settings-credentials.png "Credentials and pools")

## Kinds

| Kind | How a run uses it | Can the run read it? |
|---|---|---|
| `api_key`, an Anthropic API key | Claude Code sends its requests to Foreman's **provider broker** with a token that is valid only for that run; the broker adds the real key on the server | **No**: the key never enters the container |
| `oauth_token`, from `claude setup-token` | Given to Claude Code in the container; its traffic goes through the agent's proxy, which allows only Anthropic's API | **Yes**: code in the run can read it |

**Prefer API keys.** A subscription token can be read and taken away by anything the run executes, and Foreman cannot
enforce token or cost budgets as tightly with it: it counts after each message rather than before each request.

| Field | |
|---|---|
| Name | Shown in runs and usage |
| Secret | Required when adding; leave it out when changing other fields to keep the stored one |
| Base URL | Another Messages API endpoint; empty means Anthropic. The demo's credential points at its scripted model this way |
| Models | Limit the credential to some models; empty means any |
| Max runs | Runs using it at once; `0` means no limit |
| Enabled | A disabled credential is never chosen |

## Health

Foreman notes what the provider says about a credential:

| Health | |
|---|---|
| `unknown` | Not used yet |
| `ok` | Its last request worked |
| `cooldown` | The provider limited it (rate limit or overload); it is skipped until the time shown |
| `rejected` | The provider refused it (wrong or revoked key); it is skipped until it is changed |

A run whose credential is rejected or limited fails with `credential_rejected` or `provider_limited`, and is tried
again with another credential when the task's retries allow.

## Choosing a credential

A run gets **one** credential, never a pool, chosen when an agent takes it:

1. the task's own `runtime.credential`, if it names one;
2. otherwise a member of the task's `runtime.pool`, or of the **default pool**;
3. otherwise, with no pool at all, any usable credential, the one used least recently first.

A credential is usable when it is enabled, not rejected, not cooling down, allows the run's model and has a free run
slot. If none is, the run waits in the queue with the reason *No AI provider credential can be used*.

## Pools

A pool spreads runs over several credentials, for example several API keys or a team's subscription tokens.

| Field | |
|---|---|
| Strategy | `round_robin`: the member used least recently; `priority`: the member with the highest priority that is usable, falling back to the next |
| Default | Tasks that name no pool and no credential use it. One pool can be the default |
| Members | Credentials by ID or name, each with a priority |

The page lists the tasks that name each pool.
