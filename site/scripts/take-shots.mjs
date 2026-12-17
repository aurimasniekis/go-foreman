// Adapted from the sibling project go-playhead's site/scripts/take-shots.mjs (Apache-2.0, same author).
//
// Takes the screenshots in public/screenshots from the real web app. It starts `foreman demo` on a throwaway data
// directory and a free port: the demo's example tasks, its scripted model (not a real AI) and its in-process agent,
// which runs every run in a real Docker container with the real Claude Code (the foreman-claude:dev image). The
// script then drives it through the API as the demo administrator: a small MCP server, a task that uses it, a schedule
// and a webhook trigger, a dozen runs (one over its budget, one cancelled), and takes the pictures.
//
// Needs: the binary with the web app (make web build, or FOREMAN_BIN), the run image (make image-claude), Docker, the
// web dependencies (they bring Playwright) and Playwright's Chromium (cd web && pnpm exec playwright install chromium).
// Run it with: make site-shots. Set SHOTS_BROWSER_ARGS (space separated) when Chromium needs flags.
//
// The demo's agent marks its containers as the agent "demo" and, when it starts, removes containers with that mark
// that its own server does not know. So the script refuses to start while any such container exists: another demo
// on the same Docker engine would lose its runs. Stop that demo's runs first.
import { spawn, execFileSync } from 'node:child_process';
import { createRequire } from 'node:module';
import fs from 'node:fs';
import http from 'node:http';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';

const root = path.resolve(import.meta.dirname, '..', '..');
const out = path.join(root, 'site', 'public', 'screenshots');
const bin = process.env.FOREMAN_BIN || path.join(root, 'bin', 'foreman');
if (!fs.existsSync(bin)) throw new Error(bin + ' is missing: run make web build first, or set FOREMAN_BIN');
const { chromium, devices } = createRequire(path.join(root, 'web', 'package.json'))('@playwright/test');

const others = execFileSync('docker', ['ps', '-aq', '--filter', 'label=dev.foreman.agent=demo']).toString().trim();
if (others) {
  throw new Error('containers of another Foreman demo exist on this Docker engine (label dev.foreman.agent=demo); ' +
    'the demo started here would remove them. Let their runs finish or stop that demo first.');
}

const freePort = () =>
  new Promise((resolve, reject) => {
    const s = net.createServer();
    s.on('error', reject);
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address();
      s.close(() => resolve(port));
    });
  });

const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'foreman-shots-'));
const port = await freePort();
const base = 'http://127.0.0.1:' + port;
const password = 'foreman-demo-password'; // internal/demo: the demo's own, printed by make demo
const children = [];
const stop = () => {
  for (const c of children) c.kill('SIGTERM');
};
process.on('exit', stop);
process.on('SIGINT', () => process.exit(130));

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function until(what, fn, timeoutMs = 120000) {
  const end = Date.now() + timeoutMs;
  for (;;) {
    const v = await fn();
    if (v) return v;
    if (Date.now() > end) throw new Error('timed out waiting for ' + what);
    await sleep(500);
  }
}

