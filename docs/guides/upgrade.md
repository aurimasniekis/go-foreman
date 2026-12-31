# Upgrading

1. Take a [backup](backup.md).
2. Stop the server, replace the binary or image, and start it.
3. Upgrade the execution agents and the run image (`aurimasniekis/foreman-claude`) to the same release.

Claude Code is not part of this: with the **Stable** or **Latest** setting the agents keep it up to date by themselves
([Claude Code](execution-agents.md#claude-code)).

Database migrations run when the server starts. Before each one, the server keeps a copy of the database in
`snapshots/` next to it; the last three are kept. A migration that fails is rolled back, and the
server does not start.

To go back to an earlier release after a migration, stop the server and restore the copy made before the upgrade, as
[backup and restore](backup.md#restore) describes. An earlier release does not start on the newer database, and
everything stored since the upgrade is lost.

Runs in flight during the upgrade continue once their agent reconnects, or are retried when their lease ends, if the
task's retries allow it.

**Versions are not checked yet.** Nothing stops an agent or a run image of another release from connecting; keep the
server, agents and run image on the same release. The agent's version is shown under **Settings → Execution Agents**.

[Release notes](../../CHANGELOG.md) list what changed, including anything that needs a step of its own.
