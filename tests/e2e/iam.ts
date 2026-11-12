// Hanzo IAM, answered on this machine, and the edge in front of the forge.
//
//   IAM_PORT    the issuer: discovery, keys, authorize, token. The forge dials it
//               server-side, as it dials hanzo.id.
//   EDGE_PORT   the address the browser uses (the forge's ROOT_URL); everything
//               on it is proxied to FORGE_PORT.
//
// Every IAM call is recorded (GET /test/calls on the issuer), so a test states
// what the forge asked IAM, not only that something answered. The checks IAM makes
// on a code are made here too: the exact redirect URI, the client and its secret,
// and the PKCE verifier against the challenge the code was minted for.
//
// Authorize signs alice in and comes straight back, as IAM does for a person who
// already holds a session there.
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

const alice = {sub: 'iam-alice', email: 'alice@hanzo.ai', name: 'Alice Example', username: 'alice'};

type Grant = {challenge: string, nonce: string, redirect: string};
type Call = {method: string, path: string, query: Record<string, string>, body: unknown};

const state = {
  codes: new Map<string, Grant>(),
  calls: [] as Call[],
};

const b64 = (b: Buffer) => b.toString('base64url');

function sign(claims: Record<string, unknown>): string {
  const head = b64(Buffer.from(JSON.stringify({alg: 'RS256', typ: 'JWT', kid: 'e2e'})));
  const body = b64(Buffer.from(JSON.stringify(claims)));
  const sig = createSign('RSA-SHA256').update(`${head}.${body}`).sign(privateKey);
  return `${head}.${body}.${b64(sig)}`;
}

function send(res: ServerResponse, status: number, body: unknown) {
  res.writeHead(status, {'Content-Type': 'application/json'});
  res.end(JSON.stringify(body));
}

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
    case 'GET /v1/iam/oauth/authorize': {
      record();
      const back = new URL(q.get('redirect_uri') ?? callback);
      back.searchParams.set('state', q.get('state') ?? '');
      if (q.get('client_id') === client && q.get('redirect_uri') === callback && q.get('code_challenge_method') === 'S256') {
        const code = b64(randomBytes(16));
        state.codes.set(code, {challenge: q.get('code_challenge') ?? '', nonce: q.get('nonce') ?? '', redirect: callback});
        back.searchParams.set('code', code);
      } else {
        back.searchParams.set('error', 'invalid_request');
      }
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
      const now = Math.floor(Date.now() / 1000);
      send(res, 200, {
        access_token: 'e2e-access', token_type: 'Bearer', expires_in: 3600,
        id_token: sign({iss: issuer, aud: [client], sub: alice.sub, email: alice.email, name: alice.name,
          preferred_username: alice.username, nonce: grant.nonce, iat: now, exp: now + 3600}),
      });
      return true;
    }
  }
  return false;
}

/** What a test drives the stub with, on the issuer only. */
function control(req: IncomingMessage, res: ServerResponse): boolean {
  const url = new URL(req.url!, issuer);
  switch (`${req.method} ${url.pathname}`) {
    case 'GET /test/calls':
      send(res, 200, state.calls);
      return true;
    case 'POST /test/reset':
      state.calls.length = 0;
      send(res, 200, {});
      return true;
  }
  return false;
}

createServer(async (req, res) => {
  if (!control(req, res) && !(await iam(req, res))) send(res, 404, {error: 'not found'});
}).listen(Number(env.IAM_PORT));

// The edge: the forge behind the origin the browser uses.
createServer((req, res) => {
  const upstream = request({host: '127.0.0.1', port: Number(env.FORGE_PORT), method: req.method, path: req.url, headers: req.headers}, (r) => {
    res.writeHead(r.statusCode!, r.headers);
    r.pipe(res);
  });
  upstream.on('error', () => send(res, 502, {error: 'forge unreachable'}));
  req.pipe(upstream);
}).listen(Number(env.EDGE_PORT));
