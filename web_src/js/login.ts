// The sign-in page (templates/user/auth/signin.tmpl): Hanzo IAM's methods, typed
// here. IAM checks the credential and answers with the one-time code for an
// attempt this server opened (POST /user/login); the browser takes the code to the
// callback, where the server redeems it. No password is sent anywhere but IAM.
//
// IAM's calls are made on this origin (/v1/iam/*, answered by the edge as on
// hanzo.ai), so IAM's session cookie is kept here: the session a returning person
// is recognised by, with nothing typed (`resume`). The wire is @hanzo/iam's
// browser client (credentialLogin, sendLoginCode, identify), spoken against this
// server's attempt instead of one the SDK would mint.
import '../css/login.css';
import {GET, POST} from './modules/fetch.ts';
import {decodeURLEncodedBase64, encodeURLEncodedBase64} from './utils.ts';

type Config = {
  begin: string,
  fallback: string,
  to: string,
  client: string,
  organization: string,
  redirect: string,
  scope: string,
  password: boolean,
  code: boolean,
  passkey: boolean,
  resume: boolean,
  text: Record<string, string>,
};

type Attempt = {state: string, challenge: string, nonce: string};

type Step = 'email' | 'password' | 'code';

/** What IAM answered, in its envelope: `data` is the code, or a directive. */
type Answer = {status?: string, msg?: string, data?: unknown};

/** A refusal IAM gave, kept apart from a call that never arrived. */
class Refused extends Error {}

const config: Config = JSON.parse(document.querySelector('#login-config')!.textContent!);
const form = document.querySelector<HTMLFormElement>('#login-form')!;
const email = form.querySelector<HTMLInputElement>('#login-email')!;
const password = form.querySelector<HTMLInputElement>('#login-password')!;
const code = form.querySelector<HTMLInputElement>('#login-code')!;
const submit = form.querySelector<HTMLButtonElement>('[data-submit]')!;
const wrong = form.querySelector<HTMLElement>('#login-error')!;
const status = form.querySelector<HTMLElement>('[data-status]')!;
const passkey = form.querySelector<HTMLButtonElement>('[data-passkey]');
const fallback = document.querySelector<HTMLElement>('[data-fallback]');
const asked = 'hanzo.login.asked';

let step: Step = 'email';

/** Show the parts of the page a step has, and put the cursor where it types. */
function show(next: Step) {
  step = next;
  for (const el of document.querySelectorAll<HTMLElement>('[data-step]')) {
    el.hidden = !el.dataset.step!.split(' ').includes(next) || (el === passkey && !canPasskey());
  }
  document.querySelector<HTMLElement>('[data-address]')!.textContent = email.value.trim();
  document.querySelector<HTMLElement>('[data-sent]')!.textContent = `${config.text.code_sent} ${email.value.trim()}`;
  submit.textContent = config.text[next === 'code' ? 'verify' : 'continue'];
  say('');
  ({email, password, code})[next].focus();
}

/** Say what went wrong, by the field it concerns, or clear it. */
function say(message: string, field?: HTMLInputElement) {
  wrong.textContent = message;
  status.textContent = '';
  for (const input of [email, password, code]) input.removeAttribute('aria-invalid');
  if (field) {
    field.setAttribute('aria-invalid', 'true');
    field.focus();
  }
  if (message && fallback) fallback.hidden = false;
}

function busy(on: boolean) {
  form.setAttribute('aria-busy', String(on));
  submit.disabled = on;
  submit.textContent = on ? config.text.busy : config.text[step === 'code' ? 'verify' : 'continue'];
  if (passkey) passkey.disabled = on;
}

/** The issuer's own page, with the address filled in, for what cannot be done here. */
function issuer() {
  const q = new URLSearchParams({login_hint: email.value.trim()});
  if (config.to) q.set('redirect_to', config.to);
  window.location.assign(`${config.fallback}?${q}`);
}

/** An attempt from this server: the state and challenge IAM binds the code to. */
async function begin(): Promise<Attempt> {
  const res = await POST(config.begin, {data: new URLSearchParams({redirect_to: config.to})});
  if (!res.ok) throw new Error('begin');
  return res.json();
}

