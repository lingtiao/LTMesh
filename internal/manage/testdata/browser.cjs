// go test -c -o ./fixture ./internal/manage
// CHROME=/path/to/chrome node internal/manage/testdata/browser.cjs ./fixture ./evidence
// Requires playwright-core. Optional: run the fixture remotely with BROWSER_SSH
// and an absolute remote fixture path. Only loopback ports are used.
const { chromium } = require('playwright-core');
const { spawn } = require('node:child_process');
const { randomBytes } = require('node:crypto');
const { createInterface } = require('node:readline');
const { once } = require('node:events');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const [fixture, out] = process.argv.slice(2);
const port = Number(process.env.LTMESH_BROWSER_PORT || 48736);
const host = process.env.BROWSER_SSH;
const origin = `http://127.0.0.1:${port}`;
const token = randomBytes(32).toString('hex');
const report = { cases: [], errors: [], core: 'simulated', manager: 'Go HTTP handler' };

async function exercise(browser, width, colorScheme) {
  const id = `${width}-${colorScheme}`;
  const context = await browser.newContext({ viewport: { width, height: width === 390 ? 844 : 960 }, colorScheme });
  await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin });
  const page = await context.newPage();
  page.setDefaultTimeout(20000);
  page.on('pageerror', e => report.errors.push(e.name));
  page.on('console', msg => {
    if (msg.type() === 'error') report.errors.push(msg.text().slice(0, 80));
  });
  page.on('request', req => {
    assert.equal(new URL(req.url()).origin, origin);
    assert(!req.url().includes(token));
    if (req.method() !== 'GET') assert.equal(req.headers()['x-ltmesh-csrf'], '1');
  });
  const $ = selector => page.locator(selector);
  const click = selector => $(selector).click();
  const tab = name => click(`[data-tab=${name}]`);
  const wait = (selector, text) => $(selector).filter({ hasText: text }).waitFor({ state: 'attached' });
  const snap = async name => {
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth);
    assert.equal(overflow, 0, `${id}-${name} overflow`);
    assert(!(await page.content()).includes(token));
    await page.screenshot({ path: path.join(out, `${id}-${name}.png`), fullPage: true });
  };
  async function confirmed(selector, accept = true) {
    const dialog = page.waitForEvent('dialog').then(d => accept ? d.accept() : d.dismiss());
    await Promise.all([dialog, click(selector)]);
  }
  const res = await page.goto(origin);
  assert(res.headers()['content-security-policy'].includes("script-src 'self'"));
  await snap('login');
  await $('#token-input').fill(token);
  await page.keyboard.press('Tab');
  assert(await $('#login-form button').evaluate(el => el.matches(':focus-visible')));
  await page.keyboard.press('Enter');
  await wait('#core-summary', 'Stopped');
  await wait('#config-source', 'config.json');
  await click('#start-button');
  await wait('#core-summary', 'Running');
  await wait('#summary-peers', '1 / 1');
  await page.reload();
  await wait('#summary-peers', '1 / 1');
  await snap('overview');
  for (const section of ['status', 'peers', 'services', 'routes', 'config', 'join', 'logs']) {
    await tab(section);
    if (section === 'logs') {
      await wait('#logs-output', 'fixture');
      assert(await $('#logs-output').evaluate(el => el.scrollHeight > el.clientHeight));
      assert(!(await $('#logs-output').innerText()).includes('redaction-canary'));
    }
    await snap(section);
  }
  await click('#copy-logs-button');
  await wait('#toast', 'Logs copied');
  assert((await page.evaluate(() => navigator.clipboard.readText())).includes('fixture'));
  await $('#logs-level').selectOption('error');
  await wait('#logs-output', 'No matching');
  await tab('overview');
  await confirmed('#stop-button', false);
  assert.equal(await $('#core-summary').innerText(), 'Running');
  await confirmed('#restart-button');
  await wait('#toast', 'Restart core succeeded');
  await confirmed('#stop-button');
  await wait('#core-summary', 'Stopped');
  await tab('config');
  await click('details:has(#config-json) summary');
  const cfg = await $('#config-json').inputValue();
  await $('#config-json').fill('{');
  await click('#validate-button');
  await wait('#config-message', 'Invalid JSON');
  await snap('error');
  await $('#config-json').fill(cfg);
  await click('#apply-json-button');
  await wait('#config-message', 'JSON is valid');
  await $('#cfg-name').fill('edit-test');
  await click('#validate-button');
  await wait('#config-message', 'Valid static');
  await confirmed('#save-button');
  await wait('#config-message', 'Configuration saved');
  await confirmed('#rollback-button');
  await wait('#config-message', 'Previous configuration restored');
  assert.equal(await $('#cfg-name').inputValue(), 'node-a');
  await tab('join');
  await click('#join-button');
  await wait('#invite-message', 'Paste');
  if (id === '390-dark') {
    const profile = { v: 1, name: 'joined-linux', network: 'net-a', control: '198.51.100.10:7780',
      control_key: randomBytes(32).toString('hex'), relay: '198.51.100.10:7779', relay_key: randomBytes(32).toString('hex'),
      invite: randomBytes(24).toString('hex') };
    await $('#invite-link-input').fill('ltmesh://join?profile=' + Buffer.from(JSON.stringify(profile)).toString('base64url'));
    await confirmed('#join-button');
    await wait('#invite-message', 'Invite imported');
    await tab('overview');
    await wait('#node-heading', 'joined-linux');
    assert(!(await $('#config-json').inputValue()).includes(profile.invite));
    await snap('joined');
  }
  await click('#logout-button');
  await $('#login-panel').waitFor();
  assert.equal(await $('#token-input').inputValue(), '');
  await context.close();
  report.cases.push(id);
  console.log('PASS', id);
}

async function run() {
  fs.mkdirSync(out, { recursive: true });
  const args = ['-test.run=^TestBrowserFixture$', '-test.timeout=5m'];
  const env = { ...process.env, LTMESH_BROWSER_PORT: String(port) };
  if (host) assert(/^\/[\w./-]+$/.test(fixture));
  const server = host ? spawn('ssh', ['-o', 'BatchMode=yes', '-o', 'ExitOnForwardFailure=yes', '-L',
    `127.0.0.1:${port}:127.0.0.1:${port}`, host, `LTMESH_BROWSER_PORT=${port}`, fixture, ...args]) : spawn(fixture, args, { env });
  server.stderr.pipe(process.stderr);
  const exit = once(server, 'exit');
  let browser;
  try {
    server.stdin.write(token + '\n');
    const lines = createInterface({ input: server.stdout });
    const [ready] = await Promise.race([once(lines, 'line'), exit]);
    assert.equal(ready, 'ready');
    browser = await chromium.launch({ executablePath: process.env.CHROME });
    report.chrome = browser.version();
    for (const width of [1440, 390]) for (const scheme of ['light', 'dark']) await exercise(browser, width, scheme);
    assert.deepEqual(report.errors, []);
    fs.writeFileSync(path.join(out, 'results.json'), JSON.stringify(report, null, 2));
  } finally {
    await browser?.close();
    server.stdin.end('done\n');
    assert.equal((await exit)[0], 0);
  }
}
run().catch(err => { console.error(err); process.exitCode = 1; });
