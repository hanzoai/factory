// What the redesign promised on every screen: nothing scrolls sideways on a phone, no link or button is smaller than
// 24px, and the landing reads its colours from the theme tokens (so every theme, light included, restyles it).
import {test, expect} from '@playwright/test';
import type {Page} from '@playwright/test';
import {randomString} from './utils.ts';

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

  // An organization and a repository made as a person makes them: signed in through IAM (the stub signs alice in), through the forms.
  test.beforeAll(async ({browser}, info) => {
    info.setTimeout(info.timeout * 4); // an organization and a repository are each written before the page answers
    const page = await browser.newPage({baseURL: info.project.use.baseURL});
    await page.goto('/user/login?redirect_to=%2Forg%2Fcreate');
    await page.waitForURL('**/org/create');
    await page.locator('input[name="org_name"]').fill(org);
    await page.getByRole('button', {name: 'Create Organization'}).click();
    await page.waitForURL(`**/org/${org}/dashboard`);
    await page.goto('/repo/create');
    await page.locator('input[name="repo_name"]').fill(repo);
    await page.locator('#auto-init').click();
    await page.getByRole('button', {name: 'Create Repository'}).click();
    await page.waitForURL(`**/alice/${repo}`);
    await page.close();
    pages = [
      '/', '/explore/repos', '/explore/repos?only_show_relevant=true', '/explore/repos?sort=recentupdate', '/explore/repos?topic=1',
      '/explore/organizations', '/explore/users', `/${org}`, '/alice', `/alice/${repo}`,
    ];
  });

  test('bug 1: nothing scrolls sideways at 320, 360 and 390px', async ({page}, info) => {
    info.setTimeout(info.timeout * 6); // thirty page loads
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

  test('on a phone the explore search field takes the whole row', async ({page}) => {
    await page.setViewportSize({width: 360, height: 800});
    for (const path of ['/explore/repos', '/explore/users', '/explore/organizations']) {
      await page.goto(path);
      const field = await page.locator('.hanzo-explore-head .ui.action.input').boundingBox();
      expect(field!.width, `${path}: the search field is ${Math.round(field!.width)}px wide`).toBeGreaterThan(300);
    }
  });

  test('the h1, the lede and the primary button are in the first screen on a phone and a laptop', async ({page}) => {
    for (const [width, height] of [[360, 800], [1440, 800]]) {
      await page.setViewportSize({width, height});
      await page.goto('/');
      for (const sel of ['h1', '.hanzo-hero-lede', '.hanzo-hero-actions .ui.primary.button']) {
        const box = await page.locator(sel).first().boundingBox();
        expect(box!.y + box!.height, `${sel} at ${width}px ends at ${Math.round(box!.y + box!.height)}px`).toBeLessThanOrEqual(height);
      }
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
