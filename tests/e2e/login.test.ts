// The sign-in is Hanzo IAM's, typed on the forge's own page. IAM is the stub in
// tests/e2e/iam.ts, which records every call the page and the forge make to it, so
// these tests state what was asked of IAM as well as where the browser ended up.
import {createHash, generateKeyPairSync, randomBytes} from 'node:crypto';
import {mkdirSync} from 'node:fs';
import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import type {Page} from '@playwright/test';
import {assertNavbarAt} from './utils.ts';

const iam = env.GIT_TEST_E2E_IAM_URL;
const shots = 'tests/e2e-output/login';
const alice = {email: 'alice@hanzo.ai', password: 'correct horse battery'};

type Call = {method: string, path: string, query: Record<string, string>, body: Record<string, any>};

async function calls(): Promise<Call[]> {
  return (await fetch(`${iam}/test/calls`)).json(); // eslint-disable-line no-restricted-globals
}

async function stub(path: string, body: unknown = {}) {
  await fetch(`${iam}${path}`, {method: 'POST', body: JSON.stringify(body)}); // eslint-disable-line no-restricted-globals
}

/** Who the forge session belongs to: the account settings answer only a signed-in person. */
async function signedIn(page: Page): Promise<string> {
  await page.goto('/user/settings');
  if (!new URL(page.url()).pathname.startsWith('/user/settings')) return '';
  return page.locator('#username').inputValue();
}

/** Every state is kept at the two widths the page is drawn for. */
async function shoot(page: Page, name: string) {
  mkdirSync(shots, {recursive: true});
  for (const [width, height] of [[1440, 900], [390, 844]]) {
    await page.setViewportSize({width, height});
    await page.screenshot({path: `${shots}/${name}-${width}.png`, fullPage: true});
  }
  await page.setViewportSize({width: 1440, height: 900});
}

test.describe.configure({mode: 'serial'});

test.beforeEach(async ({page}) => {
  await stub('/test/reset');
  await stub('/test/offers', {password: true, code: false, webauthn: false});
  await page.setViewportSize({width: 1440, height: 900});
});

test('the page is the sign-in: IAM methods, embedded, no forge credential form', async ({page}) => {
  await page.goto('/user/login?redirect_to=%2Fexplore%2Frepos');
  await expect(page.getByRole('heading', {name: 'Welcome back'})).toBeVisible();
  await expect(page.getByLabel('Email', {exact: true})).toBeFocused();
  await expect(page.getByRole('button', {name: 'Continue', exact: true})).toBeVisible();
  const providers = page.locator('.login-provider');
  await expect(providers).toHaveText(['Continue with Google', 'Continue with GitHub']);
  await expect(page.getByRole('button', {name: 'Sign in with a passkey'})).toHaveCount(0);
  await expect(page.getByLabel('Password', {exact: true})).toBeHidden();
  await expect(page.locator('input[name="password"], input[name="user_name"]')).toHaveCount(0);

  // A returning person is looked for once, with nothing typed; there is no IAM session yet.
  await expect.poll(async () => (await calls()).filter((c) => c.path === '/v1/iam/login').length).toBe(1);
  const resume = (await calls()).find((c) => c.path === '/v1/iam/login')!;
  expect(resume.body.username).toBeUndefined();
  expect(resume.body.password).toBeUndefined();
  await shoot(page, '1-email');
});

test('a wrong password says so in the page own words', async ({page}) => {
  await page.goto('/user/login?redirect_to=%2Fexplore%2Frepos');
  await page.getByLabel('Email', {exact: true}).fill(alice.email);
  await page.getByRole('button', {name: 'Continue', exact: true}).click();
  await expect(page.getByLabel('Password', {exact: true})).toBeFocused();
  await expect(page.locator('[data-address]')).toHaveText(alice.email);
  await shoot(page, '2-password');

  await page.getByLabel('Password', {exact: true}).fill('not the password');
  await page.getByRole('button', {name: 'Continue', exact: true}).click();
  await expect(page.getByRole('alert')).toHaveText('That email and password don\'t match.');
  await expect(page.getByText('the username or password is incorrect')).toHaveCount(0);
  await expect(page.getByLabel('Password', {exact: true})).toHaveAttribute('aria-invalid', 'true');
  await expect(page.getByRole('link', {name: /Continue on localhost/})).toBeVisible();
  expect(page.url()).toContain('/user/login');
  await shoot(page, '3-wrong-password');
});

