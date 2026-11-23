import {readFileSync} from 'node:fs';
import {join} from 'node:path';
import {parse} from 'postcss';
import {describe, expect, test} from 'vitest';

// Every text token must read at 4.5:1 or better on every surface text sits on, in both themes (WCAG 2.2 AA, bug 8).
const textTokens = [
  'color-text-dark', 'color-text', 'color-text-light', 'color-text-light-1', 'color-text-light-2', 'color-text-light-3',
  'color-placeholder-text', 'muted-foreground',
];
const surfaceTokens = ['color-body', 'color-box-body', 'color-box-body-highlight'];

// The declarations of the theme's own `:root` rule; `@media` overrides (prefers-contrast) are separate rules.
function rootTokens(theme: string): Map<string, string> {
  const css = readFileSync(join(import.meta.dirname, '../css/themes', `theme-hanzo-${theme}.css`), 'utf8');
  const tokens = new Map<string, string>();
  parse(css).walkRules(':root', (rule) => {
    if (rule.parent?.type !== 'root') return;
    rule.walkDecls(/^--/, (decl) => tokens.set(decl.prop.slice(2), decl.value));
  });
  return tokens;
}

function resolve(tokens: Map<string, string>, name: string): string {
  let value = tokens.get(name);
  for (let depth = 0; value?.startsWith('var(') && depth < 10; depth++) {
    value = tokens.get(value.slice(6, -1));
  }
  if (!value) throw new Error(`token --${name} does not resolve`);
  return value;
}

function channels(color: string): number[] {
  const hex = color.match(/^#([0-9a-f]{6})$/i);
  if (hex) return [0, 2, 4].map((i) => parseInt(hex[1].slice(i, i + 2), 16));
  throw new Error(`not an opaque 6-digit hex colour: ${color}`);
}

const luminance = (color: string) => {
  const [r, g, b] = channels(color).map((c) => {
    const s = c / 255;
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};

function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

describe.each(['dark', 'light'])('hanzo-%s text contrast', (theme) => {
  const tokens = rootTokens(theme);
  const cases = textTokens.flatMap((text) => surfaceTokens.map((surface) => [text, surface] as const));
  test.each(cases)('--%s on --%s is at least 4.5:1', (text, surface) => {
    expect(contrast(resolve(tokens, text), resolve(tokens, surface))).toBeGreaterThanOrEqual(4.5);
  });
});
