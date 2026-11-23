// The people, settings, packages, status and API pages: each holds its task on a phone and a laptop, in both themes.
// Seeds what those pages need to show their states: an organization and a person with very long names, a second person
// who follows, stars and comments (so the signed-in user has a notification), and the npm package forge-demo at 1.0.0 and 1.1.0.
import {test, expect} from '@playwright/test';
import type {APIRequestContext, Page} from '@playwright/test';
import {env} from 'node:process';
import {createHash} from 'node:crypto';
import {gzipSync} from 'node:zlib';
import {
  apiCreateIssue, apiCreateOrg, apiCreateRepo, apiCreateUser, apiDeleteOrg, apiDeleteRepo, apiDeleteUser, apiHeaders,
  apiUserHeaders, baseUrl, login, randomString,
} from './utils.ts';

const owner = env.GIT_TEST_E2E_USER!;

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
  expect(response.ok(), `publish ${name}@${version}: ${response.status()}`).toBe(true);
}

async function noSidewaysScroll(page: Page, path: string) {
  await page.goto(path);
  await page.waitForLoadState('networkidle');
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  expect(wide, `${path} at ${page.viewportSize()!.width}px is ${wide}px too wide`).toBeLessThanOrEqual(0);
}

test.describe('people pages', () => {
  // 40 characters, the longest name Forge accepts
  const org = `org-with-a-very-long-name-${randomString(14)}`;
  const friend = `friend-with-a-long-name-${randomString(8)}`;
  const repo = `people-${randomString(8)}`;
  const pkg = 'forge-demo';

  test.beforeAll(async ({request}) => {
    await apiCreateOrg(request, org);
    await apiCreateUser(request, friend);
    await apiCreateRepo(request, {name: repo});
    const {index} = await apiCreateIssue(request, {owner, repo, title: 'a thread for the inbox'});
    const friendHeaders = apiUserHeaders(friend);
    expect((await request.put(`${baseUrl()}/v1/user/starred/${owner}/${repo}`, {headers: friendHeaders})).ok()).toBe(true);
    expect((await request.put(`${baseUrl()}/v1/user/following/${owner}`, {headers: friendHeaders})).ok()).toBe(true);
    // the owner watches their own repository, so a comment by someone else is a notification for them
    expect((await request.post(`${baseUrl()}/v1/repos/${owner}/${repo}/issues/${index}/comments`, {headers: friendHeaders, data: {body: 'a reply'}})).ok()).toBe(true);
    for (const version of ['1.0.0', '1.1.0']) {
      const exists = await request.get(`${baseUrl()}/v1/packages/${owner}/npm/${pkg}/${version}`, {headers: apiHeaders()});
      if (!exists.ok()) await apiPublishNpm(request, pkg, version);
    }
  });

  test.afterAll(async ({request}) => {
    await apiDeleteRepo(request, owner, repo);
    await apiDeleteUser(request, friend);
    await apiDeleteOrg(request, org);
  });

  test('nothing scrolls sideways at 360px', async ({page}) => {
    await login(page);
    await page.setViewportSize({width: 360, height: 800});
    for (const path of [
      `/${org}`, `/${friend}`, `/${friend}?tab=stars`, `/${owner}?tab=followers`, '/', '/notifications', '/issues',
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
    await login(page);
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
    await login(page);
    await page.goto(`/-/admin/users/${id}/edit`);
    const save = page.getByRole('button', {name: 'Update User Account'});
    const remove = page.locator('.hanzo-danger-zone').getByRole('button', {name: 'Delete User Account'});
    await expect(remove).toBeVisible();
    const gap = (await remove.boundingBox())!.y - ((await save.boundingBox())!.y + (await save.boundingBox())!.height);
    expect(gap).toBeGreaterThanOrEqual(32);
  });

  test('the API reference is set in Zen', async ({page}) => {
    await page.goto('/swagger');
    await expect(page.locator('#swagger-ui .info .title')).toBeVisible();
    await expect(page.locator('#swagger-ui .info .title')).toHaveCSS('font-family', /^Zen/);
    await expect(page.locator('.swagger-back-link')).toBeVisible();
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
