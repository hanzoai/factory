import {readdirSync, readFileSync, statSync} from 'node:fs';
import {join} from 'node:path';

const walk = (dir: string): string[] => readdirSync(dir).flatMap((name) => {
  const path = join(dir, name);
  return statSync(path).isDirectory() ? walk(path) : path.endsWith('.css') ? [path] : [];
});

// Bug 12: `transition: all` animates layout properties and everything added later. Name the properties.
test('no stylesheet uses transition: all', () => {
  const offenders = walk('web_src/css').filter((file) => /transition(-property)?\s*:[^;]*\ball\b/.test(readFileSync(file, 'utf8')));
  expect(offenders).toEqual([]);
});
