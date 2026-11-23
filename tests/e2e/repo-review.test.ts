// Repository pages (family R), design review: each page leads with its task and keeps one primary action, at 1440px and
// at 360px. Seeds one repository with history, branches, a pull request, releases and a wiki, a template, and a long name.
import {test, expect} from '@playwright/test';
import type {Page} from '@playwright/test';
import {apiHeaders, baseUrl, randomString} from './utils.ts';

const alice = 'alice';
const as = (user: string) => ({...apiHeaders(), Sudo: user});
const repo = `rv-${randomString(6)}`;
const template = `rv-tpl-${randomString(6)}`;
const org = `rv-org-with-a-long-name-${randomString(6)}`;
const longRepo = `a-repository-name-long-enough-to-wrap-on-a-phone-${randomString(4)}`;
const b64 = (s: string) => Buffer.from(s).toString('base64');

async function signIn(page: Page) {
  await page.goto('/user/login');
  await page.waitForURL((url) => !url.pathname.startsWith('/user/login') && !url.pathname.includes('/oauth2/'), {waitUntil: 'commit'});
}

const phone = {width: 360, height: 800};
const wide = {width: 1440, height: 900};

test.describe('repository pages, design review', () => {
  let sha = '';

  test.beforeAll(async ({browser, request}) => {
    const page = await browser.newPage({baseURL: baseUrl()});
    await signIn(page);
    await page.close();
    const api = (method: 'post' | 'put' | 'patch', path: string, data?: unknown) => request[method](`${baseUrl()}/v1${path}`, {headers: as(alice), data});
    await api('post', '/user/repos', {name: repo, auto_init: true, description: 'A repository for the design review.'});
    await api('post', `/repos/${alice}/${repo}/contents/src/main.ts`, {content: b64('export const x = 1;\n'), message: 'Merge the long-running feature branch that rewrites the walker and its tests'});
    await api('post', `/repos/${alice}/${repo}/branches`, {new_branch_name: 'feature/one', old_branch_name: 'main'});
    await api('post', `/repos/${alice}/${repo}/contents/src/one.ts`, {content: b64('export const one = 1;\n'), message: 'Add one', branch: 'feature/one'});
    await api('post', `/repos/${alice}/${repo}/pulls`, {head: 'feature/one', base: 'main', title: 'Add one'});
    await api('post', `/repos/${alice}/${repo}/releases`, {tag_name: 'v1.0.0', name: 'v1.0.0', body: 'First.'});
    await api('post', `/repos/${alice}/${repo}/releases`, {tag_name: 'v1.1.0-rc.1', name: 'v1.1.0 release candidate', body: 'Try it.', prerelease: true});
    await api('post', `/repos/${alice}/${repo}/wiki/new`, {title: 'Home', content_base64: b64('# Home\n\nWelcome.\n')});
    await api('post', '/user/repos', {name: template, auto_init: true});
    await api('patch', `/repos/${alice}/${template}`, {template: true});
    await api('post', '/orgs', {username: org});
    await api('post', `/orgs/${org}/repos`, {name: longRepo, auto_init: true});
    const commits = await (await request.get(`${baseUrl()}/v1/repos/${alice}/${repo}/commits?limit=1`, {headers: as(alice)})).json();
    sha = commits[0].sha;
  });

  test.afterAll(async ({request}) => {
    for (const name of [`${alice}/${repo}`, `${alice}/${template}`, `${org}/${longRepo}`]) {
      await request.delete(`${baseUrl()}/v1/repos/${name}`, {headers: apiHeaders()});
    }
    await request.delete(`${baseUrl()}/v1/orgs/${org}`, {headers: apiHeaders()});
  });

  test.beforeEach(async ({page}) => {
    await signIn(page);
  });

  test('code home on a phone: what the repository is, then the files; the code search follows them', async ({page}) => {
    await page.setViewportSize(phone);
    await page.goto(`/${alice}/${repo}`);
    const description = await page.locator('.repo-description').boundingBox();
    const files = await page.locator('#repo-files-table').boundingBox();
    const search = await page.locator('.repo-home-sidebar-top > form').boundingBox();
    expect(description!.y).toBeLessThan(files!.y);
    expect(search!.y).toBeGreaterThan(files!.y + files!.height);
  });

  test('a long owner/name on a phone flows as text: the name starts on the owner\'s last line', async ({page}) => {
    await page.setViewportSize(phone);
    await page.goto(`/${org}/${longRepo}`);
    const lines = await page.locator('.repo-header .tw-text-18').evaluate((el) => {
      const [owner, name] = el.querySelectorAll('a');
      const ownerRects = owner.getClientRects();
      return {ownerLast: ownerRects[ownerRects.length - 1].top, nameFirst: name.getClientRects()[0].top};
    });
    expect(Math.abs(lines.nameFirst - lines.ownerLast)).toBeLessThan(4);
  });

  test('commits on a phone: the message takes the row', async ({page}) => {
    await page.setViewportSize(phone);
    await page.goto(`/${alice}/${repo}/commits/branch/main`);
    const message = await page.locator('#commits-table tbody td.message').first().boundingBox();
    expect(message!.width).toBeGreaterThan(280);
  });

  test('branches on a phone: the name has the row, and ahead/behind sits beside the pull request', async ({page}) => {
    await page.setViewportSize(phone);
    await page.goto(`/${alice}/${repo}/branches`);
    const row = page.locator('.repository.branches .ui.table.unstackable tr').filter({hasText: 'feature/one'});
    const name = await row.locator('td').nth(0).boundingBox();
    const divergence = await row.locator('td').nth(1).boundingBox();
    const pull = await row.locator('td').nth(2).boundingBox();
    expect(name!.width).toBeGreaterThan(280);
    expect(Math.abs(divergence!.y + divergence!.height / 2 - (pull!.y + pull!.height / 2))).toBeLessThan(8);
  });

  test('releases on a phone: no empty band above a release, and its label is never cut', async ({page}) => {
    await page.setViewportSize(phone);
    await page.goto(`/${alice}/${repo}/releases`);
    const meta = await page.locator('#release-list .release-entry .meta').first().boundingBox();
    expect(meta!.height).toBeLessThan(48);
    const card = await page.locator('#release-list .release-entry .detail').first().boundingBox();
    const label = await page.locator('#release-list .release-list-title .ui.label').first().boundingBox();
    expect(label!.x + label!.width).toBeLessThanOrEqual(card!.x + card!.width);
    expect(await page.locator('#release-list .release-list-title .ui.label').first().evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  });

  test('a diff summary is monochrome but for additions and deletions', async ({page}) => {
    await page.setViewportSize(wide);
    await page.goto(`/${alice}/${repo}/commit/${sha}`);
    const stats = page.locator('.diff-detail-stats');
    await expect(stats.locator('strong').first()).toHaveCSS('color', await stats.evaluate((el) => getComputedStyle(el).color));
  });

  test('one primary action per view: a commit, a template, a wiki page', async ({page}) => {
    await page.setViewportSize(wide);
    for (const path of [`/${alice}/${repo}/commit/${sha}`, `/${alice}/${template}`, `/${alice}/${repo}/wiki`, `/${alice}/${repo}`]) {
      await page.goto(path);
      await expect(page.locator('.page-content .ui.primary.button:visible'), path).toHaveCount(1);
    }
    // deleting a wiki page is a red outline, not a filled block competing with the page's action
    await page.goto(`/${alice}/${repo}/wiki`);
    await expect(page.locator('.repo-button-row .ui.red.button')).toHaveClass(/\bbasic\b/);
  });

  test('cancelling an edit is a plain button, not a red one', async ({page}) => {
    await page.setViewportSize(wide);
    await page.goto(`/${alice}/${repo}/_upload/main/`);
    const cancel = page.locator('a.ui.button').filter({hasText: 'Cancel'});
    await expect(cancel).toHaveClass(/\bui button\b/);
    await expect(cancel).not.toHaveClass(/\bred\b/);
  });

  test('pull request tabs are the one pill tab, the active first tab included', async ({page}) => {
    await page.setViewportSize(wide);
    await page.goto(`/${alice}/${repo}/pulls/1`);
    await expect(page.locator('.pull.tabular.menu .active.item')).toHaveCSS('border-top-right-radius', '9999px');
  });

  test('insights on a phone: each count label wraps between words', async ({page}) => {
    await page.setViewportSize(phone);
    await page.goto(`/${alice}/${repo}/activity`);
    for (const stat of await page.locator('.ui.horizontal.segments > a.segment').all()) {
      expect((await stat.boundingBox())!.width).toBeGreaterThan(140);
    }
  });

  test('migrate: every source is a compact row, at 1440 and at 360', async ({page}) => {
    for (const size of [wide, phone]) {
      await page.setViewportSize(size);
      await page.goto('/repo/migrate');
      for (const entry of await page.locator('.migrate-entry').all()) {
        expect((await entry.boundingBox())!.height, `${size.width}px`).toBeLessThan(120);
      }
    }
  });

  test('editor on a phone: the tab row stays one row inside the screen', async ({page}) => {
    await page.setViewportSize(phone);
    await page.goto(`/${alice}/${repo}/_edit/main/README.md`);
    const menu = await page.locator('.repo-editor-menu').boundingBox();
    const tab = await page.locator('.repo-editor-menu > .item').first().boundingBox();
    expect(menu!.height).toBeLessThan(tab!.height * 1.5);
    expect(menu!.x + menu!.width).toBeLessThanOrEqual(360);
  });

  test('issues on a phone: open and closed come before the filters', async ({page}) => {
    await page.setViewportSize(phone);
    await page.goto(`/${alice}/${repo}/issues`);
    const state = await page.locator('#issue-filters .issue-list-toolbar-left').boundingBox();
    const filters = await page.locator('#issue-filters .issue-list-toolbar-right').boundingBox();
    expect(state!.y).toBeLessThan(filters!.y);
    expect(filters!.height).toBeLessThan(100);
  });
});
