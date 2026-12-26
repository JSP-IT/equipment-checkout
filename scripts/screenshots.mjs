// Captures the README screenshots from two running instances with demo data, one English and one Finnish, and
// checks the colour contrast of the main pages in the light and dark themes with axe-core (WCAG 2 AA):
//   docker build -t equipment-checkout:local .
//   docker run -d --name eqc-en -p 127.0.0.1:3314:8080 -e ADMIN_EMAIL=admin@example.com \
//     -e ADMIN_PASSWORD=admin-demo-2026 -e ADMIN_NAME="Alex Admin" -e DEMO_DATA=true equipment-checkout:local
//   docker run -d --name eqc-fi -p 127.0.0.1:3315:8080 -e ADMIN_EMAIL=admin@example.com \
//     -e ADMIN_PASSWORD=admin-demo-2026 -e ADMIN_NAME="Aino Pääkäyttäjä" -e DEMO_DATA=true -e DEFAULT_LANGUAGE=fi \
//     equipment-checkout:local
//   npm install --no-save playwright-core axe-core
//   node scripts/screenshots.mjs
// --playwright-dir and --axe-dir may name other folders that have node_modules/playwright-core and
// node_modules/axe-core. Uses the locally installed Microsoft Edge (set BROWSER_CHANNEL=chrome for Google Chrome).
// The demo data is written in the instance's language; start both instances the same day so that they show the
// same records and dates. The Finnish instance also gives a Finnish version of every English screenshot, saved in
// docs/screenshots/fi/ with the same file name (same views, sizes and themes).
import { createRequire } from 'node:module';
import { mkdir } from 'node:fs/promises';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

// Options: --playwright-dir DIR, --axe-dir DIR, --en URL, --fi URL; or the environment variables PLAYWRIGHT_DIR,
// AXE_DIR, EN_URL and FI_URL.
const args = process.argv.slice(2);
const option = (name, env) => {
  const i = args.indexOf(`--${name}`);
  return i >= 0 && i + 1 < args.length ? args[i + 1] : process.env[env];
};
const here = fileURLToPath(new URL('.', import.meta.url));
const requireFrom = (dir) => createRequire(join(dir ?? here, 'noop.js'));
const { chromium } = requireFrom(option('playwright-dir', 'PLAYWRIGHT_DIR'))('playwright-core');
const axePath = requireFrom(option('axe-dir', 'AXE_DIR')).resolve('axe-core/axe.min.js');

const en = option('en', 'EN_URL') ?? 'http://127.0.0.1:3314';
const fi = option('fi', 'FI_URL') ?? 'http://127.0.0.1:3315';
const out = fileURLToPath(new URL('../docs/screenshots/', import.meta.url));
await mkdir(`${out}fi/`, { recursive: true });

const browser = await chromium.launch({ channel: process.env.BROWSER_CHANNEL ?? 'msedge' });
const problems = [];

async function session(base, label, viewport = { width: 1280, height: 860 }, scheme = 'light', options = {}) {
  const context = await browser.newContext({ viewport, deviceScaleFactor: 1, colorScheme: scheme, locale: /\bfi\b/.test(label) ? 'fi-FI' : 'en-GB', ...options });
  const page = await context.newPage();
  page.on('console', (m) => { if (m.type() === 'error' || m.type() === 'warning') problems.push(`[${label}] console: ${m.text()}`); });
  page.on('pageerror', (e) => problems.push(`[${label}] page error: ${e.message}`));
  await page.goto(`${base}/login`);
  await page.fill('input[name=email]', 'admin@example.com');
  await page.fill('input[name=password]', 'admin-demo-2026');
  await Promise.all([page.waitForURL((u) => !u.pathname.startsWith('/login')), page.click('form[action="/login"] button[type=submit]')]);
  return { page, base, label };
}

async function shot({ page, base }, path, name, options = {}) {
  await page.goto(`${base}${path}`);
  await page.waitForTimeout(300);
  let clip;
  if (options.crop) {
    // Short pages: cut the empty space below the content, keeping a bottom margin as wide as the top one.
    const bottom = await page.evaluate(() =>
      Math.max(...[...document.body.querySelectorAll('*')].map((e) => e.getBoundingClientRect().bottom)));
    const { width, height } = page.viewportSize();
    clip = { x: 0, y: 0, width, height: Math.min(Math.ceil(bottom) + 32, height) };
  }
  await page.screenshot({ path: out + name, fullPage: options.fullPage ?? false, clip });
  console.log('saved', name);
}

