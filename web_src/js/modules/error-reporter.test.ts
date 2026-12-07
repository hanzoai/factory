import {reportForgeError, resetErrorReporterForTest} from './error-reporter.ts';

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  resetErrorReporterForTest();
});

test('reportForgeError sends scrubbed error events on factory.hanzo.ai and deduplicates', () => {
  const calls: Array<{url: string; body: string}> = [];
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    calls.push({url, body: String(init?.body ?? '')});
    return new Response('{}', {status: 200});
  }));
  const origLocation = window.location;
  Object.defineProperty(window, 'location', {
    configurable: true,
    value: {hostname: 'factory.hanzo.ai', origin: 'https://factory.hanzo.ai', pathname: '/hanzoai/factory/pulls'},
  });

  try {
    reportForgeError({
      eventType: 'error',
      name: 'TypeError',
      message: 'Failed for alice@example.com with Bearer secret_token_123456',
      stack: 'TypeError: boom\n    at fn (https://factory.hanzo.ai/assets/js/index.js:1:1)',
    });
    // Repeat within dedup window should not send a second POST
    reportForgeError({
      eventType: 'error',
      name: 'TypeError',
      message: 'Failed for alice@example.com with Bearer secret_token_123456',
    });

    expect(calls).toHaveLength(1);
    expect(calls[0]!.url).toContain('https://api.hanzo.ai/v1/event?ingest_key=pk-');
    const payload = JSON.parse(calls[0]!.body);
    const ev = payload.batch[0];
    expect(ev.type).toBe('error');
    expect(ev.product).toBe('factory');
    expect(ev.site).toBe('factory.hanzo.ai');
    expect(ev.path).toBe('/hanzoai/factory/pulls');
    expect(ev.error.type).toBe('TypeError');
    expect(ev.error.message).not.toContain('alice@example.com');
    expect(ev.error.message).not.toContain('secret_token_123456');
    expect(ev.error.handled).toBe(false);
  } finally {
    Object.defineProperty(window, 'location', {configurable: true, value: origLocation});
  }
});

test('reportForgeError is a no-op on non-Hanzo self-hosted domains', () => {
  const spy = vi.fn();
  vi.stubGlobal('fetch', spy);
  const origLocation = window.location;
  Object.defineProperty(window, 'location', {
    configurable: true,
    value: {hostname: 'git.selfhosted.example', origin: 'https://git.selfhosted.example', pathname: '/'},
  });
  try {
    reportForgeError({eventType: 'unhandledrejection', message: 'boom'});
    expect(spy).not.toHaveBeenCalled();
  } finally {
    Object.defineProperty(window, 'location', {configurable: true, value: origLocation});
  }
});
