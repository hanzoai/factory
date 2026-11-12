// What a forge upgraded from a database a past release left behind must show.
// Driven by tools/test-upgrade.sh, which has already run the new init against
// that database and started the server; this reads the running forge the way a
// person and the org-seeder sidecar do.
//
// Run: SITE=… ISSUER=… node tests/upgrade/check.ts
import assert from 'node:assert/strict';
import {env} from 'node:process';
import {chromium} from '@playwright/test';

const site = env.SITE!;
const issuer = env.ISSUER!;
const pill = '9999px';
let step = 0;
const ok = (what: string) => console.log(`ok ${++step} - ${what}`);

const version = await fetch(`${site}/v1/version`); // eslint-disable-line no-restricted-globals
assert.equal(version.status, 200);
assert.ok((await version.json()).version);
ok('/v1/version answers');

// The sign-in goes straight to hanzo.id's authorize endpoint, and nowhere else.
const straight = await fetch(`${site}/user/login`, {redirect: 'manual'}); // eslint-disable-line no-restricted-globals
assert.equal(straight.status, 303);
assert.ok(straight.headers.get('location')!.startsWith(`${issuer}/v1/iam/oauth/authorize?`), straight.headers.get('location')!);
ok('GET /user/login redirects to the IAM authorize endpoint');

const browser = await chromium.launch();
try {
  // The page a sign-out lands on: one way in, no form of the forge's own.
  const out = await browser.newPage({baseURL: site});
  await out.goto('/user/login?from=logout');
  const links = out.locator('a[href*="/user/oauth2/"]');
  assert.equal(await links.count(), 1);
  assert.equal((await links.first().innerText()).trim(), 'Sign in with Hanzo');
  assert.equal(await out.locator('form, input').count(), 0);
  assert.equal(await out.getByText(/sign up|create an account|google|github|password|openid/i).count(), 0);
  ok('the sign-in page offers only "Sign in with Hanzo"');

  // The mark, not the wordmark, on the landing and a signed-out page, and no override of ours.
  for (const path of ['/', '/explore/repos']) {
    const page = await browser.newPage({baseURL: site});
    await page.goto(path);
    const logo = page.locator('#navbar-logo');
    assert.equal(await logo.locator('img[src$="/img/logo.svg"]').count(), 1, path);
    assert.equal((await logo.innerText()).trim(), '', `${path}: the mark alone`);
    assert.ok(!(await page.content()).includes('STALE-OVERRIDE'), `${path}: a template the volume kept shadows the image`);
    await page.close();
  }
  ok('the navbar shows the mark, and no template from the volume shadows the image');

  // alice signs in through IAM and is the account the old database linked to her subject.
  const page = await browser.newPage({baseURL: site});
  await page.goto('/user/login?redirect_to=%2Fuser%2Fsettings');
  await page.waitForURL('**/user/settings');
  assert.equal(await page.locator('#username').inputValue(), 'alice');
  ok('an account linked by the old database signs in through hanzo.id as itself');

  // A repository, and its page: split pills for Watch, Star and Fork, counters and avatars round.
  const name = `upgrade-${Date.now().toString(36)}`;
  await page.goto('/repo/create');
  await page.locator('input[name="repo_name"]').fill(name);
  await page.locator('#auto-init').click();
  await page.getByRole('button', {name: 'Create Repository'}).click();
  await page.waitForURL(`**/alice/${name}`);
  const radius = (selector: string, corner: string) => page.locator(selector).first().evaluate((el, c) => getComputedStyle(el)[c as 'borderTopLeftRadius'], corner);
  assert.equal(await radius('.repo-header .ui.labeled.button > .button', 'borderTopLeftRadius'), pill);
  assert.equal(await radius('.repo-header .ui.labeled.button > .label', 'borderTopRightRadius'), pill);
  assert.equal(await radius('#navbar img.ui.avatar', 'borderTopLeftRadius'), pill);
  assert.ok(await page.locator('.repo-header').boundingBox().then((b) => b!.width) > 1000, 'the repository header spans the page');
  ok('a repository page renders with pill controls and circular avatars (computed border-radius)');
} finally {
  await browser.close();
}
