// Repository pages (family R) at phone width: each page's own controls fit the screen, and each page leads with its task.
import {test, expect} from '@playwright/test';
import type {Page} from '@playwright/test';
import {apiCreateBranch, apiCreateFile, apiCreateRepo, apiDeleteRepo, login, randomString} from './utils.ts';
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
});
