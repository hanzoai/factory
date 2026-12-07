// Lightweight, fail-soft error reporter for Hanzo Factory (factory.hanzo.ai / git.hanzo.ai).
// Sends scrubbed uncaught errors and unhandled promise rejections to Hanzo's central
// /v1/event collector without adding bundle bloat to the bootstrap IIFE chunk.

const COLLECTOR_URL = 'https://api.hanzo.ai/v1/event';
const HANZO_PUBLISHABLE_KEY = 'pk-CmfLA2K6kvsPflrS9DSkt06H_kSoQB_21sjedt6VJdc';
const MAX_EVENTS_PER_PAGE = 20;
const DEDUP_WINDOW_MS = 60_000;

const seen = new Map<string, number>();
let sentCount = 0;

function isHanzoHost(hostname: string): boolean {
  const h = hostname.trim().toLowerCase();
  return h === 'hanzo.ai' || h.endsWith('.hanzo.ai') || h === 'hanzo.app' || h.endsWith('.hanzo.app');
}

function scrub(text: string): string {
  return text
    .replace(/eyJ[\w-]{8,}\.[\w-]{8,}\.[\w-]*/g, '[redacted]')
    .replace(/\b(Bearer|Basic)\s+[\w.~+/=-]{8,}/gi, '$1 [redacted]')
    .replace(/\b(?:sk|pk|hk|rk|ghp|gho|ghs|github_pat)[-_]?[\w-]{12,}/g, '[redacted]')
    .replace(/\b[\w.+-]+@[\w-]+(?:\.[\w-]+)+\b/g, '[redacted]');
}

function getAnonId(): string {
  try {
    const key = 'hanzo:forge:anon';
    const existing = window.localStorage?.getItem(key);
    if (existing) return existing;
    const fresh = `forge_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 10)}`;
    window.localStorage?.setItem(key, fresh);
    return fresh;
  } catch {
    return `forge_${Date.now().toString(36)}`;
  }
}

export function resetErrorReporterForTest(): void {
  seen.clear();
  sentCount = 0;
}

export function reportForgeError(input: {
  eventType: string;
  name?: string;
  message: string;
  stack?: string;
}): void {
  try {
    if (typeof window === 'undefined' || typeof fetch !== 'function') return;
    const hostname = window.location?.hostname || '';
    if (!isHanzoHost(hostname)) return;
    if (sentCount >= MAX_EVENTS_PER_PAGE) return;

    const cleanMessage = scrub(String(input.message || 'Unknown error')).slice(0, 500);
    const cleanStack = input.stack ? scrub(String(input.stack)).slice(0, 4000) : '';
    const errType = (input.name || (input.eventType === 'unhandledrejection' ? 'UnhandledRejection' : 'Error')).slice(0, 80);

    const dedupKey = `${errType}|${cleanMessage.slice(0, 120)}`;
    const now = Date.now();
    if (now - (seen.get(dedupKey) ?? 0) < DEDUP_WINDOW_MS) return;
    seen.set(dedupKey, now);
    sentCount++;

    const path = scrub(window.location?.pathname || '/');
    const origin = window.location?.origin && window.location.origin !== 'null' ? window.location.origin : `https://${hostname}`;
    const release = (window.config as {appVer?: string} | undefined)?.appVer || 'factory';

    const body = JSON.stringify({
      batch: [
        {
          messageId: `factory-${now.toString(36)}-${Math.random().toString(36).slice(2, 8)}`,
          type: 'error',
          timestamp: new Date(now).toISOString(),
          distinctId: getAnonId(),
          product: 'factory',
          release,
          environment: 'production',
          site: hostname,
          url: `${origin}${path}`,
          path,
          level: 'error',
          library: '@hanzo/factory',
          libraryVersion: release,
          error: {
            type: errType,
            message: cleanMessage,
            ...(cleanStack ? {stack: cleanStack} : {}),
            handled: false,
          },
          properties: {
            source: 'factory',
            event_type: input.eventType,
          },
        },
      ],
    });

    void fetch(`${COLLECTOR_URL}?ingest_key=${encodeURIComponent(HANZO_PUBLISHABLE_KEY)}`, {
      method: 'POST',
      headers: {'Content-Type': 'text/plain'},
      body,
      keepalive: true,
    }).catch(() => {});
  } catch {
    // fail-soft: reporting must never interfere with page execution
  }
}
