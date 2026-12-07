import {test, expect} from '@playwright/test';
import {assertNavbarAt} from './utils.ts';

const widths = [320, 390, 488, 768, 1024, 1440];

test('the landing wears the mark alone, and no pricing', async ({page}) => {
  await page.goto('/');
  await expect(page).toHaveTitle('Hanzo Factory');
  const logo = page.getByRole('link', {name: 'Hanzo Factory', exact: true});
  await expect(logo.locator('img[src$="/img/logo.svg"]')).toBeVisible();
  await expect(logo.locator('svg.wordmark')).toHaveCount(0);
  await expect(page.locator('#pricing')).toHaveCount(0);
  await expect(page.locator('a[href*="pricing"]')).toHaveCount(0);
  for (const width of widths) await assertNavbarAt(page, width);
});

test('inside the app, the mark alone, and a followed link closes the menu', async ({page}) => {
  await page.goto('/explore/organizations');
  await expect(page).toHaveTitle(/ - Hanzo Factory$/);
  const logo = page.getByRole('link', {name: 'Hanzo Factory', exact: true});
  await expect(logo.locator('img[src$="/img/logo.svg"]')).toBeVisible();
  await expect(logo.locator('svg.wordmark')).toHaveCount(0);
  for (const width of widths) await assertNavbarAt(page, width);

  await page.setViewportSize({width: 390, height: 900});
  await page.locator('#navbar-expand-toggle').click();
  await page.locator('#navbar .navbar-left').getByRole('link', {name: 'Explore'}).click();
  await page.waitForURL('**/explore/repos');
  await expect(page.locator('#navbar-expand-toggle')).toHaveAttribute('aria-expanded', 'false');
});
