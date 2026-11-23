// The design review's findings on the shared chrome: the empty state, the dashboard filter row, the overflow tab button and the
// phone footer. Each test failed before its fix.
import {test, expect} from '@playwright/test';
import {randomString} from './utils.ts';

test.describe('shared chrome after the design review', () => {
  const repo = `cr-${randomString(8)}`;

  // a repository of alice's, made through the form as a person makes one (the IAM stub signs alice in)
  test.beforeAll(async ({browser}, info) => {
    info.setTimeout(info.timeout * 4);
    const page = await browser.newPage({baseURL: info.project.use.baseURL});
    await page.goto('/user/login?redirect_to=%2Frepo%2Fcreate');
    await page.waitForURL('**/repo/create');
    await page.locator('input[name="repo_name"]').fill(repo);
    await page.locator('#auto-init').click();
    await page.getByRole('button', {name: 'Create Repository'}).click();
    await page.waitForURL(`**/alice/${repo}`);
    await page.close();
  });

  test('a repository search with no results shows the one empty state, not bare text', async ({page}) => {
    await page.goto(`/explore/repos?q=nothing-matches-${randomString(12)}`);
    await expect(page.locator('[role="main"] .empty-placeholder')).toContainText('No matching results found.');
  });

  test('the footer on a phone is no taller than one phone screen', async ({page}) => {
    await page.setViewportSize({width: 360, height: 800});
    await page.goto('/this-page-does-not-exist');
    const footer = await page.locator('.site-footer').boundingBox();
    expect(footer!.height).toBeLessThan(800);
  });

  test.describe('signed in', () => {
    test.beforeEach(async ({page}) => {
      await page.goto('/user/login?redirect_to=%2F');
      await page.waitForURL((url) => !url.pathname.startsWith('/user/login'));
    });

    test('the dashboard repository filter is not clipped at 360px', async ({page}) => {
      await page.setViewportSize({width: 360, height: 800});
      await page.goto('/');
      const row = page.locator('overflow-menu.repos-filter .overflow-menu-items');
      await expect(row).toBeVisible();
      const [box, first] = [await row.boundingBox(), await row.locator('.item').first().boundingBox()];
      expect(first!.x).toBeGreaterThanOrEqual(box!.x - 1);
    });

    test('the overflow button marks the current tab with an outline, not the primary fill', async ({page}) => {
      await page.setViewportSize({width: 360, height: 800});
      await page.goto(`/alice/${repo}/settings`);
      const button = page.locator('.overflow-menu-button.active');
      if (await button.count()) {
        const bg = await button.first().evaluate((e) => getComputedStyle(e).backgroundColor);
        const primary = await page.evaluate(() => {
          const probe = document.createElement('div');
          probe.style.background = 'var(--primary)';
          document.body.append(probe);
          const color = getComputedStyle(probe).backgroundColor;
          probe.remove();
          return color;
        });
        expect(bg).not.toBe(primary);
      }
      expect(await page.locator('.ui.secondary.pointing.menu .active.item, .overflow-menu-button.active').count()).toBeGreaterThan(0);
    });
  });
});
