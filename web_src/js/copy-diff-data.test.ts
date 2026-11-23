import {extractStrings} from '../../tools/copy-diff/copy-diff.ts';

// The copy lock reads the words a template carries, not the figures Forge prints into the landing's live regions.
test('copy-diff skips the landing data regions and still reads the copy around them', () => {
  const html = '<html><body><h2>Featured Projects</h2><div class="hanzo-facts"><span>Rust</span><span>12</span></div>' +
    '<section class="hanzo-live"><h2>Most recently updated</h2><a>acme/router</a></section></body></html>';
  const strings = extractStrings(html);
  expect(strings.has('Featured Projects')).toBe(true);
  for (const s of ['Rust', '12', 'Most recently updated', 'acme/router']) expect(strings.has(s)).toBe(false);
});
