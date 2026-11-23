// Repository pages (family R) at phone width: each page's own controls fit the screen, and each page leads with its task.
import {test, expect} from '@playwright/test';
import type {Page} from '@playwright/test';
import {apiCreateBranch, apiCreateFile, apiCreateRepo, apiDeleteRepo, apiHeaders, randomString} from './utils.ts';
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

  test('the editor tab row wraps instead of widening the page', async ({page, request}) => {
    // sign-in is Hanzo IAM's: the stub signs alice in, and the editor needs a repository she can write to
    await page.goto('/user/login?redirect_to=%2F');
    await page.waitForURL((url) => !url.pathname.startsWith('/user/login'));
    const mine = `rl-edit-${randomString(8)}`;
    await request.post('/v1/user/repos', {headers: {...apiHeaders(), Sudo: 'alice'}, data: {name: mine, auto_init: true}});
    await page.setViewportSize({width: 360, height: 800});
    await page.goto(`/alice/${mine}/_edit/main/README.md`);
    await expect(page.locator('.repo-editor-menu')).toBeVisible();
    expect(await overflow(page)).toBeLessThanOrEqual(0);
    const menu = await page.locator('.repo-editor-menu').boundingBox();
    expect(menu!.x + menu!.width).toBeLessThanOrEqual(360);
    await request.delete(`/v1/repos/alice/${mine}`, {headers: apiHeaders()});
  });

  test('compare: the branch pickers and the commit table stay inside the screen', async ({page}) => {
    await page.setViewportSize({width: 360, height: 800});
    await page.goto(`/${owner}/${repo}/compare/main...${branch}`);
    await expect(page.locator('.choose.branch')).toBeVisible();
    expect(await overflow(page)).toBeLessThanOrEqual(0);
  });

  test('wiki: the page text stops at reading width on a wide screen', async ({page, request}) => {
    await request.post(`/v1/repos/${owner}/${repo}/wiki/new`, {
      headers: apiHeaders(),
      data: {title: 'Home', content_base64: Buffer.from(`# Home\n\n${'A long line of wiki prose. '.repeat(40)}\n`).toString('base64')},
    });
    await page.setViewportSize({width: 1440, height: 900});
    await page.goto(`/${owner}/${repo}/wiki`);
    const paragraph = await page.locator('.wiki-content-main p').first().boundingBox();
    expect(paragraph!.width).toBeLessThanOrEqual(768);
  });

  test('issues: a row\'s "opened … by …" line wraps as words, never splitting one', async ({page, request}) => {
    // a milestone adds a third fact to the row, which is what squeezed the sentence
    const milestone = await (await request.post(`/v1/repos/${owner}/${repo}/milestones`, {headers: apiHeaders(), data: {title: 'v1.2'}})).json();
    await request.post(`/v1/repos/${owner}/${repo}/issues`, {headers: apiHeaders(), data: {title: 'Add a --json flag', milestone: milestone.id}});
    await page.setViewportSize({width: 360, height: 800});
    await page.goto(`/${owner}/${repo}/issues`);
    const split = await page.evaluate(() => {
      const words: string[] = [];
      for (const body of document.querySelectorAll('#issue-list .item-body')) {
      const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT);
      for (let node = walker.nextNode(); node; node = walker.nextNode()) {
        for (const match of node.textContent!.matchAll(/\S+/g)) {
          const range = document.createRange();
          range.setStart(node, match.index);
          range.setEnd(node, match.index + match[0].length);
          if (new Set([...range.getClientRects()].map((r) => Math.round(r.top))).size > 1) words.push(match[0]);
        }
      }
      }
      return words;
    });
    expect(split).toEqual([]);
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

  test('code home: at 360px a file name has the row, not a third of it', async ({page}) => {
    await page.setViewportSize({width: 360, height: 800});
    await page.goto(`/${owner}/${repo}`);
    const name = (await page.locator('#repo-files-table .repo-file-cell.name').first().boundingBox())!;
    const table = (await page.locator('#repo-files-table').boundingBox())!;
    expect(name.width).toBeGreaterThan(table.width / 2);
    expect(await overflow(page)).toBeLessThanOrEqual(0);
  });

  test('migrate: every source shows a mark, none an icon-not-found string', async ({page}) => {
    await page.goto('/user/login?redirect_to=%2Frepo%2Fmigrate');
    await page.waitForURL('**/repo/migrate');
    const cards = page.locator('.migrate-entries > a');
    expect(await cards.count()).toBeGreaterThan(0);
    for (const card of await cards.all()) await expect(card.locator('svg').first()).toBeVisible();
    await expect(page.locator('.migrate-entries')).not.toContainText('hanzo-');
  });
});
