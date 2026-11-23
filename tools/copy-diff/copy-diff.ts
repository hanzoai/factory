// The copy lock, as a test: every visible or spoken string on a page is the same before and after the redesign.
// Strings are the page's text plus the alt, aria-label, title and placeholder attributes (and tooltip text).
// Order and grouping may change; the set of distinct strings may not, except what allowlist.json names.
import {Window} from 'happy-dom';

const attributes = ['alt', 'aria-label', 'title', 'placeholder', 'data-tooltip-content'];
// elements whose text is code or a clock, not copy
const skipped = new Set(['SCRIPT', 'STYLE', 'TEMPLATE', 'RELATIVE-TIME', 'SVG', 'PRE', 'CODE']);

const clean = (text: string) => text.replace(/\s+/g, ' ').trim();

// The landing's live regions print only what Forge reads at render time (routers/web/home.go): names, counts, languages and
// existing locale strings. They hold no copy of their own, which web_src/js/live-activity-templates.test.ts proves, so the
// copy lock does not read them; their figures change with the data, not with the wording.
const dataOnly = ['hanzo-live', 'hanzo-facts'];

export function extractStrings(html: string): Set<string> {
  const window = new Window();
  const doc = new window.DOMParser().parseFromString(html, 'text/html');
  const strings = new Set<string>();
  const add = (text: string | null | undefined) => {
    const value = clean(text ?? '');
    if (value) strings.add(value);
  };
  const walk = (node: any) => {
    if (node.nodeType === 3) return add(node.textContent);
    if (node.nodeType !== 1 || skipped.has(node.tagName.toUpperCase())) return;
    if (dataOnly.some((c) => node.classList?.contains(c))) return;
    for (const name of attributes) add(node.getAttribute(name));
    for (const child of node.childNodes) walk(child);
  };
  walk(doc.documentElement);
  window.close();
  return strings;
}

// An allowlist entry names the string, the pages it applies to (a page path or a path prefix) and why.
type Entry = {text: string, pages: string[], reason: string};
export type Allowlist = {removed: Entry[], added: Entry[]};

const allowed = (entries: Entry[], text: string, page: string) => {
  return entries.some((e) => e.text === text && e.pages.some((p) => page === p || (p !== '/' && page.startsWith(p))));
};

export function diffStrings(base: Set<string>, head: Set<string>, allow: Allowlist, page: string) {
  const removed = [...base].filter((s) => !head.has(s) && !allowed(allow.removed, s, page));
  const added = [...head].filter((s) => !base.has(s) && !allowed(allow.added, s, page));
  return {removed, added};
}

// Structure checks on the branch's HTML, one per fixed defect (the bug list in the redesign brief). Returns what is wrong.
const retired = /\b(portal-|oss-|contrib-|multi-git-|platform-chip|source-tag|hanzo-footer-)/;

export function structureProblems(html: string, page: string): string[] {
  const window = new Window();
  const doc = new window.DOMParser().parseFromString(html, 'text/html');
  const problems: string[] = [];
  const isLanding = page === '/';
  const isExplore = page.startsWith('/explore/');
  const isPage = !page.startsWith('/this-page') && !page.startsWith('/swagger');

  if (isPage && doc.querySelectorAll('link[rel="canonical"]').length !== 1) problems.push('needs exactly one canonical link');
  if (isPage && !doc.querySelector('meta[name="twitter:card"]')) problems.push('needs a twitter card');
  const ogImage = doc.querySelector('meta[property="og:image"]')?.getAttribute('content') ?? '';
  if (isLanding || isExplore) {
    if (!/^https?:\/\//.test(ogImage)) problems.push(`og:image must be absolute, got "${ogImage}"`);
  }
  if (isLanding || isExplore) {
    const h1s = doc.querySelectorAll('h1');
    if (h1s.length !== 1) problems.push(`needs exactly one h1, has ${h1s.length}`);
    let level = 0;
    for (const h of doc.querySelectorAll('h1, h2, h3, h4, h5, h6')) {
      const n = Number(h.tagName[1]);
      if (level && n > level + 1) problems.push(`heading level jumps from h${level} to h${n}: "${clean(h.textContent ?? '')}"`);
      level = n;
    }
  }
  if (isLanding) {
    if (doc.querySelectorAll('style').length) problems.push('the landing must hold no inline <style>');
    if (doc.querySelector('[style]')) problems.push('the landing must hold no inline style attribute');
    if ([...doc.querySelectorAll('script:not([src])')].some((s: any) => !s.getAttribute('nonce'))) problems.push('an inline <script> has no nonce');
    const search = doc.querySelector('form[role="search"] input[name="q"]');
    if (!search || !(search.getAttribute('aria-label') || '').trim()) problems.push('the landing search needs a search landmark and an accessible name');
    if (retired.test(doc.documentElement.outerHTML)) problems.push('a retired class (portal-, oss-, contrib-, multi-git-, platform-chip, source-tag, hanzo-footer-) is still used');
    if (doc.querySelectorAll('.hanzo-stat:not(a *)').length && /\b(412|391|618|803|287|314)\b/.test(doc.body.textContent ?? '')) problems.push('a typed-in count is on the page');
    if (doc.querySelector('.site-footer [class*="pulse"], .site-footer [class*="status-dot"]')) problems.push('the footer shows a status light with no data behind it');
  }
  if (isExplore) {
    const active = [...doc.querySelectorAll('.hanzo-tabs a.item.active')];
    if (active.length !== 1 || active[0].getAttribute('aria-current') !== 'page') problems.push(`exactly one explore tab must be active and current, found ${active.length}`);
    const [path, query = ''] = page.split('?');
    const wanted = path === '/explore/repos'
      ? (query.includes('topic=1') ? 'Topics' : query.includes('only_show_relevant=true') ? 'Recommended' : query.includes('sort=recentupdate') ? 'Trending' : 'Repositories')
      : ({'/explore/users': 'Users', '/explore/organizations': 'Organizations', '/explore/code': 'Code'} as Record<string, string>)[path];
    if (wanted && clean(active[0]?.textContent ?? '') !== wanted) problems.push(`active tab should be "${wanted}", is "${clean(active[0]?.textContent ?? '')}"`);
    if (wanted && clean(doc.querySelector('h1')?.textContent ?? '') !== wanted) problems.push(`h1 should be "${wanted}"`);
  }
  window.close();
  return problems;
}
