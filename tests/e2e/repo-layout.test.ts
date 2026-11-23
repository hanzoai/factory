// Repository pages (family R) at phone width: each page's own controls fit the screen, and each page leads with its task.
import {test, expect} from '@playwright/test';
import type {Page} from '@playwright/test';
import {apiCreateBranch, apiCreateFile, apiCreateRepo, apiDeleteRepo, apiHeaders, login, randomString} from './utils.ts';
import {env} from 'node:process';

async function overflow(page: Page) {
  await page.waitForLoadState('load');
  return page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
}

test.describe('repository pages at 360px', () => {
  const repo = `rl-${randomString(8)}`;
  const owner = env.GIT_TEST_E2E_USER!;
  // a branch name long enough to overflow a picker button that cannot shrink
  const branch = `feature/a-branch-name-long-enough-to-overflow-${randomString(4)}`;

  test.beforeAll(async ({request}) => {
    await apiCreateRepo(request, {name: repo});
    await apiCreateBranch(request, owner, repo, branch);
    await apiCreateFile(request, owner, repo, 'docs/guide.md', '# Guide\n', {branch});
  });

  test.afterAll(async ({request}) => {
    await apiDeleteRepo(request, owner, repo);
  });

  test('the editor tab row wraps instead of widening the page', async ({page}) => {
    await login(page);
    await page.setViewportSize({width: 360, height: 800});
    await page.goto(`/${owner}/${repo}/_edit/main/README.md`);
    await expect(page.locator('.repo-editor-menu')).toBeVisible();
    expect(await overflow(page)).toBeLessThanOrEqual(0);
    const menu = await page.locator('.repo-editor-menu').boundingBox();
    expect(menu!.x + menu!.width).toBeLessThanOrEqual(360);
  });

  test('compare: the branch pickers and the commit table stay inside the screen', async ({page}) => {
    await page.setViewportSize({width: 360, height: 800});
    await page.goto(`/${owner}/${repo}/compare/main...${branch}`);
    await expect(page.locator('.choose.branch')).toBeVisible();
    expect(await overflow(page)).toBeLessThanOrEqual(0);
  });

  test('wiki: the page text stops at reading width on a wide screen', async ({page, request}) => {
    await login(page);
    await request.post(`/v1/repos/${owner}/${repo}/wiki/new`, {
      headers: apiHeaders(),
      data: {title: 'Home', content_base64: Buffer.from(`# Home\n\n${'A long line of wiki prose. '.repeat(40)}\n`).toString('base64')},
    });
    await page.setViewportSize({width: 1440, height: 900});
    await page.goto(`/${owner}/${repo}/wiki`);
    const paragraph = await page.locator('.wiki-content-main p').first().boundingBox();
    expect(paragraph!.width).toBeLessThanOrEqual(768);
  });

  test('issues: a row\'s "opened … by …" line wraps as words, not one letter per line', async ({page, request}) => {
    await request.post(`/v1/repos/${owner}/${repo}/issues`, {headers: apiHeaders(), data: {title: 'A row with a long author line'}});
    await page.setViewportSize({width: 360, height: 800});
    await page.goto(`/${owner}/${repo}/issues`);
    const line = page.locator('#issue-list .item-body > .flex-text-inline:not(.index)').first();
    // the sentence keeps at least most of the row's width: when it was squeezed it stood about two letters wide
    expect((await line.boundingBox())!.width).toBeGreaterThan(120);
  });

  test('pull request: every tab, Files Changed included, is on screen at 360px', async ({page, request}) => {
    const response = await request.post(`/v1/repos/${owner}/${repo}/pulls`, {headers: apiHeaders(), data: {head: branch, base: 'main', title: 'tabs'}});
    const {number} = await response.json();
    await page.setViewportSize({width: 360, height: 800});
    await page.goto(`/${owner}/${repo}/pulls/${number}`);
    for (const tab of await page.locator('.pull.tabular.menu > .item').all()) {
      const box = (await tab.boundingBox())!;
      expect(box.x + box.width).toBeLessThanOrEqual(360);
    }
  });
});