test('the right password lands where the sign-in was going, through the forge callback', async ({page}) => {
  await page.goto('/user/login?redirect_to=%2Fexplore%2Frepos');
  await page.getByLabel('Email', {exact: true}).fill(alice.email);
  await page.getByRole('button', {name: 'Continue', exact: true}).click();
  await page.getByLabel('Password', {exact: true}).fill(alice.password);
  await page.getByRole('button', {name: 'Continue', exact: true}).click();
  await page.waitForURL('**/explore/repos');
  await shoot(page, '4-signed-in');
  expect(await signedIn(page)).toBe('alice');

  // IAM minted a code for the forge's client and callback, bound to an S256
  // challenge; the forge redeemed it with its secret and the matching verifier.
  const all = await calls();
  const login = all.find((c) => c.path === '/v1/iam/login' && c.body.password)!;
  expect(login.query.clientId).toBe('hanzo-git');
  expect(login.query.redirectUri).toMatch(/\/user\/oauth2\/hanzo\/callback$/);
  expect(login.query.code_challenge_method).toBe('S256');
  expect(login.query.state).toBeTruthy();
  expect(login.body).toMatchObject({username: alice.email, organization: 'hanzo', application: 'hanzo-git', type: 'code'});
  const token = all.find((c) => c.path === '/v1/iam/oauth/token')!;
  expect(token.body.client_secret).toBe('e2e-secret');
  expect(createHash('sha256').update(token.body.code_verifier).digest('base64url')).toBe(login.query.code_challenge);
  expect(JSON.stringify(token)).not.toContain(alice.password);
});

test('a session IAM already holds signs back in with nothing typed, except after a sign-out', async ({page, context}) => {
  await page.goto('/user/login');
  await page.getByLabel('Email', {exact: true}).fill(alice.email);
  await page.getByRole('button', {name: 'Continue', exact: true}).click();
  await page.getByLabel('Password', {exact: true}).fill(alice.password);
  await page.getByRole('button', {name: 'Continue', exact: true}).click();
  await page.waitForURL((u) => !u.pathname.startsWith('/user/login'));

  // Signing out of the forge lands on the sign-in, which does not spend IAM's session.
  await page.goto('/user/logout');
  await page.waitForURL('**/user/login?from=logout');
  await expect(page.getByLabel('Email', {exact: true})).toBeVisible();
  const before = (await calls()).filter((c) => c.path === '/v1/iam/login').length;
  await page.waitForTimeout(500);
  expect((await calls()).filter((c) => c.path === '/v1/iam/login').length).toBe(before);
  await shoot(page, '5-signed-out');

  // A new tab, the forge session gone, IAM's still here: straight through.
  const tab = await context.newPage();
  await tab.goto('/user/login?redirect_to=%2Fexplore%2Fusers');
  await tab.waitForURL('**/explore/users');
  expect(await signedIn(tab)).toBe('alice');
});

test('a code instead of a password, when IAM sends codes', async ({page}) => {
  await stub('/test/offers', {code: true});
  await page.goto('/user/login?redirect_to=%2Fexplore%2Forganizations');
  await page.getByLabel('Email', {exact: true}).fill(alice.email);
  await page.getByRole('button', {name: 'Continue', exact: true}).click();
  await expect(page.getByLabel('Verification code')).toBeFocused();
  await expect(page.locator('[data-sent]')).toHaveText(`Enter the code sent to ${alice.email}`);
  expect((await calls()).some((c) => c.path === '/v1/iam/verification-codes' && c.body.dest === alice.email)).toBe(true);
  await shoot(page, '6-code');

  await page.getByLabel('Verification code').fill('000000');
  await page.getByRole('button', {name: 'Verify'}).click();
  await expect(page.getByRole('alert')).toHaveText('That code is wrong or has expired.');
  await shoot(page, '7-wrong-code');

  await page.getByLabel('Verification code').fill('424242');
  await page.getByRole('button', {name: 'Verify'}).click();
  await page.waitForURL('**/explore/organizations');
});

test('a provider goes through IAM authorize and back', async ({page}) => {
  await page.goto('/user/login?redirect_to=%2Fexplore%2Frepos');
  await page.getByRole('link', {name: 'Continue with GitHub'}).click();
  await page.waitForURL('**/explore/repos');
  const authorize = (await calls()).find((c) => c.path === '/v1/iam/oauth/authorize')!;
  expect(authorize.query).toMatchObject({provider: 'provider-github', client_id: 'hanzo-git', response_type: 'code', code_challenge_method: 'S256'});
});

