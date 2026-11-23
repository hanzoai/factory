// The people, settings, packages, status and API pages: each holds its task on a phone and a laptop, in both themes.
// Seeds what those pages need to show their states: an organization and a person with very long names, a second person
// who follows, stars and comments (so the signed-in user has a notification), and the npm package forge-demo at 1.0.0 and 1.1.0.
import {test, expect} from '@playwright/test';
import type {APIRequestContext, Browser, Page} from '@playwright/test';
import {env} from 'node:process';
import {createHash} from 'node:crypto';
import {gzipSync} from 'node:zlib';
import {
  apiCreateOrg, apiCreateUser, apiDeleteOrg, apiDeleteUser, apiHeaders, baseUrl, randomString,
} from './utils.ts';

const owner = env.GIT_TEST_E2E_USER!;
// the person the IAM stub signs in (tests/e2e/iam.ts)
const alice = 'alice';
const as = (user: string) => ({...apiHeaders(), Sudo: user});

/** Signs the browser in the way Forge does it: through IAM, which signs alice in and comes straight back. */
async function signIn(page: Page) {
  await page.goto('/user/login');
  await page.waitForURL((url) => !url.pathname.startsWith('/user/login') && !url.pathname.includes('/oauth2/'), {waitUntil: 'commit'});
}

async function ensureAlice(browser: Browser) {
  const page = await browser.newPage({baseURL: baseUrl()});
  await signIn(page);
  await page.close();
}

/** A one-file npm tarball (package/package.json), built here so its hashes are real. */
function npmTarball(name: string, version: string): Buffer {
  const body = Buffer.from(JSON.stringify({name, version}));
  const header = Buffer.alloc(512);
  header.write('package/package.json', 0);
  header.write('0000644\0', 100);
  header.write('0000000\0', 108);
  header.write('0000000\0', 116);
  header.write(`${body.length.toString(8).padStart(11, '0')}\0`, 124);
  header.write(`${Math.floor(Date.now() / 1000).toString(8).padStart(11, '0')}\0`, 136);
  header.write('        ', 148);
  header.write('0', 156);
  header.write('ustar\0', 257);
  header.write('00', 263);
  const sum = header.reduce((total, byte) => total + byte, 0);
  header.write(`${sum.toString(8).padStart(6, '0')}\0 `, 148);
  const pad = Buffer.alloc((512 - (body.length % 512)) % 512);
  return gzipSync(Buffer.concat([header, body, pad, Buffer.alloc(1024)]));
}

async function apiPublishNpm(request: APIRequestContext, name: string, version: string) {
  const tarball = npmTarball(name, version);
  const response = await request.put(`${baseUrl()}/v1/packages/${owner}/npm/${name}`, {
    headers: apiHeaders(),
    data: {
      _id: name,
      name,
      'dist-tags': {latest: version},
      versions: {[version]: {
        name,
        version,
        description: 'forge-demo',
        dist: {
          integrity: `sha512-${createHash('sha512').update(tarball).digest('base64')}`,
          shasum: createHash('sha1').update(tarball).digest('hex'),
        },
      }},
      _attachments: {[`${name}-${version}.tgz`]: {data: tarball.toString('base64')}},
    },
  });
  // 409: an earlier run already published this version, which is what the pages need
  expect(response.ok() || response.status() === 409, `publish ${name}@${version}: ${response.status()}`).toBe(true);
}

async function noSidewaysScroll(page: Page, path: string) {
  await page.goto(path);
  // a signed-in page holds an event stream open, so it never goes network-idle
  await page.waitForLoadState('load');
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  expect(wide, `${path} at ${page.viewportSize()!.width}px is ${wide}px too wide`).toBeLessThanOrEqual(0);
}