// A small MCP server over streamable HTTP, enough for Foreman to connect and list its tools. Runs never call it: the
// demo model does not use MCP tools.
const tools = [
  { name: 'list_issues', title: 'List issues', description: 'Lists open issues, newest first, with their labels.', annotations: { readOnlyHint: true }, inputSchema: { type: 'object', properties: { label: { type: 'string' } } } },
  { name: 'get_issue', title: 'Get an issue', description: 'Reads one issue with its comments.', annotations: { readOnlyHint: true }, inputSchema: { type: 'object', properties: { number: { type: 'integer' } }, required: ['number'] } },
  { name: 'add_label', title: 'Add a label', description: 'Adds a label to an issue.', inputSchema: { type: 'object', properties: { number: { type: 'integer' }, label: { type: 'string' } }, required: ['number', 'label'] } },
  { name: 'add_comment', title: 'Comment on an issue', description: 'Posts a comment under an issue.', inputSchema: { type: 'object', properties: { number: { type: 'integer' }, body: { type: 'string' } }, required: ['number', 'body'] } },
  { name: 'close_issue', title: 'Close an issue', description: 'Closes an issue.', annotations: { destructiveHint: true }, inputSchema: { type: 'object', properties: { number: { type: 'integer' } }, required: ['number'] } },
];
const mcp = http.createServer((req, res) => {
  if (req.method !== 'POST') return void res.writeHead(req.method === 'DELETE' ? 200 : 405).end();
  let raw = '';
  req.on('data', (c) => (raw += c));
  req.on('end', () => {
    const msg = JSON.parse(raw);
    if (msg.id === undefined) return void res.writeHead(202).end();
    const result =
      msg.method === 'initialize'
        ? { protocolVersion: msg.params?.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'issues', version: '1.4.0' } }
        : msg.method === 'tools/list'
          ? { tools }
          : msg.method === 'ping'
            ? {}
            : undefined;
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify(result ? { jsonrpc: '2.0', id: msg.id, result } : { jsonrpc: '2.0', id: msg.id, error: { code: -32601, message: 'no method ' + msg.method } }));
  });
});
await new Promise((r) => mcp.listen(0, '127.0.0.1', r));
const mcpURL = 'http://127.0.0.1:' + mcp.address().port + '/mcp';

