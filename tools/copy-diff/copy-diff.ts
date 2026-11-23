// The copy lock, as a test: every visible or spoken string on a page is the same before and after the redesign.
// Strings are the page's text plus the alt, aria-label, title and placeholder attributes (and tooltip text).
// Order and grouping may change; the set of distinct strings may not, except what allowlist.json names.
import {Window} from 'happy-dom';

const attributes = ['alt', 'aria-label', 'title', 'placeholder', 'data-tooltip-content'];
// elements whose text is code or a clock, not copy
const skipped = new Set(['SCRIPT', 'STYLE', 'TEMPLATE', 'RELATIVE-TIME', 'SVG', 'PRE', 'CODE']);

const clean = (text: string) => text.replace(/\s+/g, ' ').trim();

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
