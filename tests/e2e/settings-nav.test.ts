// Settings section nav (family S): on a phone it folds into one control naming the current section, so the form is in the
// first screen; on a wide screen it is the open list it always was. A native details element, so it works without script.
import {test, expect} from '@playwright/test';
import type {Page} from '@playwright/test';
import {apiHeaders, baseUrl, randomString} from './utils.ts';

const alice = 'alice';
const as = (user: string) => ({...apiHeaders(), Sudo: user});
const org = `nav-${randomString(6)}`;
const repo = `nav-${randomString(6)}`;

async function signIn(page: Page) {
  await page.goto('/user/login');
  await page.waitForURL((url) => !url.pathname.startsWith('/user/login') && !url.pathname.includes('/oauth2/'), {waitUntil: 'commit'});
}

// each settings family, with the link that is current on that page
const pages = [
  {path: '/user/settings', current: 'Profile'},
  {path: `/org/${org}/settings`, current: 'Organization'},
  {path: `/${alice}/${repo}/settings`, current: 'Repository'},
  {path: `/${alice}/${repo}/settings/actions/general`, current: 'General'},
];

test.describe('settings section nav', () => {
  test.beforeAll(async ({browser, request}) => {
    const page = await browser.newPage({baseURL: baseUrl()});
    await signIn(page);
    await page.close();
    await request.post(`${baseUrl()}/v1/orgs`, {headers: as(alice), data: {username: org}});
    await request.post(`${baseUrl()}/v1/user/repos`, {headers: as(alice), data: {name: repo, auto_init: true}});
  });

  test.afterAll(async ({request}) => {
    await request.delete(`${baseUrl()}/v1/repos/${alice}/${repo}`, {headers: apiHeaders()});
    await request.delete(`${baseUrl()}/v1/orgs/${org}`, {headers: apiHeaders()});
  });

  test('on a phone the nav is one control that names the current section, and the form starts in the first screen', async ({page}) => {
    await signIn(page);
    await page.setViewportSize({width: 360, height: 800});
    for (const {path, current} of pages) {
      await page.goto(path);
      const nav = page.locator('.hanzo-section-nav');
      const summary = nav.locator('> summary');
      await expect(summary, path).toBeVisible();
      await expect(summary, path).toHaveText(current);
      await expect(nav.locator('.ui.menu a.item').first(), path).toBeHidden();
      const form = await page.locator('.flex-container-main .ui.attached.header').first().boundingBox();
      expect(form!.y, path).toBeLessThan(800);

      // it opens the full menu, the current link marked
      await summary.click();
      await expect(nav.locator('.ui.menu a.item').first(), path).toBeVisible();
      await expect(nav.locator('a[aria-current="page"]'), path).toHaveCount(1);
      await expect(nav.locator('a[aria-current="page"]'), path).toHaveText(current);
    }
  });

  test('without script the fold still opens', async ({browser}) => {
    const context = await browser.newContext({baseURL: baseUrl(), javaScriptEnabled: false, viewport: {width: 360, height: 800}});
    const page = await context.newPage();
    await signIn(page);
    await page.goto('/user/settings');
    const nav = page.locator('.hanzo-section-nav');
    await expect(nav.locator('.ui.menu a.item').first()).toBeHidden();
    await nav.locator('> summary').click();
    await expect(nav.locator('.ui.menu a.item').first()).toBeVisible();
    await context.close();
  });

  test('on a wide screen the nav is the open list, with no fold control', async ({page}) => {
    await signIn(page);
    await page.setViewportSize({width: 1440, height: 900});
    for (const {path} of pages) {
      await page.goto(path);
      const nav = page.locator('.hanzo-section-nav');
      await expect(nav.locator('> summary'), path).toBeHidden();
      await expect(nav.locator('.ui.menu a.item').first(), path).toBeVisible();
      // the title sits 4px above the first link, as it did inside the menu
      const title = await page.locator('.flex-container-nav > .header.item').boundingBox();
      const first = await nav.locator('.ui.menu > a.item').first().boundingBox();
      expect(Math.round(first!.y - (title!.y + title!.height)), path).toBe(4);
    }
  });
});