test('a passkey is offered only when IAM offers one, and signs in when it is', async ({page, browserName}) => {
  test.skip(browserName !== 'chromium', 'the virtual authenticator is a Chromium protocol');
  await stub('/test/offers', {webauthn: true});
  await page.goto('/user/login?redirect_to=%2Fexplore%2Frepos');
  const passkey = page.getByRole('button', {name: 'Sign in with a passkey'});
  await expect(passkey).toBeVisible();
  await shoot(page, '8-passkey');

  // A device holding alice's passkey for this site.
  const cdp = await page.context().newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  const {authenticatorId} = await cdp.send('WebAuthn.addVirtualAuthenticator', {options: {
    protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true,
    isUserVerified: true, automaticPresenceSimulation: true,
  }});
  const id = randomBytes(16);
  const key = generateKeyPairSync('ec', {namedCurve: 'prime256v1'}).privateKey.export({format: 'der', type: 'pkcs8'});
  await cdp.send('WebAuthn.addCredential', {authenticatorId, credential: {
    credentialId: id.toString('base64'), isResidentCredential: true, rpId: 'localhost',
    privateKey: key.toString('base64'), userHandle: Buffer.from('iam-alice').toString('base64'), signCount: 0,
  }});
  await stub('/test/passkey', {id: id.toString('base64url')});

  await passkey.click();
  await expect(page.getByRole('alert')).toHaveText('Enter your email, then use your passkey.');
  await page.getByLabel('Email', {exact: true}).fill(alice.email);
  await passkey.click();
  await page.waitForURL('**/explore/repos');
  const finish = (await calls()).find((c) => c.path === '/v1/iam/webauthn/signin/finish')!;
  expect(finish.query).toMatchObject({responseType: 'code', clientId: 'hanzo-git', challengeMethod: 'S256'});
});

test('a failed sign-in comes back to the page with the reason, and the light theme draws it', async ({page, context}) => {
  await context.addCookies([{name: 'hanzo_git_theme', value: 'hanzo-light', url: env.GIT_TEST_E2E_URL}]);
  await page.goto('/user/oauth2/hanzo/callback?code=x&state=not-this-session');
  await page.waitForURL('**/user/login');
  await expect(page.getByRole('alert')).toHaveText('That sign-in expired. Sign in again.');
  await page.waitForTimeout(300);
  expect((await calls()).filter((c) => c.path === '/v1/iam/login')).toHaveLength(0);
  await shoot(page, '9-expired-light');
});

// Here rather than in navbar.test.ts: a sign-in goes through the one IAM stub, whose
// recorded calls the tests above count, so it runs in this file's serial order.
test('signed in, the bar wears the mark alone and its menu covers nothing', async ({page}) => {
  await page.goto('/user/login?redirect_to=%2Fexplore%2Frepos');
  await page.getByLabel('Email', {exact: true}).fill(alice.email);
  await page.getByRole('button', {name: 'Continue', exact: true}).click();
  await page.getByLabel('Password', {exact: true}).fill(alice.password);
  await page.getByRole('button', {name: 'Continue', exact: true}).click();
  await page.waitForURL('**/explore/repos');

  const logo = page.getByRole('link', {name: 'Hanzo Forge', exact: true});
  await expect(logo.locator('img[src$="/img/logo.svg"]')).toBeVisible();
  await expect(page.locator('#navbar a[href*="pricing"]')).toHaveCount(0);
  for (const width of [320, 390, 488, 768, 1024, 1440]) await assertNavbarAt(page, width);

  // the account's own menu unfolds in place, in rows of the same stack
  await page.setViewportSize({width: 390, height: 900});
  await page.locator('#navbar-expand-toggle').click();
  await page.locator('#navbar .navbar-right > .ui.dropdown').last().click();
  const signOut = page.locator('#navbar').getByRole('menuitem', {name: 'Sign Out'});
  await expect(signOut).toBeVisible();
  expect((await signOut.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  const bar = (await page.locator('#navbar').boundingBox())!;
  expect(bar.y + bar.height).toBeLessThanOrEqual((await page.locator('.page-content').first().boundingBox())!.y + 0.5);
});
