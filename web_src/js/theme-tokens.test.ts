import {readFileSync, readdirSync, statSync} from 'node:fs';
import {join} from 'node:path';
import {parse} from 'postcss';
import {describe, expect, test} from 'vitest';

const root = join(import.meta.dirname, '../..');

const walk = (dir: string, exts: string[]): string[] => readdirSync(dir).flatMap((name) => {
  const path = join(dir, name);
  if (statSync(path).isDirectory()) return walk(path, exts);
  return exts.some((ext) => path.endsWith(ext)) ? [path] : [];
});

const read = (path: string) => readFileSync(path, 'utf8');
const stylesheets = [...walk(join(root, 'web_src/css'), ['.css']), join(root, 'node_modules/@hanzo/design/tokens/radius.css')];
const templates = walk(join(root, 'templates'), ['.tmpl']);
const scripts = walk(join(root, 'web_src/js'), ['.ts', '.vue']).filter((file) => !file.endsWith('.test.ts'));

// A property is defined where a stylesheet, a template's inline style or a script sets it.
const definedProps = new Set(
  [...stylesheets, ...templates, ...scripts].flatMap((file) => [...read(file).matchAll(/(--[\w-]+)\s*:/g)].map((m) => m[1])),
);

describe('custom properties', () => {
  // bugs 6 and 8: `var(--fonts-mono)` on the landing and `var(--font-sans)` in chroma.css named properties that do not exist,
  // so the declaration was dropped without a sound.
  test('every var() in a template or stylesheet names a defined property', () => {
    const unknown = [...templates, ...stylesheets].flatMap((file) => {
      return [...read(file).matchAll(/var\((--[\w-]+)\s*\)/g)]
        .filter((m) => !definedProps.has(m[1]))
        .map((m) => `${file.slice(root.length + 1)}: ${m[1]}`);
    });
    expect(unknown).toEqual([]);
  });
});

describe('type ramp', () => {
  const baseRoot = parse(read(join(root, 'web_src/css/base.css')));
  const sizes = new Map<string, string>();
  baseRoot.walkDecls(/^--font-size-/, (decl) => sizes.set(decl.prop, decl.value));

  test('is the Hanzo ramp, in px', () => {
    const ramp = ['xs', 'sm', 'base', 'md', 'lg', 'xl', '2xl', '3xl', '4xl', '5xl'].map((name) => sizes.get(`--font-size-${name}`));
    expect(ramp).toEqual(['12px', '13px', '14px', '15px', '17px', '21px', '26px', '32px', '40px', '52px']);
  });

  test("Tailwind's named sizes read the ramp, so there is one ramp", () => {
    const config = read(join(root, 'tailwind.config.ts'));
    const named = [...config.matchAll(/'(?:xs|sm|base|md|lg|xl|[2-9]xl)': 'var\((--font-size-[\w-]+)\)'/g)].map((m) => m[1]);
    expect(named).toHaveLength(10);
    for (const prop of named) expect(sizes.has(prop)).toBe(true);
  });
});
