// Hanzo IAM, answered on this machine, and the edge in front of the forge.
//
//   IAM_PORT    the issuer: discovery, keys, methods, authorize, token. The forge
//               dials it server-side, as it dials hanzo.id.
//   EDGE_PORT   the address the browser uses (the forge's ROOT_URL). IAM's
//               credential paths are answered here, as universe's edge answers
//               them on git.hanzo.ai; everything else is proxied to FORGE_PORT.
//
// Every IAM call is recorded (GET /test/calls on the issuer), so a test states
// what the page asked IAM, not only that something answered. The checks IAM makes
// on a code are made here too: the exact redirect URI, the client and its secret,
// and the PKCE verifier against the challenge the code was minted for.
//
// Run: IAM_PORT=… EDGE_PORT=… FORGE_PORT=… node tests/e2e/iam.ts
import {createServer, request} from 'node:http';
import type {IncomingMessage, ServerResponse} from 'node:http';
import {createHash, createSign, generateKeyPairSync, randomBytes} from 'node:crypto';
import {env} from 'node:process';

const issuer = `http://localhost:${env.IAM_PORT}`;
const site = `http://localhost:${env.EDGE_PORT}`;
const client = 'hanzo-git';
const secret = 'e2e-secret';
const callback = `${site}/user/oauth2/hanzo/callback`;

const {privateKey, publicKey} = generateKeyPairSync('rsa', {modulusLength: 2048});

type Person = {sub: string, email: string, name: string, username: string, password: string};
const alice: Person = {sub: 'iam-alice', email: 'alice@hanzo.ai', name: 'Alice Example', username: 'alice', password: 'correct horse battery'};
const people = [alice];
const goodCode = '424242';

type Grant = {challenge: string, nonce: string, redirect: string, sub: string};
type Call = {method: string, path: string, query: Record<string, string>, body: unknown};

const state = {
  offers: {password: true, code: false, signup: false, webauthn: false, web3: false, oauth: [
    {name: 'provider-github', type: 'GitHub'},
    {name: 'provider-google', type: 'Google'},
  ]} as Record<string, unknown>,
  codes: new Map<string, Grant>(),
  sessions: new Map<string, string>(), // IAM session cookie → sub
  passkey: '', // the credential id IAM holds for alice, base64url
  challenge: '', // the last passkey challenge issued
  calls: [] as Call[],
};

const b64 = (b: Buffer) => b.toString('base64url');

function sign(claims: Record<string, unknown>): string {
  const head = b64(Buffer.from(JSON.stringify({alg: 'RS256', typ: 'JWT', kid: 'e2e'})));
  const body = b64(Buffer.from(JSON.stringify(claims)));
  const sig = createSign('RSA-SHA256').update(`${head}.${body}`).sign(privateKey);
  return `${head}.${body}.${b64(sig)}`;
}

function send(res: ServerResponse, status: number, body: unknown, headers: Record<string, string> = {}) {
  res.writeHead(status, {'Content-Type': 'application/json', ...headers});
  res.end(JSON.stringify(body));
}

const ok = (res: ServerResponse, data: unknown, headers?: Record<string, string>) => send(res, 200, {status: 'ok', msg: '', data}, headers);
const refuse = (res: ServerResponse, msg: string, code = '') => send(res, 400, {status: 'error', msg, code, data: null});

async function read(req: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const c of req) chunks.push(c as Buffer);
  return Buffer.concat(chunks).toString();
}

function parse(req: IncomingMessage, raw: string): Record<string, unknown> {
  if (!raw) return {};
  if ((req.headers['content-type'] ?? '').includes('json')) return JSON.parse(raw);
  return Object.fromEntries(new URLSearchParams(raw));
}

function cookie(req: IncomingMessage, name: string): string {
  for (const part of (req.headers.cookie ?? '').split(';')) {
    const [k, v] = part.trim().split('=');
    if (k === name) return v;
  }
  return '';
}

/** IAM minting the one-time code for a sign-in that passed, bound to what the page sent. */
function mint(q: URLSearchParams, sub: string, challenge: string): string | null {
  if (q.get('clientId') !== client || q.get('redirectUri') !== callback || !challenge) return null;
  const code = b64(randomBytes(16));
  state.codes.set(code, {challenge, nonce: q.get('nonce') ?? '', redirect: callback, sub});
  return code;
}