// first returns the address of the first record (prefix and a UUID) that a list page links to.
async function first({ page, base }, path, prefix) {
  await page.goto(`${base}${path}`);
  const hrefs = await page.locator('main a').evaluateAll((links) => links.map((a) => a.getAttribute('href')));
  const href = hrefs.find((h) => h && h.startsWith(prefix) && /^[0-9a-f-]{36}$/.test(h.slice(prefix.length)));
  if (!href) throw new Error(`no ${prefix} link on ${path}`);
  return href;
}

// records finds the pages of a few demo records; each instance has its own IDs.
async function records(s) {
  return {
    camera: await first(s, '/equipment?q=DEMO-AV-02', '/equipment/'),
    projector: await first(s, '/equipment?q=DEMO-AV-01', '/equipment/'),
    overdue: await first(s, '/loans?state=overdue&q=DEMO-TL-01', '/loans/'),
    missing: await first(s, '/equipment?q=DEMO-TL-02', '/equipment/'), // marked missing by the demo inventory count
    count: await first(s, '/inventory', '/inventory/'),
  };
}

// The README screenshots of one instance: English in docs/screenshots/, Finnish in docs/screenshots/fi/.
async function readmeShots(base, lang) {
  const dir = lang === 'fi' ? 'fi/' : '';
  const s = await session(base, lang);
  const { camera, projector, overdue, missing, count } = await records(s);
  await shot(s, '/', `${dir}dashboard.png`, { fullPage: true });
  await shot(s, '/equipment', `${dir}equipment.png`, { fullPage: true });
  await shot(s, projector, `${dir}equipment-item.png`, { fullPage: true });
  await shot(s, '/loans', `${dir}loans.png`, { fullPage: true });
  await shot(s, overdue, `${dir}loan.png`, { fullPage: true });
  await shot(s, '/labels?q=DEMO-AV', `${dir}labels.png`, { crop: true });
  await shot(s, '/settings', `${dir}settings.png`, { fullPage: true });
  await shot(s, '/inventory', `${dir}inventory.png`);
  await shot(s, count, `${dir}inventory-count.png`, { fullPage: true });
  await shot(s, missing, `${dir}equipment-missing.png`, { fullPage: true });
  if (lang === 'fi') {
    await shot(s, '/', 'dashboard-fi.png', { fullPage: true });
    await shot(s, '/loans?state=overdue', 'loans-fi.png');
  }

  const dark = await session(base, `${lang}-dark`, { width: 1280, height: 860 }, 'dark');
  await shot(dark, '/', `${dir}dashboard-dark.png`, { fullPage: true });
  await shot(dark, camera, `${dir}equipment-item-dark.png`);
  await shot(dark, '/inventory', `${dir}inventory-dark.png`);
  await shot(dark, count, `${dir}inventory-count-dark.png`);
  await shot(dark, missing, `${dir}equipment-missing-dark.png`);

  const phone = await session(base, `${lang}-phone`, { width: 390, height: 844 });
  await shot(phone, '/loans?state=overdue', `${dir}mobile.png`);
}

await readmeShots(en, 'en');
await readmeShots(fi, 'fi');

// Colour contrast in both themes. axe-core is injected, so these sessions bypass the Content Security Policy.
for (const scheme of ['light', 'dark']) {
  for (const [base, lang] of [[en, 'en'], [fi, 'fi']]) {
    const s = await session(base, `axe-${lang}-${scheme}`, { width: 1280, height: 860 }, scheme, { bypassCSP: true });
    const r = await records(s);
    const pages = ['/', '/equipment', '/equipment?missing=1', r.projector, r.camera, r.missing, '/inventory', r.count,
      '/loans', r.overdue, '/borrowers', '/categories', '/settings', '/settings/webhooks', '/settings/api-tokens', '/audit',
      '/import', '/labels?q=DEMO', '/account', '/users'];
    for (const path of pages) {
      await s.page.goto(`${base}${path}`);
      await s.page.addScriptTag({ path: axePath });
      const res = await s.page.evaluate(() => window.axe.run(document, { runOnly: { type: 'rule', values: ['color-contrast'] } }));
      for (const v of res.violations) {
        for (const n of v.nodes) problems.push(`[contrast ${lang} ${scheme}] ${path}: ${n.target.join(' ')}: ${n.failureSummary.replace(/\s+/g, ' ')}`);
      }
    }
    await s.page.context().close();
    console.log(`contrast checked: ${lang} ${scheme}, ${pages.length} pages`);
  }
}

await browser.close();
if (problems.length) {
  console.error(problems.join('\n'));
  process.exit(1);
}
console.log('no problems found');
