import {readFileSync} from 'node:fs';

const partials = ['templates/shared/hanzo/live-activity.tmpl', 'templates/shared/hanzo/repo-facts.tmpl'];

// What is left of a template once its actions, comments and tags are taken out: the words and numbers typed into it.
const typedText = (file: string) => readFileSync(file, 'utf8')
  .replace(/\{\{\/\*[\s\S]*?\*\/\}\}/g, '')
  .replace(/\{\{[\s\S]*?\}\}/g, '')
  .replace(/<[^>]*>/g, '');

// The landing's figures are read from Forge when the page renders (routers/web/home.go). Nothing counted or named is typed in.
test.each(partials)('%s holds no typed-in count, language or label', (file) => {
  expect(typedText(file).replace(/[\s/]+/g, '')).toBe('');
});

test.each(partials)('%s draws every colour from data, never a literal', (file) => {
  const source = readFileSync(file, 'utf8').replace(/\{\{[\s\S]*?\}\}/g, '');
  expect(source).not.toMatch(/#[0-9a-f]{3,8}\b|rgba?\(|hsla?\(/i);
});

test('live-activity renders nothing without repositories', () => {
  const source = readFileSync(partials[0], 'utf8').replace(/\{\{\/\*[\s\S]*?\*\/\}\}/g, '').trim();
  expect(source.startsWith('{{if .LiveRepos}}')).toBe(true);
  expect(source.endsWith('{{end}}')).toBe(true);
});

test('stars and forks show only above zero', () => {
  const source = readFileSync(partials[1], 'utf8');
  expect(source).toContain('{{if .NumStars}}');
  expect(source).toContain('{{if .NumForks}}');
});