/** Sign the person in at IAM: the session cookie IAM keeps on the host that asked. */
function session(sub: string): Record<string, string> {
  const id = b64(randomBytes(16));
  state.sessions.set(id, sub);
  return {'Set-Cookie': `hanzo_session=${id}; Path=/; HttpOnly; SameSite=Lax`};
}

async function iam(req: IncomingMessage, res: ServerResponse): Promise<boolean> {
  const url = new URL(req.url!, issuer);
  const q = url.searchParams;
  const raw = req.method === 'POST' ? await read(req) : '';
  const body = parse(req, raw);
  const record = () => state.calls.push({method: req.method!, path: url.pathname, query: Object.fromEntries(q), body});

  switch (`${req.method} ${url.pathname}`) {
    case 'GET /.well-known/openid-configuration':
      send(res, 200, {
        issuer,
        authorization_endpoint: `${issuer}/v1/iam/oauth/authorize`,
        token_endpoint: `${issuer}/v1/iam/oauth/token`,
        jwks_uri: `${issuer}/v1/iam/.well-known/jwks`,
        code_challenge_methods_supported: ['S256'],
      });
      return true;
    case 'GET /v1/iam/.well-known/jwks':
      send(res, 200, {keys: [{...publicKey.export({format: 'jwk'}), kid: 'e2e', use: 'sig', alg: 'RS256'}]});
      return true;
    case 'GET /v1/iam/auth/methods':
      record();
      // IAM's answer may not be kept, so a test that changes it sees the page change.
      ok(res, state.offers, {'Cache-Control': 'no-store'});
      return true;
    case 'POST /v1/iam/auth/identifier': {
      record();
      if (!state.offers.signup) return refuse(res, 'the application does not look up addresses'), true;
      const who = people.find((p) => p.email === body.identifier);
      ok(res, {account: Boolean(who), password: Boolean(who)});
      return true;
    }
    case 'POST /v1/iam/verification-codes':
      record();
      ok(res, null);
      return true;
    case 'POST /v1/iam/login': {
      record();
      const challenge = q.get('code_challenge') ?? '';
      if (!body.username && !body.password && !body.code) {
        const sub = state.sessions.get(cookie(req, 'hanzo_session'));
        if (!sub) return refuse(res, 'please sign in first', 'LoginRequired'), true;
        const code = mint(q, sub, challenge);
        if (!code) return refuse(res, 'redirect_uri does not match'), true;
        ok(res, code);
        return true;
      }
      if (body.organization !== 'hanzo' || body.application !== client) return refuse(res, 'the application does not exist'), true;
      const who = people.find((p) => p.email === body.username || p.username === body.username);
      const good = who && (body.code ? body.code === goodCode : body.password === who.password);
      if (!good) return refuse(res, body.code ? 'the code is incorrect or has expired' : 'the username or password is incorrect'), true;
      const code = mint(q, who.sub, challenge);
      if (!code) return refuse(res, 'redirect_uri does not match'), true;
      ok(res, code, session(who.sub));
      return true;
    }
    case 'GET /v1/iam/webauthn/signin/begin': {
      record();
      if (!state.passkey || q.get('owner') !== 'hanzo' || q.get('name') !== alice.email) return refuse(res, 'no passkey is registered for this account'), true;
      state.challenge = b64(randomBytes(32));
      send(res, 200, {publicKey: {
        challenge: state.challenge,
        rpId: 'localhost',
        timeout: 60000,
        userVerification: 'preferred',
        allowCredentials: [{type: 'public-key', id: state.passkey}],
      }});
      return true;
    }
    case 'POST /v1/iam/webauthn/signin/finish': {
      record();
      const response = (body.response ?? {}) as Record<string, string>;
      const data = JSON.parse(Buffer.from(response.clientDataJSON ?? '', 'base64url').toString() || '{}');
      if (body.id !== state.passkey || data.type !== 'webauthn.get' || data.challenge !== state.challenge || data.origin !== site) {
        return refuse(res, 'no passkey is registered for this account'), true;
      }
      // IAM's passkey finish reads the authorize passthrough off its own query names.
      const pass = new URLSearchParams({clientId: q.get('clientId') ?? '', redirectUri: q.get('redirectUri') ?? '', nonce: q.get('nonce') ?? ''});
      const code = q.get('responseType') === 'code' && q.get('challengeMethod') === 'S256' ? mint(pass, alice.sub, q.get('codeChallenge') ?? '') : null;
      if (!code) return refuse(res, 'redirect_uri does not match'), true;
      ok(res, code);
      return true;
    }
    case 'GET /v1/iam/oauth/authorize': {
      record();
      // The provider's own page is not drawn here: a provider sign-in as alice
      // comes straight back, as GitHub does for a person already signed in there.
      const pass = new URLSearchParams({clientId: q.get('client_id') ?? '', redirectUri: q.get('redirect_uri') ?? '', nonce: q.get('nonce') ?? ''});
      const code = q.get('code_challenge_method') === 'S256' ? mint(pass, alice.sub, q.get('code_challenge') ?? '') : null;
      const back = new URL(q.get('redirect_uri') ?? callback);
      back.searchParams.set('state', q.get('state') ?? '');
      if (code) back.searchParams.set('code', code);
      else back.searchParams.set('error', 'invalid_request');
      res.writeHead(302, {Location: back.toString()});
      res.end();
      return true;
    }
    case 'POST /v1/iam/oauth/token': {
      record();
      const grant = state.codes.get(String(body.code));
      state.codes.delete(String(body.code));
      const verifier = createHash('sha256').update(String(body.code_verifier ?? '')).digest('base64url');
      if (!grant || body.grant_type !== 'authorization_code' || body.client_id !== client || body.client_secret !== secret ||
        body.redirect_uri !== grant.redirect || verifier !== grant.challenge) {
        send(res, 400, {error: 'invalid_grant'});
        return true;
      }
      const who = people.find((p) => p.sub === grant.sub)!;
      const now = Math.floor(Date.now() / 1000);
      send(res, 200, {
        access_token: 'e2e-access', token_type: 'Bearer', expires_in: 3600,
        id_token: sign({iss: issuer, aud: [client], sub: who.sub, email: who.email, name: who.name,
          preferred_username: who.username, nonce: grant.nonce, iat: now, exp: now + 3600}),
      });
      return true;
    }
  }
  return false;
}

