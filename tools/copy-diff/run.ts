// node tools/copy-diff/run.ts <base-url> <head-url>
// Fetches the same pages from a server running main and a server running the branch (same data) and compares their strings.
import {readFileSync} from 'node:fs';
import {argv, exit} from 'node:process';
import {diffStrings, extractStrings, structureProblems} from './copy-diff.ts';
import type {Allowlist} from './copy-diff.ts';
import {pages} from './pages.ts';

const [base, head] = argv.slice(2).map((url) => url.replace(/\/$/, ''));
if (!base || !head) {
  console.error('usage: node tools/copy-diff/run.ts <base-url> <head-url>');
  exit(2);
}
const allow = JSON.parse(readFileSync(new URL('allowlist.json', import.meta.url), 'utf8')) as Allowlist;

const fetchStrings = async (origin: string, path: string) => {
  const response = await fetch(origin + path, {redirect: 'follow', headers: {Accept: 'text/html'}});
  const html = await response.text();
  return {status: response.status, strings: extractStrings(html), html};
};

let failed = 0;
for (const path of pages) {
  const [a, b] = await Promise.all([fetchStrings(base, path), fetchStrings(head, path)]);
  const {removed, added} = diffStrings(a.strings, b.strings, allow, path);
  const problems = structureProblems(b.html, path);
  if (problems.length) failed++;
  const status = a.status === b.status ? String(b.status) : `${a.status} -> ${b.status}`;
  if (a.status !== b.status || removed.length || added.length) failed++;
  console.log(`${removed.length || added.length || problems.length || a.status !== b.status ? 'DIFF' : 'same'}  ${status}  ${path}`);
  for (const s of removed) console.log(`  - ${JSON.stringify(s)}`);
  for (const s of added) console.log(`  + ${JSON.stringify(s)}`);
  for (const s of problems) console.log(`  ! ${s}`);
}
console.log(failed ? `\n${failed} of ${pages.length} pages differ` : `\nall ${pages.length} pages carry the same strings`);
exit(failed ? 1 : 0);