/** IAM's answer: the callback to go on to, or why not. */
async function answer(res: Response, attempt: Attempt): Promise<string> {
  const body: Answer = await res.json().catch(() => ({}));
  if (!res.ok || body.status === 'error') throw new Refused(body.msg ?? '');
  const code = body.data;
  // A second factor is held on the issuer's own page.
  if (code === 'NextMfa' || code === 'RequiredMfa') {
    issuer();
    return new Promise(() => {});
  }
  if (code === 'SignupRequired') throw new Refused('SignupRequired');
  if (typeof code !== 'string' || !code) throw new Error('no code');
  const q = new URLSearchParams({code, state: attempt.state});
  return `${config.redirect}${config.redirect.includes('?') ? '&' : '?'}${q}`;
}

/** POST /v1/iam/login for a code bound to attempt (@hanzo/iam credentialLogin). */
async function login(attempt: Attempt, fields: Record<string, string>): Promise<string> {
  const q = new URLSearchParams({
    clientId: config.client,
    responseType: 'code',
    redirectUri: config.redirect,
    scope: config.scope,
    state: attempt.state,
    nonce: attempt.nonce,
    type: 'code',
    code_challenge: attempt.challenge,
    code_challenge_method: 'S256',
  });
  const res = await POST(`/v1/iam/login?${q}`, {
    headers: {Accept: 'application/json'},
    data: {type: 'code', application: config.client, organization: config.organization, autoSignin: true, ...fields},
  });
  return answer(res, attempt);
}

/** Run one sign-in call, saying a refusal in this page's words, and leave on success. */
async function run(call: () => Promise<string | void>, refusal: string, field?: HTMLInputElement) {
  busy(true);
  try {
    const next = await call();
    if (next) {
      window.location.assign(next);
      return;
    }
  } catch (err) {
    if (!(err instanceof Refused)) say(config.text['error.unavailable']);
    else if (err.message === 'SignupRequired') say(config.text['error.no_account'], email);
    else if (/too many/i.test(err.message)) say(config.text['error.locked'], field);
    else say(refusal, field);
  }
  busy(false);
}

/**
 * Whether an account holds the address, and whether it has a password; null when
 * IAM does not say, and 'absent' when IAM does not answer on this origin at all —
 * then nothing typed here may be sent, and the issuer's own page asks instead.
 */
async function identify(address: string): Promise<{account: boolean, password: boolean} | null | 'absent'> {
  try {
    const res = await POST('/v1/iam/auth/identifier', {
      headers: {Accept: 'application/json'},
      data: {clientId: config.client, identifier: address},
    });
    const body: Answer = await res.json().catch(() => ({}));
    if (body.status === undefined) return 'absent';
    if (!res.ok || body.status !== 'ok') return null;
    const data = body.data as {account?: boolean, password?: boolean};
    return {account: data.account === true, password: data.password === true};
  } catch {
    return 'absent';
  }
}

/** A one-time code to the address (@hanzo/iam sendLoginCode). */
async function mail(address: string) {
  const res = await POST('/v1/iam/verification-codes', {
    headers: {Accept: 'application/json'},
    data: new URLSearchParams({applicationId: `admin/${config.client}`, dest: address, type: 'email'}),
  });
  const body: Answer = await res.json().catch(() => ({}));
  if (!res.ok || body.status === 'error') throw new Refused(body.msg ?? '');
}

async function next() {
  const address = email.value.trim();
  if (!address.includes('@')) return say(config.text['error.email'], email);
  busy(true);
  const who = await identify(address);
  busy(false);
  if (who === 'absent') return issuer();
  if (who && !who.account) return say(config.text['error.no_account'], email);
  if (config.password && (who ? who.password : !config.code)) return show('password');
  if (config.code) return run(async () => {
    await mail(address);
    show('code');
  }, config.text['error.send']);
  issuer();
}

function finish() {
  const address = email.value.trim();
  if (step === 'password') {
    if (!password.value) return say(config.text['error.password'], password);
    return run(async () => login(await begin(), {username: address, password: password.value, signinMethod: 'Password'}),
      config.text['error.wrong'], password);
  }
  if (!code.value.trim()) return say(config.text['error.code'], code);
  return run(async () => login(await begin(), {username: address, email: address, code: code.value.trim(), signinMethod: 'Verification code'}),
    config.text['error.bad_code'], code);
}

