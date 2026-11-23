// Prints the CSS size and literal counts the redesign must bring down: `node tools/css-metrics.ts`
// (build the frontend first: `pnpm exec vite build`). Counts only; changes nothing.
import {readFileSync, readdirSync, statSync} from 'node:fs';
import {join} from 'node:path';
import {gzipSync} from 'node:zlib';
import postcss from 'postcss';

const walk = (dir: string, ext: string): string[] => readdirSync(dir).flatMap((name) => {
  const path = join(dir, name);
  if (statSync(path).isDirectory()) return walk(path, ext);
  return path.endsWith(ext) ? [path] : [];
});

const built = (prefix: string) => {
  // several builds leave several hashed files: the newest is the current one
  const name = readdirSync('public/assets/css').filter((f) => f.startsWith(prefix) && f.endsWith('.css'))
    .sort((a, b) => statSync(join('public/assets/css', b)).mtimeMs - statSync(join('public/assets/css', a)).mtimeMs)[0];
  if (!name) throw new Error(`no built file for ${prefix}: run pnpm exec vite build`);
  const buf = readFileSync(join('public/assets/css', name));
  return {raw: buf.length, gzip: gzipSync(buf).length};
};

const colorLiteral = /#[0-9a-fA-F]{3,8}\b|\b(?:rgb|rgba|hsl|hsla)\(/g;
const sizeProps = /^(font-size|border-radius)$/;
const durationProps = /^(transition|transition-duration|animation|animation-duration)$/;
const count = (text: string, re: RegExp) => (text.match(re) ?? []).length;

// Literal = a colour, a font-size or radius, or a duration typed into a rule instead of read from a token.
const sourceStats = (files: string[]) => {
  let selectors = 0, important = 0, colors = 0, sizes = 0, durations = 0, bytes = 0;
  for (const file of files) {
    const css = readFileSync(file, 'utf8');
    bytes += css.length;
    postcss.parse(css).walk((node) => {
      if (node.type === 'rule') selectors += node.selectors.length;
      if (node.type !== 'decl') return;
      if (node.important) important++;
      if (node.prop.startsWith('--')) return; // a token definition is where a literal belongs
      colors += count(node.value, colorLiteral);
      if (sizeProps.test(node.prop) && /\d(px|rem|em)\b/.test(node.value)) sizes++;
      if (durationProps.test(node.prop)) durations += count(node.value, /\b\d*\.?\d+m?s\b/g);
    });
  }
  return {files: files.length, bytes, selectors, important, colors, sizes, durations};
};

const allCss = walk('web_src/css', '.css');
const tokenFiles = (f: string) => f.includes('/themes/');
const templates = walk('templates', '.tmpl');
const inline = templates.map((f) => readFileSync(f, 'utf8')).flatMap((t) => [...t.matchAll(/<style[^>]*>([\s\S]*?)<\/style>/g)].map((m) => m[1]));

const out = {
  builtIndexCss: built('index.'),
  builtThemeDark: built('theme-hanzo-dark.'),
  sourcePages: sourceStats(allCss.filter((f) => !tokenFiles(f))),
  sourceThemes: sourceStats(allCss.filter(tokenFiles)),
  inlineStyleBlocks: {count: inline.length, bytes: inline.join('').length, important: count(inline.join(''), /!important/g), colors: count(inline.join(''), colorLiteral)},
  homeTmplBytes: statSync('templates/home.tmpl').size,
};
console.log(JSON.stringify(out, null, 2));
