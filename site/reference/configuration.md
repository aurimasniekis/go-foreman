# Configuration keys

Every key of the server's configuration, as generated from the code by `make gen` and checked by CI, so this page cannot
drift from it. [Configuration](/operators/configuration) explains where values come from, secrets, the reverse proxy and
single sign-on.

- `foreman config` prints the YAML file below; `foreman config -env` the table of environment variables.
- Precedence, from weakest: the defaults, the YAML file, environment variables, flags.
- Run settings (container limits, run defaults, retention, Pulse, prices, images) are not configuration: they are set in
  the web app, the API or Terraform.

## `foreman.example.yaml`

A secret (`secrets.master_key`, `bootstrap.password`, an SSO provider's `client_secret`) is never written here: give it as
`env:NAME` or `file:/path`, or in its environment variable or `_FILE` variable.

<<< ../../docs/reference/foreman.example.yaml

## Environment variables

<!--@include: ../../docs/reference/environment.md-->

`FOREMAN_CONFIG` names the YAML file. `foreman-agent` has variables of its own (`FOREMAN_SERVER`, `FOREMAN_AGENT_*`),
described in [execution agents](/operators/execution-agents#add-one).
