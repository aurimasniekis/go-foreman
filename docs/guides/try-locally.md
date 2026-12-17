# Try it locally

`foreman demo` is the server with example data on a throwaway data directory. Its runs are real: real containers on
your Docker engine, with the real Claude Code inside. Only the model is a stand-in: a script that answers like the
Messages API, reads the input, writes a placeholder result and submits it. It costs nothing and needs no API key.

## What you need

- Go 1.27
- Node 24 and pnpm 11, to build the web app
- Docker, with the run image built once:

```sh
make image-claude    # foreman-claude:dev; downloads Claude Code while it builds
```

## Start it

```sh
make demo            # builds the web app and bin/foreman, then runs: bin/foreman demo
```

It prints the address and the sign-in:

```text
Foreman demo at http://127.0.0.1:8484

  Runs execute here, in Docker, with the scripted demo model (not a real AI)
  Sign in as admin, or olivia, eddie or vera; every password is foreman-demo-password
  Example data was added to .data/demo
```

| User | Role | Can |
|---|---|---|
| `admin` | admin | Everything |
| `olivia` | operator | Run tasks, cancel runs, see terminals and kept files |
| `eddie` | editor | Also change tasks and see settings |
| `vera` | viewer | Read tasks and runs |

Sign in as different people to see what each role is offered; the [roles](security.md#roles-and-permissions) are the
same as in a real installation.

| Option | What it does |
|---|---|
| `make demo RESET=1` | Deletes `.data/demo` first and seeds it again |
| `make demo DEMO_ARGS=-http.listen=127.0.0.1:9000` | Another address. Any flag of `foreman serve` can be passed this way |
| `make demo-dev` | The same server behind Vite's dev server on port 5180, which reloads web app changes at once. For another machine, name the address it is opened at: `make demo-dev DEV_HOST=192.168.1.20` (sign-in works only at that address) |

## What it contains

| | |
|---|---|
| **Tasks** | **Parse feed** (a report, an allowlist network policy, memory and storage between runs), **Dependency audit** (a JSON result with a schema, two runs at once), **Release notes** (a Markdown result) and **Nightly cleanup** (disabled, no result) |
| **Credential** | *Demo model (scripted, not a real AI)*: an API key credential whose address is the scripted model, served on a local port by the same process |
| **Execution agent** | *this-computer*, running inside the demo process against your Docker engine, two runs at a time |
| **Images** | `foreman-claude:dev` (the default) and a second, made-up team image to show the list; the made-up one cannot be pulled |
| **Users** | The four above |

Press **Run** on a task, fill in the form made from its input schema, and watch the run: the Execution tab follows the
transcript as it happens, Container shows Claude Code's terminal live and replays it later, File Changes shows every
file it wrote as a diff. Run Parse feed twice and open its **Memory** page: the second run started from what the first
one kept.

![The Run dialog of Parse feed: a form made from the task's input schema, with a Feed URL and the number of articles](../../site/public/screenshots/run-start.png "Running a task: the form comes from its input schema")

To try real runs, add a credential with your own Anthropic API key under **Settings → Credentials** and turn off the
demo one. Real runs cost real money: set budgets on the task first ([Tasks](tasks.md#budgets-and-limits)).

## Good to know

- **Without Docker** the server still starts, and runs wait for an agent. Without the `foreman-claude:dev` image runs
  fail when they start; the log says to run `make image-claude`.
- **One demo per Docker engine.** The demo's agent marks its containers as `demo` and, when it starts, removes
  containers with that mark that its own server does not know. Two demos on one engine remove each other's
  containers; give a second one its own engine.
- **Data stays** in `.data/demo` between starts, runs and all; `make demo RESET=1` starts over.
- **Address.** The demo listens on `127.0.0.1:8484`. When told to listen on all interfaces (`0.0.0.0`), it uses the
  address of your default route as its external address, because sign-in works only at the address the browser opened.

Next: [the web app](web-app.md), page by page.