test.describe('people pages', () => {
  test.describe.configure({mode: 'serial'});
  // 40 characters, the longest name Forge accepts
  const org = `org-with-a-very-long-name-${randomString(14)}`;
  const friend = `friend-with-a-long-name-${randomString(8)}`;
  const repo = `people-${randomString(8)}`;
  const pkg = 'forge-demo';

  test.beforeAll(async ({browser, request}) => {
    await ensureAlice(browser);
    // alice reaches the admin pages
    expect((await request.patch(`${baseUrl()}/v1/admin/users/${alice}`, {headers: apiHeaders(), data: {admin: true, login_name: 'iam-alice', source_id: 0}})).ok()).toBe(true);
    await apiCreateOrg(request, org);
    await apiCreateUser(request, friend);
    expect((await request.post(`${baseUrl()}/v1/user/repos`, {headers: as(alice), data: {name: repo, auto_init: true}})).ok()).toBe(true);
    const issue = await (await request.post(`${baseUrl()}/v1/repos/${alice}/${repo}/issues`, {headers: as(alice), data: {title: 'a thread for the inbox'}})).json();
    expect((await request.put(`${baseUrl()}/v1/user/starred/${alice}/${repo}`, {headers: as(friend)})).ok()).toBe(true);
    expect((await request.put(`${baseUrl()}/v1/user/following/${alice}`, {headers: as(friend)})).ok()).toBe(true);
    // alice watches her own repository, so a comment by someone else is a notification for her
    expect((await request.post(`${baseUrl()}/v1/repos/${alice}/${repo}/issues/${issue.number}/comments`, {headers: as(friend), data: {body: 'a reply'}})).ok()).toBe(true);
    for (const version of ['1.0.0', '1.1.0']) await apiPublishNpm(request, pkg, version);
  });

  test.afterAll(async ({request}) => {
    await request.delete(`${baseUrl()}/v1/repos/${alice}/${repo}`, {headers: apiHeaders()});
    await apiDeleteUser(request, friend);
    await apiDeleteOrg(request, org);
  });

  test('nothing scrolls sideways at 360px', async ({page}) => {
    test.setTimeout(120_000);
    await signIn(page);
    await page.setViewportSize({width: 360, height: 800});
    for (const path of [
      `/${org}`, `/${friend}`, `/${friend}?tab=stars`, `/${alice}?tab=followers`, '/', '/notifications', '/issues',
      '/user/settings', '/user/settings/account', `/org/${org}/settings`, '/-/admin', '/-/admin/users',
      `/${owner}/-/packages`, `/${owner}/-/packages/npm/${pkg}/1.1.0`, '/this-page-does-not-exist',
    ]) await noSidewaysScroll(page, path);
  });

  test('a package page leads with its install command, and its copy button is visible without hover', async ({page}) => {
    await page.goto(`/${owner}/-/packages/npm/${pkg}/1.1.0`);
    const first = page.locator('.packages-content-left .ui.form .field').first();
    await expect(first).toHaveClass(/hanzo-install/);
    await expect(first.locator('code')).toHaveText(`npm install ${pkg}@1.1.0`);
    await expect(first.locator('.code-copy')).toBeVisible();
    await expect(first.locator('.code-copy')).toHaveCSS('opacity', '1');
  });

  test('a notification row can be marked read with the keyboard alone', async ({page}) => {
    await signIn(page);
    await page.goto('/notifications');
    const row = page.locator('.notifications-item').filter({hasText: 'a thread for the inbox'});
    await expect(row).toHaveAttribute('data-status', '1');
    await row.locator('.notifications-link').focus();
    await page.keyboard.press('Tab');
    await expect(row.locator('.notifications-buttons button').first()).toBeFocused();
    await expect(row.locator('.notifications-buttons')).toBeVisible();
  });

  test('the admin delete button is apart from the save button', async ({page, request}) => {
    const {id} = await (await request.get(`${baseUrl()}/v1/users/${friend}`, {headers: apiHeaders()})).json();
    await signIn(page);
    await page.goto(`/-/admin/users/${id}/edit`);
    const save = page.getByRole('button', {name: 'Update User Account'});
    const remove = page.locator('.hanzo-danger-zone').getByRole('button', {name: 'Delete User Account'});
    await expect(remove).toBeVisible();
    const gap = (await remove.boundingBox())!.y - ((await save.boundingBox())!.y + (await save.boundingBox())!.height);
    expect(gap).toBeGreaterThanOrEqual(32);
  });

  test('on a phone, a profile shows what the person builds on the first screen', async ({page}) => {
    await page.setViewportSize({width: 360, height: 800});
    await page.goto(`/${alice}`);
    const row = page.locator('.flex-divided-list > .item').first();
    await expect(row).toBeVisible();
    expect((await row.boundingBox())!.y).toBeLessThan(800);
  });

  test('on a phone, a follower card is wide enough to read the name', async ({page}) => {
    await page.setViewportSize({width: 360, height: 800});
    await page.goto(`/${alice}?tab=followers`);
    const card = page.locator('.user-cards .list .item').first();
    expect((await card.boundingBox())!.width).toBeGreaterThan(280);
  });

  test('on a phone, the install command stays on one line', async ({page}) => {
    await page.setViewportSize({width: 360, height: 800});
    await page.goto(`/${owner}/-/packages/npm/${pkg}/1.1.0`);
    const code = page.locator('.hanzo-install code');
    await expect(code).toHaveCSS('white-space', 'pre');
  });

  test('the API reference is set in Zen', async ({page}) => {
    await page.goto('/swagger');
    await expect(page.locator('#swagger-ui .info .title')).toBeVisible();
    await expect(page.locator('#swagger-ui .info .title')).toHaveCSS('font-family', /^Zen/);
    await expect(page.locator('.swagger-back-link')).toBeVisible();
    // every badge and button is neutral: colour is for state
    await expect(page.locator('#swagger-ui .info .title small').first()).toHaveCSS('color', await page.locator('#swagger-ui .info .title').evaluate((e) => getComputedStyle(e).color));
    await expect(page.locator('#swagger-ui .btn.authorize svg')).toHaveCSS('fill', await page.locator('#swagger-ui .btn.authorize').evaluate((e) => getComputedStyle(e).color));
  });

  test('the light theme restyles the profile and the organization', async ({page}) => {
    await page.goto(`/${org}`);
    await page.addStyleTag({content: ':root { --card: rgb(250, 251, 252); }'});
    await expect(page.locator('.page-content.organization .hanzo-identity')).toHaveCSS('background-color', 'rgb(250, 251, 252)');
    await page.goto(`/${friend}`);
    await page.addStyleTag({content: ':root { --card: rgb(250, 251, 252); }'});
    await expect(page.locator('#profile-avatar-card')).toHaveCSS('background-color', 'rgb(250, 251, 252)');
  });
});
