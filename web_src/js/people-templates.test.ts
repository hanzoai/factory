import {readFileSync, readdirSync, statSync} from 'node:fs';
import {join} from 'node:path';
import {describe, expect, test} from 'vitest';

const root = join(import.meta.dirname, '../..');
const walk = (dir: string): string[] => readdirSync(dir).flatMap((name) => {
  const path = join(dir, name);
  return statSync(path).isDirectory() ? walk(path) : path.endsWith('.tmpl') ? [path] : [];
});
const read = (path: string) => readFileSync(join(root, path), 'utf8');
const rel = (path: string) => path.slice(root.length + 1);

describe('settings, admin and organization settings', () => {
  // every settings page shares one outline: an h1 (user, admin) or the organization's h1 above an h2 (organization), then
  // sections one level down, so no heading level is skipped.
  const sectionHeadings = (dir: string, level: number) => walk(join(root, dir)).flatMap((file) => {
    return [...readFileSync(file, 'utf8').matchAll(/<h(\d)[^>]*class="ui top attached[^"]*header/g)]
      .filter((m) => Number(m[1]) !== level).map(() => rel(file));
  });

  test('user and admin sections are h2 under the nav title h1', () => {
    expect(sectionHeadings('templates/user/settings', 2)).toEqual([]);
    expect(sectionHeadings('templates/admin', 2)).toEqual([]);
    expect(read('templates/user/settings/navbar.tmpl')).toContain('<h1 class="header item">');
    expect(read('templates/admin/navbar.tmpl')).toContain('<h1 class="header item">');
  });

  test('organization sections are h3 under the nav title h2 under the organization name h1', () => {
    expect(sectionHeadings('templates/org/settings', 3)).toEqual([]);
    expect(read('templates/org/settings/navbar.tmpl')).toContain('<h2 class="header item">');
    expect(read('templates/org/header.tmpl')).toContain('<h1 class="hanzo-identity-name">');
  });

  test('the section nav is in the same container on user, organization, repository and admin settings', () => {
    for (const file of ['user/settings', 'org/settings', 'repo/settings', 'admin']) {
      expect(read(`templates/${file}/layout_head.tmpl`)).toContain('<div class="ui container flex-container">');
    }
  });

  test('on a phone the section nav folds into a details whose summary names the current section, for every link', () => {
    // the summary is computed from the same flags that mark a link current: a link added without its branch would fold
    // under the nav's title instead of its own name
    for (const file of ['user/settings', 'org/settings', 'repo/settings', 'admin']) {
      const nav = read(`templates/${file}/navbar.tmpl`);
      expect(nav, file).toContain('<details class="hanzo-section-nav">\n\t\t<summary>{{$current}}');
      const chain = nav.split('\n').find((line) => line.trim().startsWith('{{$current := '))!;
      const flags = [...nav.matchAll(/\{\{if ([^}]+)\}\}aria-current="page"/g)].map((m) => m[1]);
      expect(flags.length, file).toBeGreaterThan(3);
      for (const flag of new Set(flags)) expect(chain, `${file}: ${flag}`).toContain(`if ${flag}}}{{$current = `);
    }
  });

  test('a destructive button never shares a row with the save button', () => {
    // removing the current avatar is the one exception: it loses nothing that uploading again does not restore.
    for (const dir of ['templates/admin', 'templates/user/settings', 'templates/org/settings']) {
      for (const file of walk(join(root, dir))) {
        const rows = readFileSync(file, 'utf8').split(/<div class="(?:inline )?field">/).slice(1).map((row) => row.slice(0, row.indexOf('</div>')));
        const mixed = rows.filter((row) => row.includes('ui primary button') && /class="ui (?:basic )?red\b/.test(row) && !row.includes('avatar/delete'));
        expect(mixed, rel(file)).toEqual([]);
      }
    }
    for (const file of ['user', 'auth', 'badge']) {
      expect(read(`templates/admin/${file}/edit.tmpl`)).toMatch(/<div class="ui segment hanzo-danger-zone">\s*<button class="ui red button/);
    }
  });

  test('a nav marks the page it is on for assistive technology, not by colour alone', () => {
    for (const file of ['user/settings', 'org/settings', 'admin']) {
      const nav = read(`templates/${file}/navbar.tmpl`);
      expect(nav.match(/class="\{\{if [^}]*\}\}active /g)?.length).toBe(nav.match(/aria-current="page"/g)?.length);
    }
  });
});

describe('status pages', () => {
  test('404, 500 and 503 each have one h1 and a styled title', () => {
    for (const file of ['404', '500', '503']) {
      const page = read(`templates/status/${file}.tmpl`);
      expect(page.match(/<h1\b/g)).toHaveLength(1);
      expect(page).toContain('<h1 class="status-page-error-title">');
    }
  });

  test('404 and 500 offer a way back with the existing go_back string', () => {
    for (const file of ['404', '500']) expect(read(`templates/status/${file}.tmpl`)).toContain('{{ctx.Locale.Tr "go_back"}}');
  });
});

describe('packages', () => {
  test('a package list is one list, so its rows divide and the empty state stands alone', () => {
    for (const file of ['list', 'versionlist']) {
      const page = read(`templates/package/shared/${file}.tmpl`);
      expect(page.match(/class="flex-divided-list items-with-main"/g)).toHaveLength(1);
      expect(page.indexOf('class="flex-divided-list')).toBeLessThan(page.indexOf('{{range .PackageDescriptors}}'));
    }
  });

  test('the install command is the first field of the installation form, marked once', () => {
    // system package managers (alpine, arch, debian, rpm) and maven keep their steps in order: adding the repository
    // is a command that has to run before the install one does.
    const stepped = ['alpine', 'arch', 'debian', 'rpm', 'maven'];
    const dir = join(root, 'templates/package/content');
    const types = readdirSync(dir).filter((f) => !f.includes('_')).map((f) => f.replace('.tmpl', ''));
    for (const type of types.filter((t) => !stepped.includes(t))) {
      const page = read(`templates/package/content/${type}.tmpl`);
      expect(page.match(/class="field hanzo-install"/g), type).toHaveLength(1);
      const form = page.slice(page.indexOf('<div class="ui form">'));
      expect(form.indexOf('class="field'), type).toBe(form.indexOf('class="field hanzo-install"'));
    }
  });

  test('the package name is an h2 under the owner h1', () => {
    expect(read('templates/package/shared/view.tmpl')).toContain('<h2 class="hanzo-package-title">');
  });
});

describe('api reference', () => {
  const css = read('web_src/css/swagger-standalone.css');

  test('the shell is set in Zen, and code in Zen Mono', () => {
    expect(css).toContain('@import "font.css";');
    expect(css).toMatch(/font-family: Zen, "Zen Fallback"/);
    expect(css).toMatch(/font-family: "Zen Mono", "Zen Mono Fallback"/);
  });

  test('the shell is monochrome: every colour is a theme token', () => {
    const colours = [...css.matchAll(/(?:^|[\s;{])(?:color|background(?:-color)?|border(?:-[a-z]+)*-color|fill): ([^;]+);/gm)].map((m) => m[1]);
    expect(colours.length).toBeGreaterThan(10);
    expect(colours.filter((value) => !/^(?:var\(--[a-z-]+\)|transparent|currentcolor|inherit)$/.test(value))).toEqual([]);
    expect(css).not.toMatch(/#[0-9a-f]{3,8}\b|rgba?\(/i);
  });
});

describe('notifications', () => {
  const css = read('web_src/css/hanzo/people.css');

  test('a row\'s buttons show when a key reaches them and where there is no hover, not on hover alone', () => {
    // upstream user.css hides .notifications-buttons until :hover, so a keyboard or a touch screen never saw them
    expect(css).toMatch(/\.notifications-item:focus-within \.notifications-buttons \{\s*display: flex;/);
    expect(css).toMatch(/@media \(hover: none\) \{\s*\.notifications-buttons \{\s*display: flex;/);
  });

  test('unread and pinned rows carry a mark and a weight, read rows step back', () => {
    expect(css).toMatch(/\.notifications-item\[data-status="1"\],\s*\.notifications-item\[data-status="3"\] \{\s*box-shadow: inset/);
    expect(css).toMatch(/\[data-status="2"\] \.notifications-link \{\s*color: var\(--muted-foreground\)/);
  });

  test('the unread and read tabs mark the current one, and the pin is not tinted', () => {
    const page = read('templates/user/notification/notification_div.tmpl');
    expect(page.match(/aria-current="page"/g)).toHaveLength(2);
    expect(page).not.toContain('tw-text-blue');
  });
});

describe('the 500 page', () => {
  test('carries no control that does nothing', () => {
    // it showed a disabled menu button "to make the UI look better"; a control with no action is fake
    expect(read('templates/status/500.tmpl')).not.toMatch(/button disabled/);
  });
});

describe('person card', () => {
  test('one rule set styles repo/user_cards on a profile and on a repository', () => {
    // the profile's followers and the repository's stargazers render the same partial: a page-scoped copy is a second way
    const dir = join(root, 'web_src/css/hanzo');
    const rules = readdirSync(dir).flatMap((name) => {
      const css = readFileSync(join(dir, name), 'utf8');
      return [...css.matchAll(/^([^\n{}]*\.user-cards[^\n{}]*)\{/gm)].map((m) => `${name}: ${m[1].trim()}`);
    });
    expect(rules.length).toBeGreaterThan(0);
    expect(rules.filter((rule) => !/^repo-misc\.css: \.user-cards /.test(rule))).toEqual([]);
  });
});

describe('destructive buttons', () => {
  // a filled red block is the final confirmation (a modal, a danger zone); a row's remove, leave or delete-avatar is
  // a red outline, and a Cancel destroys nothing so it is a plain button
  const classesOf = (file: string, pattern: RegExp) => [...read(file).matchAll(pattern)].map((m) => m[1]);

  test('every delete-avatar button is a red outline', () => {
    for (const file of ['templates/user/settings/profile.tmpl', 'templates/org/settings/options.tmpl', 'templates/repo/settings/options.tmpl', 'templates/admin/user/edit.tmpl']) {
      const classes = classesOf(file, /<button class="([^"]*)"[^>]*data-url="[^"]*avatar\/delete"/g);
      expect(classes, file).toHaveLength(1);
      expect(classes[0], file).toMatch(/\bbasic red\b/);
    }
  });

  test('member, team and protected-tag rows remove with a red outline', () => {
    for (const file of ['templates/org/member/members.tmpl', 'templates/org/team/teams.tmpl', 'templates/org/team/sidebar.tmpl', 'templates/org/team/members.tmpl', 'templates/org/team/repositories.tmpl', 'templates/repo/settings/tags.tmpl', 'templates/repo/settings/actions_general.tmpl', 'templates/repo/wiki/view.tmpl']) {
      const filled = classesOf(file, /<(?:button|a) [^>]*class="(ui [^"]*\bred\b[^"]*button[^"]*)"/g).filter((c) => !/\bbasic\b/.test(c));
      expect(filled, file).toEqual([]);
    }
  });

  test('cancelling a form is a plain button', () => {
    for (const file of ['templates/user/settings/keys_ssh.tmpl', 'templates/user/settings/keys_gpg.tmpl', 'templates/repo/editor/commit_form.tmpl']) {
      expect(read(file), file).not.toMatch(/class="ui (?:button red|red button)"[^>]*>\s*\{\{ctx\.Locale\.Tr "(?:settings|repo\.editor)\.cancel"/);
    }
  });
});

describe('settings section nav', () => {
  test('the wide-screen rule that hides the fold is guarded by support for ::details-content', () => {
    // without the guard, a browser that cannot show a closed details element's content would lose the whole nav
    const css = read('web_src/css/hanzo/settings.css');
    const guard = css.indexOf('@supports selector(::details-content)');
    const hide = css.search(/\.hanzo-section-nav > summary \{\s*display: none;/);
    expect(guard).toBeGreaterThan(-1);
    expect(hide).toBeGreaterThan(guard);
  });
});
