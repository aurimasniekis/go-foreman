# Terraform

Foreman serves a [TerraLink](https://github.com/aurimasniekis/terraform-provider-terralink) Link named `foreman`.
Terraform, through the `aurimasniekis/terralink` provider, manages what the web app's Tasks and Settings pages manage.
It goes through the same services, with the same checks, permissions and audit log.

| Resource | What it is | Identity, for import |
|---|---|---|
| `tl_foreman_task` | A task. Every change to `spec` is a new revision. | ID or slug |
| `tl_foreman_trigger` | A schedule, webhook or Pulse trigger of a task | ID |
| `tl_foreman_mcp_server` | An MCP server tasks may use tools of | ID or slug |
| `tl_foreman_credential` | An API key or Claude subscription token | ID or name |
| `tl_foreman_pool` | Credentials runs take turns with | ID or name |
| `tl_foreman_image` | An approved container image | ID |
| `tl_foreman_settings` | One settings section: `general`, `containers`, `runs`, `retention` or `pulse` | The section's name |

## Set up

1. In Foreman, create an API token under **Settings → API Tokens** with the permissions Terraform needs:

   | To manage | Permissions |
   |---|---|
   | Tasks and triggers | `tasks:read`, `tasks:write` |
   | MCP servers | `mcp:read`, `mcp:manage` |
   | Credentials and pools | `credentials:read`, `credentials:manage` |
   | Images and settings | `settings:read`, `settings:manage` |

2. Tell the provider where the definitions are, in `terralink.hcl` next to your configuration:

   ```hcl
   link "foreman" {
     source = "https://foreman.example.com/terralink/v1/links/foreman/schema"
   }
   ```

   Pin the contract with `digest = "sha256:…"` once it works: Terraform then refuses to run against a Foreman whose
   Link changed. `GET /.well-known/terralink` lists the digest. The discovery and schema endpoints need no token;
   everything else does.

3. Configure the provider:

   ```hcl
   terraform {
     required_providers {
       tl = { source = "aurimasniekis/terralink", version = "~> 0.2" }
     }
   }

   variable "foreman_token" {
     type      = string
     sensitive = true
   }

   provider "tl" {
     endpoint = "https://foreman.example.com"
     headers  = { Authorization = "Bearer ${var.foreman_token}" }
   }
   ```

The provider is in the Terraform registry. Foreman's Link is built with TerraLink SDK 0.2, and provider 0.2.0 was
checked against it: apply, a clean second plan, drift, destroy, and a write-only secret that never reaches the state.

## Example

```hcl
resource "tl_foreman_credential" "team" {
  name           = "team"
  kind           = "api_key"
  secret_wo      = var.anthropic_api_key
  secret_version = 1
}

resource "tl_foreman_pool" "team" {
  name     = "team"
  strategy = "priority"
  default  = true
  members  = [{ credential = tl_foreman_credential.team.id, priority = 10 }]
}

resource "tl_foreman_task" "feed" {
  slug = "parse-feed"
  spec = jsonencode({
    name   = "Parse feed"
    prompt = "Summarise the newest items of {{ input.url }}."
    input_schema = {
      type       = "object"
      properties = { url = { type = "string" } }
      required   = ["url"]
    }
    runtime = { pool = tl_foreman_pool.team.id }
    result  = { type = "report", required = ["report.md"] }
  })
  note = "Managed by Terraform"
}

resource "tl_foreman_trigger" "mornings" {
  task     = tl_foreman_task.feed.slug
  name     = "Weekday mornings"
  kind     = "schedule"
  schedule = { cron = "0 7 * * 1-5", timezone = "Europe/Vilnius" }
  input    = jsonencode({ url = "https://hnrss.org/newest" })
}

resource "tl_foreman_trigger" "pushed" {
  task    = tl_foreman_task.feed.slug
  name    = "Feed pushed"
  kind    = "webhook"
  webhook = { dedupe_header = "X-Delivery" }
  input   = jsonencode({ url = "{{ payload.url }}" })
}

# Only when a Pulse state reaches 30: deliveries below it are kept as filtered.
resource "tl_foreman_trigger" "liked" {
  task      = tl_foreman_task.feed.slug
  name      = "30 liked tracks"
  kind      = "pulse"
  pulse     = { subject = "evt.pulse.state.changed.playhead.liked_count" }
  condition = "event.data.value >= 30"
  input     = jsonencode({ url = "https://example.com/liked/{{ event.data.value }}" })
}

resource "tl_foreman_settings" "containers" {
  section = "containers"
  values = jsonencode({
    image_policy = "registries"
    registries   = ["ghcr.io/acme/"]
  })
}
```

## How it behaves

- **Specifications as JSON.** `spec`, `input` and `values` are JSON strings, best written with `jsonencode()`. They
  are compared by meaning, so spacing and key order never show as changes. A field Foreman does not know is
  refused rather than dropped, and an error names the field, such as `spec.prompt`.
- **Drift.** A change made in the web app or the API shows in the next plan. `apply` puts the configuration back,
  as a new revision for a task. Something removed elsewhere is created again.
- **Secrets.** Credential secrets, MCP server headers and Pulse's NATS credentials are write-only attributes:
  `secret_wo` and `headers_wo`. They need Terraform 1.11 or later. Terraform sends them and never stores them.
  Foreman sends them only when the paired `secret_version` or `headers_version` changes, so raise it to send a new value.
- **Webhook secrets** are made by Foreman, not by you. `tl_foreman_trigger.secret` holds one, and it is kept in
  Terraform's state so you can hand it to the sender. Treat that state as secret. Raise `secret_version` to replace
  the webhook secret.
- **Settings** sections always exist. `values` gives only what you change; the rest keeps its default, and
  `effective` shows the whole section. Creating a section's resource takes the section over. Destroying it puts
  the defaults back, Pulse's credentials included.
- **Names and IDs.** Tasks name pools and credentials by ID in `spec.runtime`, and MCP servers by slug in
  `spec.tools.mcp`. Pass the resource's `id` or `slug` attribute to these fields, so Terraform also learns the order to create things in.
- **After an import**, the first plan may show differences. Foreman cannot know what a `*_version` attribute or a
  task's `note` was, and a configuration usually leaves out defaults that the imported value spells out. Applying
  once settles them. When the specification has not changed, the task gets no new revision.
- **Permissions.** Each operation needs the token's permission for it. Without one, the provider reports
  `permission_denied` and names the permission. What Terraform does is in the audit log under the token's owner.
