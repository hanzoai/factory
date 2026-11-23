import {readdirSync, readFileSync} from 'node:fs';
import {join} from 'node:path';
import {svg, SvgIcon, svgParseOuterInner} from './svg.ts';
import type {SvgName} from './svg.ts';
import {createApp, h} from 'vue';

test('svg', () => {
  expect(svg('octicon-repo')).toMatch(/^<svg/);
  expect(svg('octicon-repo', 16)).toContain('width="16"');
  expect(svg('octicon-repo', 32)).toContain('width="32"');
});

test('svgParseOuterInner', () => {
  const {svgOuter, svgInnerHtml} = svgParseOuterInner('octicon-repo');
  expect(svgOuter.nodeName).toMatch('svg');
  expect(svgOuter.classList.contains('octicon-repo')).toBeTruthy();
  expect(svgInnerHtml).toContain('<path');
});

test('SvgIcon', () => {
  const root = document.createElement('div');
  createApp({render: () => h(SvgIcon, {name: 'octicon-link', size: 24, class: 'base'})}).mount(root);
  const node = root.firstChild as Element;
  expect(node.nodeName).toEqual('svg');
  expect(node.getAttribute('width')).toEqual('24');
  expect(node.getAttribute('height')).toEqual('24');
  expect(node.classList.contains('octicon-link')).toBeTruthy();
  expect(node.classList.contains('base')).toBeTruthy();
});

// svgParseOuterInner splits at the first '>', so a shipped SVG that opens with an XML prolog loses its viewBox
// and the page shows "Cannot read properties of null". Every icon the app inlines, and every image SVG, must be clean.
describe('shipped SVGs', () => {
  const dirs = ['public/assets/img', 'assets'];
  const files = dirs.flatMap((dir) => readdirSync(dir).filter((f) => f.endsWith('.svg')).map((f) => join(dir, f)));

  test.each(files)('%s has no XML prolog', (file) => {
    expect(readFileSync(file, 'utf8').trimStart().startsWith('<?xml')).toBe(false);
  });

  test('every inlined icon parses and keeps its viewBox', () => {
    const names = readdirSync('public/assets/img/svg').map((f) => f.replace(/\.svg$/, ''));
    let parsed = 0;
    for (const name of names) {
      let result;
      try {
        result = svgParseOuterInner(name as SvgName);
      } catch (e) {
        if (String(e).includes('Unknown SVG icon')) continue; // not inlined by svg.ts
        throw e;
      }
      expect(result.svgOuter.getAttribute('viewBox'), name).not.toBeNull();
      parsed++;
    }
    expect(parsed).toBeGreaterThan(50);
    expect(svgParseOuterInner('hanzo-favicon').svgOuter.getAttribute('viewBox')).toBe('0 0 1024 1024');
  });
});
