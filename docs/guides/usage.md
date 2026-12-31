# Usage and cost

Every model request of a run goes through Foreman, so Foreman counts its tokens: input, output, cache reads and cache
writes, per request, per run and per credential. Each run shows its tokens and estimated cost; **Usage** adds them up.

![Usage for the last 7 days: total tokens, input and output, cache, estimated cost, tokens per day by task and a table by task](../../site/public/screenshots/usage.png "Usage")

## The Usage page

- **Range**: the last 24 hours, 7, 30 or 90 days. Days follow the browser's time zone.
- **Split by** task, credential, model, agent or trigger (how runs were started). Selecting a row filters by it, so you
  can see, for example, which models one task used. One-off runs are one row, **One-off runs**.
- **Totals**: tokens, input and output, cache reads and writes, requests, runs and estimated cost, with a chart per day
  and a table that can also be read as text.

Seeing usage needs `runs:read`. The same report is `GET /api/v1/usage?range=7d&group=task`.

## Cost

Cost is an **estimate**: tokens times the price of the model at the time of the request, in US dollars. It is not a
bill. Anthropic's bill can differ, and with a Claude subscription token there is no per-token bill at all.

Foreman ships with Anthropic's list prices per million tokens for input, output, cache reads and five-minute and
one-hour cache writes. **Settings → Model Prices** (`settings:manage`) overrides the price of a model, or adds one
Foreman does not know; removing an override brings the list price back. A dated or suffixed model ID, such as
`claude-opus-5-5[1m]`, uses its base model's price. Tokens of a model with no price are counted but add no cost, and the run's cost is marked incomplete.

## Budgets

Usage is also what budgets count. A task's `limits` stop a run at a number of input, output or total tokens, or at a
cost; the run ends as `budget_exceeded` ([tasks](tasks.md#budgets-and-limits)). A credential's run limit and a pool's
spread are in [credentials](credentials.md).
