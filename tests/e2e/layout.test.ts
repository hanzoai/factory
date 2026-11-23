// What the redesign promised on every screen: nothing scrolls sideways on a phone, no link or button is smaller than
// 24px, and the landing reads its colours from the theme tokens (so every theme, light included, restyles it).
import {test, expect} from '@playwright/test';
import type {Page} from '@playwright/test';
import {apiCreateOrg, apiCreateRepo, apiDeleteOrg, apiDeleteRepo, randomString} from './utils.ts';
import {env} from 'node:process';

const phones = [320, 360, 390];

/** Waits for the page script, which moves tabs that do not fit into the overflow menu. */
async function settled(page: Page) {
  await page.waitForLoadState('networkidle');
  await page.waitForFunction(() => document.querySelector('overflow-menu') === null || document.querySelector('.overflow-menu-popup, .overflow-menu-items') !== null);
}

test.describe('layout', () => {
  const org = `lay-org-${randomString(8)}`;
  const repo = `lay-repo-${randomString(8)}`;
  let pages: string[] = [];

  test.beforeAll(async ({request}) => {
    await apiCreateOrg(request, org);
    await apiCreateRepo(request, {name: repo});
    pages = [
      '/', '/explore/repos', '/explore/repos?only_show_relevant=true', '/explore/repos?sort=recentupdate', '/explore/repos?topic=1',
      '/explore/organizations', '/explore/users', `/${org}`, `/${env.GIT_TEST_E2E_USER}`, `/${env.GIT_TEST_E2E_USER}/${repo}`,
    ];
  });

  test.afterAll(async ({request}) => {
    await apiDeleteRepo(request, env.GIT_TEST_E2E_USER!, repo);
    await apiDeleteOrg(request, org);
  });

  test('bug 1: nothing scrolls sideways at 320, 360 and 390px', async ({page}) => {
    for (const width of phones) {
      await page.setViewportSize({width, height: 800});
      for (const path of pages) {
        await page.goto(path);
        await settled(page);
        const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
        expect(wide, `${path} at ${width}px is ${wide}px too wide`).toBeLessThanOrEqual(0);
      }
    }
  });

  test('bug 8: no link, button or field on the landing or the explore pages is under 24px', async ({page}) => {
    await page.setViewportSize({width: 1440, height: 900});
    for (const path of ['/', '/explore/repos', '/explore/users', '/explore/organizations']) {
      await page.goto(path);
      await settled(page);
      const small = await page.evaluate(() => [...document.querySelectorAll<HTMLElement>('a[href], button, input:not([type=hidden]), select, summary')]
        .filter((e) => e.offsetParent !== null && getComputedStyle(e).visibility !== 'hidden')
        .map((e) => ({e, r: e.getBoundingClientRect()}))
        .filter(({r}) => r.width > 0 && r.height > 0 && (r.height < 24 || r.width < 24))
        .map(({e, r}) => `${e.tagName}.${e.className} ${Math.round(r.width)}x${Math.round(r.height)} "${(e.textContent ?? '').trim().slice(0, 20)}"`));
      expect(small, `${path}: ${small.join('; ')}`).toEqual([]);
    }
  });

  test('bug 9: the landing and the footer take their colours from the theme tokens', async ({page}) => {
    await page.goto('/');
    // Swap the tokens as another theme would; whatever is hard-coded would stay as it was.
    await page.addStyleTag({content: ':root { --background: rgb(240, 241, 242); --card: rgb(250, 251, 252); --foreground: rgb(10, 11, 12); --muted-foreground: rgb(80, 81, 82); }'});
    // toHaveCSS retries, so the colour transitions finish before the check
    await expect(page.locator('.ui.card').first()).toHaveCSS('background-color', 'rgb(250, 251, 252)');
    await expect(page.locator('.site-footer')).toHaveCSS('background-color', 'rgb(250, 251, 252)');
    await expect(page.locator('.hanzo-hero-title')).toHaveCSS('color', 'rgb(10, 11, 12)');
    await expect(page.locator('.hanzo-hero-lede')).toHaveCSS('color', 'rgb(80, 81, 82)');
    await expect(page.locator('.site-footer-col a').first()).toHaveCSS('color', 'rgb(80, 81, 82)');
  });
});