let browser;
try {
  const env = { ...process.env };
  delete env.FOREMAN_BOOTSTRAP_PASSWORD;
  delete env.FOREMAN_HTTP_EXTERNAL_URL;
  delete env.FOREMAN_CONFIG;
  delete env.FOREMAN_BIN;
  const server = spawn(bin, ['demo', '-reset', '-data.dir=' + path.join(tmp, 'demo'), '-http.listen=127.0.0.1:' + port, '-log.level=warn'], {
    cwd: tmp,
    env,
    stdio: ['ignore', 'ignore', 'inherit'],
  });
  children.push(server);
  server.on('exit', (code) => code && console.error('foreman demo exited with ' + code));
  await until('the demo server', async () => (await fetch(base + '/readyz').catch(() => undefined))?.ok);

  const args = (process.env.SHOTS_BROWSER_ARGS ?? '').split(/\s+/).filter(Boolean);
  browser = await chromium.launch({ args });
  const common = { timezoneId: 'Europe/Vilnius', locale: 'en-GB' };
  const theme = (t) => (ctx) =>
    ctx.addInitScript((value) => localStorage.setItem('foreman.ui.v1', JSON.stringify({ sidebarCollapsed: false, theme: value })), t);
  const desktop = await browser.newContext({ ...common, viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1 });
  await theme('dark')(desktop);
  const page = await desktop.newPage();

  const signIn = async (p) => {
    await p.goto(base + '/sign-in');
    await p.getByLabel('Username').fill('admin');
    await p.getByLabel('Password').fill(password);
    await p.getByRole('button', { name: 'Sign in', exact: true }).click();
    await p.getByRole('heading', { level: 1, name: 'Home' }).waitFor();
  };
  // settled waits until nothing on the page is loading or moving (as web/e2e/fixtures.ts does).
  const settled = async (p) => {
    await until('the page to load', async () => (await p.locator('[aria-busy="true"], .animate-shimmer').count()) === 0, 30000);
    await p.evaluate(() =>
      document.fonts.ready
        .then(() => Promise.allSettled(document.getAnimations().filter((a) => a.effect?.getTiming().iterations !== Infinity).map((a) => a.finished)))
        .then(() => undefined),
    );
    await p.waitForTimeout(600);
  };
  const shot = async (p, name) => {
    await settled(p);
    await p.screenshot({ path: path.join(out, name + '.png') });
    console.log('shot', name);
  };

  // api calls the HTTP API as the signed-in administrator, with the session's CSRF token.
  const api = async (method, p, body, headers = {}) => {
    const me = await page.request.get(base + '/api/v1/auth/me');
    const { csrf_token } = await me.json();
    const res = await page.request.fetch(base + '/api/v1' + p, {
      method,
      data: body,
      headers: { 'X-CSRF-Token': csrf_token, Origin: base, ...headers },
    });
    if (!res.ok()) throw new Error(`${method} ${p}: ${res.status()} ${await res.text()}`);
    return res.status() === 204 ? undefined : res.json();
  };
  const run = (task, input) => api('POST', `/tasks/${task}/runs`, { input });
  const getRun = (r) => api('GET', '/runs/' + r.id);
  const active = new Set(['queued', 'assigned', 'preparing', 'starting', 'running', 'finalizing']);
  const finished = (r, timeoutMs = 240000) => until(r.name + ' to finish', async () => {
    const now = await getRun(r);
    return active.has(now.state) ? undefined : now;
  }, timeoutMs);

  fs.mkdirSync(out, { recursive: true });
  await signIn(page);

  // An MCP server, and a task that may use some of its tools. Its token budget is too small for the demo model, so
  // its run ends over budget and shows on Home as needing attention.
  await api('POST', '/mcp-servers', {
    slug: 'issues', name: 'Issue tracker', description: 'The team’s issue tracker: read issues, label and comment.',
    url: mcpURL, enabled: true, allow_private: true, headers: { Authorization: 'Bearer example-issue-tracker-token' },
  });
  await api('POST', '/tasks', {
    slug: 'triage-issues', enabled: true, note: 'Added for the screenshots',
    spec: {
      name: 'Triage issues', icon: 'tag', labels: { team: 'platform' },
      description: 'Reads new issues, labels them and suggests an owner.',
      prompt: 'List the issues opened since {{ input.since }}. Label each one (bug, feature or question) and write a short ' +
        'Markdown summary of what needs an owner.',
      input_schema: { type: 'object', additionalProperties: false, required: ['since'], properties: { since: { type: 'string', format: 'date', title: 'Since' } } },
      tools: { builtin: ['Read', 'Write'], mcp: [{ server: 'issues', tools: ['list_issues', 'get_issue', 'add_label'] }] },
      result: { type: 'markdown', description: 'What was labelled, and what needs an owner' },
      limits: { timeout_seconds: 600, total_tokens: 3000 },
    },
  });

  // Triggers of Parse feed: a schedule, and a webhook a feed service calls.
  await api('POST', '/tasks/parse-feed/triggers', {
    name: 'Weekday mornings', kind: 'schedule', enabled: true,
    schedule: { cron: '0 7 * * 1-5', timezone: 'Europe/Vilnius', missed: 'once' },
    input: { feed_url: 'https://hnrss.org/newest', limit: 20 },
  });
  const hook = await api('POST', '/tasks/parse-feed/triggers', {
    name: 'Feed pushed', kind: 'webhook', enabled: true,
    webhook: { dedupe_header: 'X-Delivery' },
    input: { feed_url: '{{ payload.url }}', limit: 10 },
    condition: 'payload.url startsWith "https://"',
  });

  // A pool for the demo's credential, and a second execution agent that was added but never connected.
  await api('POST', '/pools', { name: 'Team', strategy: 'priority', default: true, members: [{ credential: 'Demo model (scripted, not a real AI)', priority: 10 }] });
  await api('POST', '/agents', { name: 'build-02', max_runs: 4, enabled: false, labels: { region: 'eu-west', gpu: 'false' } });

  // Runs. The agent takes two at a time; Parse feed takes one at a time (it keeps memory and storage), so its runs
  // queue and each starts from what the one before it kept.
  const feed = { feed_url: 'https://hnrss.org/newest', limit: 20 };
  const started = [];
  for (let i = 0; i < 3; i++) started.push(await run('parse-feed', feed));
  started.push(await run('dependency-audit', { repository: 'https://github.com/aurimasniekis/go-foreman.git', branch: 'main' }));
  started.push(await run('dependency-audit', { repository: 'https://github.com/aurimasniekis/go-x.git', branch: 'main' }));
  started.push(await run('changelog', { repository: 'https://github.com/aurimasniekis/go-foreman.git', from: 'v0.1.0', to: 'v0.2.0' }));
  started.push(await run('triage-issues', { since: '2026-12-10' }));
  // The webhook, as a sender would call it: the secret as a bearer token, a JSON body, a delivery ID. The first
  // delivery does not meet the trigger's condition and starts nothing; the second starts a run.
  const filtered = await fetch(base + hook.trigger.path, {
    method: 'POST',
    headers: { Authorization: 'Bearer ' + hook.secret, 'Content-Type': 'application/json', 'X-Delivery': 'feed-7f39' },
    body: JSON.stringify({ url: 'http://example.com/feed.xml' }),
  });
  const filteredBody = await filtered.json();
  if (filtered.status !== 200 || filteredBody.status !== 'filtered') throw new Error('webhook condition: ' + filtered.status + ' ' + JSON.stringify(filteredBody));
  const delivered = await fetch(base + hook.trigger.path, {
    method: 'POST',
    headers: { Authorization: 'Bearer ' + hook.secret, 'Content-Type': 'application/json', 'X-Delivery': 'feed-7f3a' },
    body: JSON.stringify({ url: 'https://blog.golang.org/feed.atom' }),
  });
  if (delivered.status !== 202) throw new Error('webhook: ' + delivered.status + ' ' + (await delivered.text()));
  console.log('webhook delivery started', (await delivered.json()).run);
  const ended = [];
  for (const r of started) ended.push(await finished(r));
  for (const r of ended) console.log('run', r.name, r.state, r.reason ?? '');
  if (!ended.some((r) => r.state === 'budget_exceeded')) throw new Error('the triage run did not exceed its budget');
  if (ended.filter((r) => r.state === 'succeeded').length < 6) throw new Error('too few runs succeeded; is foreman-claude:dev built?');
  await until('the webhook run', async () => {
    const list = (await api('GET', '/runs?task=parse-feed')).items;
    return list.length >= 4 && list.every((r) => !active.has(r.state));
  });

  // One run cancelled while it works.
  const doomed = await run('dependency-audit', { repository: 'https://github.com/aurimasniekis/go-pulse.git', branch: 'main' });
  await until('the run to start', async () => (await getRun(doomed)).state === 'running');
  await page.waitForTimeout(1500);
  await api('POST', `/runs/${doomed.id}/cancel`, {});
  await finished(doomed);

  // ---- Desktop, dark (the app's default theme) ----
  await page.goto(base + '/runs');
  await page.locator('main a', { hasText: 'Parse feed' }).first().waitFor();
  await shot(page, 'runs');

  // The first run of Parse feed for the run page; the third for its file changes, which show what the second one
  // left in /storage being replaced.
  const runPage = base + '/tasks/parse-feed/runs/1';
  await page.goto(runPage);
  await page.getByText('report.md').first().waitFor();
  await shot(page, 'run');
  // The recorded screen of a run, near its end, with the tabs at the top of the window.
  await page.goto(base + '/tasks/dependency-audit/runs/1?tab=container');
  const position = page.getByLabel('Replay position');
  await position.waitFor();
  await page.waitForTimeout(1500);
  await position.fill(String(Math.round(Number(await position.getAttribute('max')) * 0.9)));
  await position.blur();
  await page.getByRole('tablist').last().evaluate((el) => window.scrollBy(0, el.getBoundingClientRect().top - 24));
  await shot(page, 'run-terminal');
  await page.goto(base + '/tasks/parse-feed/runs/3?tab=files');
  await page.getByRole('tabpanel').getByText(/\.(md|txt)/).first().waitFor();
  await page.getByRole('tablist').last().evaluate((el) => window.scrollBy(0, el.getBoundingClientRect().top - 24));
  await shot(page, 'run-files');

  await page.goto(base + '/tasks');
  await page.getByText('Triage issues').first().waitFor();
  await shot(page, 'tasks');

  await page.goto(base + '/tasks/parse-feed?tab=prompt');
  await page.getByText('Prompt', { exact: true }).first().waitFor();
  await settled(page);
  await page.getByText('Input schema', { exact: true }).evaluate((el) => window.scrollBy(0, el.getBoundingClientRect().top - 110));
  await shot(page, 'task-prompt');
  // Run opens a form made from the task's input schema.
  await page.evaluate(() => window.scrollTo(0, 0));
  await page.getByRole('button', { name: 'Run', exact: true }).click();
  await page.getByRole('dialog').getByLabel('Feed URL').fill('https://hnrss.org/newest');
  await shot(page, 'run-start');
  await page.keyboard.press('Escape');
  await page.goto(base + '/tasks/triage-issues?tab=tools');
  await page.getByText('Issue tracker').first().waitFor();
  await shot(page, 'task-tools');
  await page.goto(base + '/tasks/parse-feed?tab=triggers');
  await page.getByText('Weekday mornings').first().waitFor();
  await shot(page, 'task-triggers');

  await page.goto(base + '/tasks/parse-feed/memory');
  await page.getByText('MEMORY.md').first().waitFor();
  await shot(page, 'task-memory');

  await page.goto(base + '/usage');
  await page.getByText('Triage issues').first().waitFor();
  await shot(page, 'usage');

  await page.goto(base + '/settings/agents');
  await page.getByText('this-computer').first().waitFor();
  await shot(page, 'settings-agents');
  await page.goto(base + '/settings/credentials');
  await page.getByText('Demo model').first().waitFor();
  await shot(page, 'settings-credentials');
  await page.goto(base + '/settings/mcp');
  await page.getByText('Issue tracker').first().waitFor();
  await shot(page, 'settings-mcp');
  await page.goto(base + '/settings/images');
  await page.getByText('foreman-claude:dev').first().waitFor();
  await shot(page, 'settings-images');
  await page.goto(base + '/settings/audit');
  await page.getByRole('heading', { level: 1, name: /Audit/ }).waitFor();
  await shot(page, 'audit-log');

  // Home last, with two runs at work.
  const working = [await run('parse-feed', feed), await run('changelog', { repository: 'https://github.com/aurimasniekis/go-x.git', from: 'v0.5.0', to: 'v0.6.0' })];
  await until('two runs at work', async () => (await Promise.all(working.map(getRun))).every((r) => r.state === 'running'));
  await page.goto(base + '/');
  await page.getByRole('heading', { level: 1, name: 'Home' }).waitFor();
  await shot(page, 'home');

  // ---- Desktop, light ----
  const light = await browser.newContext({ ...common, viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1 });
  await theme('light')(light);
  const lp = await light.newPage();
  await signIn(lp);
  await shot(lp, 'home-light');
  await lp.goto(runPage);
  await lp.getByText('report.md').first().waitFor();
  await shot(lp, 'run-light');
  for (const r of working) await finished(r);

  // ---- Phone: an iPhone 14's viewport and touch, rendered with Chromium at 2x, dark ----
  const phone = await browser.newContext({ ...devices['iPhone 14'], ...common, deviceScaleFactor: 2, defaultBrowserType: 'chromium' });
  await theme('dark')(phone);
  const pp = await phone.newPage();
  await signIn(pp);
  await shot(pp, 'phone-home');
  await pp.goto(base + '/runs');
  await pp.locator('main a', { hasText: 'Parse feed' }).first().waitFor();
  await shot(pp, 'phone-runs');
  await pp.goto(runPage);
  await pp.getByText('report.md').first().waitFor();
  await shot(pp, 'phone-run');
} catch (err) {
  // What the page showed when a step failed.
  const pages = browser?.contexts().flatMap((c) => c.pages()) ?? [];
  if (pages.length) {
    const file = path.join(os.tmpdir(), 'foreman-shots-failure.png');
    await pages.at(-1).screenshot({ path: file }).catch(() => {});
    console.error('the page at the failure: ' + file);
  }
  throw err;
} finally {
  await browser?.close();
  stop();
  mcp.close();
  // The demo's agent leaves no container behind once its runs ended; the data directory goes.
  fs.rmSync(tmp, { recursive: true, force: true });
}