/** The session this browser already holds at IAM, spent with nothing typed. */
async function resume() {
  try {
    if (sessionStorage.getItem(asked)) return;
    sessionStorage.setItem(asked, '1');
  } catch {
    return; // a browser that keeps nothing cannot tell a first visit from a loop
  }
  try {
    window.location.replace(await login(await begin(), {}));
  } catch {
    // No session to spend: the form is the way in.
  }
}

function canPasskey(): boolean {
  return Boolean(config.passkey && window.PublicKeyCredential);
}

/** A passkey IAM holds for the address (IAM webauthn signin begin/finish). */
async function signInWithPasskey() {
  const address = email.value.trim();
  if (!address.includes('@')) return say(config.text['error.passkey_email'], email);
  busy(true);
  try {
    const attempt = await begin();
    const opts = await GET(`/v1/iam/webauthn/signin/begin?${new URLSearchParams({owner: config.organization, name: address})}`, {
      headers: {Accept: 'application/json'},
    });
    const options = await opts.json().catch(() => ({}));
    if (!opts.ok || options.status === 'error' || !options.publicKey) throw new Refused('no passkey');
    const publicKey = options.publicKey;
    publicKey.challenge = decodeURLEncodedBase64(publicKey.challenge);
    for (const c of publicKey.allowCredentials ?? []) c.id = decodeURLEncodedBase64(c.id);
    const credential = await navigator.credentials.get({publicKey}) as PublicKeyCredential | null;
    if (!credential) throw new DOMException('', 'NotAllowedError');
    const r = credential.response as AuthenticatorAssertionResponse;
    const bytes = (b: ArrayBuffer | null) => (b ? encodeURLEncodedBase64(new Uint8Array(b)) : '');
    const q = new URLSearchParams({
      responseType: 'code',
      clientId: config.client,
      redirectUri: config.redirect,
      scope: config.scope,
      state: attempt.state,
      nonce: attempt.nonce,
      codeChallenge: attempt.challenge,
      challengeMethod: 'S256',
    });
    const res = await POST(`/v1/iam/webauthn/signin/finish?${q}`, {
      headers: {Accept: 'application/json'},
      data: {
        id: credential.id,
        rawId: bytes(credential.rawId),
        type: credential.type,
        response: {
          clientDataJSON: bytes(r.clientDataJSON),
          authenticatorData: bytes(r.authenticatorData),
          signature: bytes(r.signature),
          userHandle: bytes(r.userHandle),
        },
      },
    });
    window.location.assign(await answer(res, attempt));
    return;
  } catch (err) {
    const name = err instanceof DOMException ? err.name : '';
    // A passkey for another site, or a browser that cannot ask for one here, is
    // asked for on the issuer's own page.
    if (name === 'SecurityError' || name === 'NotSupportedError') return issuer();
    if (name === 'NotAllowedError' || name === 'AbortError') say(config.text['error.passkey_cancelled']);
    else if (err instanceof Refused) say(config.text['error.no_passkey'], email);
    else say(config.text['error.unavailable']);
  }
  busy(false);
}

form.addEventListener('submit', (e) => {
  e.preventDefault();
  if (step === 'email') void next();
  else void finish();
});
document.querySelector('[data-back]')!.addEventListener('click', () => {
  password.value = '';
  code.value = '';
  show('email');
});
document.querySelector('[data-mail]')?.addEventListener('click', () => {
  void run(async () => {
    await mail(email.value.trim());
    show('code');
  }, config.text['error.send']);
});
document.querySelector('[data-resend]')?.addEventListener('click', () => {
  void run(async () => {
    await mail(email.value.trim());
    code.value = '';
    status.textContent = config.text.resent;
  }, config.text['error.send']);
});
passkey?.addEventListener('click', () => void signInWithPasskey());

if (passkey) passkey.hidden = !canPasskey();
if (wrong.textContent) {
  email.setAttribute('aria-invalid', 'true');
} else if (config.resume) {
  void resume();
}