/** What a test drives the stub with, on the issuer only. */
async function control(req: IncomingMessage, res: ServerResponse): Promise<boolean> {
  const url = new URL(req.url!, issuer);
  switch (`${req.method} ${url.pathname}`) {
    case 'GET /test/calls':
      send(res, 200, state.calls);
      return true;
    case 'POST /test/reset':
      state.calls.length = 0;
      state.sessions.clear();
      state.passkey = '';
      send(res, 200, {});
      return true;
    case 'POST /test/offers':
      state.offers = {...state.offers, ...JSON.parse(await read(req))};
      send(res, 200, state.offers);
      return true;
    case 'POST /test/passkey':
      state.passkey = JSON.parse(await read(req)).id;
      send(res, 200, {});
      return true;
  }
  return false;
}

createServer(async (req, res) => {
  if (!(await control(req, res)) && !(await iam(req, res))) send(res, 404, {error: 'not found'});
}).listen(Number(env.IAM_PORT));

// The edge: IAM's credential and lookup paths on the site's own origin, the forge for the rest.
const edgePaths = new Set([
  '/v1/iam/login',
  '/v1/iam/verification-codes',
  '/v1/iam/auth/identifier',
  '/v1/iam/webauthn/signin/begin',
  '/v1/iam/webauthn/signin/finish',
]);

createServer(async (req, res) => {
  if (edgePaths.has(new URL(req.url!, site).pathname)) {
    if (!(await iam(req, res))) send(res, 404, {error: 'not found'});
    return;
  }
  const upstream = request({host: '127.0.0.1', port: Number(env.FORGE_PORT), method: req.method, path: req.url, headers: req.headers}, (r) => {
    res.writeHead(r.statusCode!, r.headers);
    r.pipe(res);
  });
  upstream.on('error', () => send(res, 502, {error: 'forge unreachable'}));
  req.pipe(upstream);
}).listen(Number(env.EDGE_PORT));
