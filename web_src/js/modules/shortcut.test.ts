import {initGlobalShortcut} from './shortcut.ts';

const press = (init: KeyboardEventInit, target: EventTarget = document.body) => {
  const event = new KeyboardEvent('keydown', {bubbles: true, cancelable: true, ...init});
  target.dispatchEvent(event);
  return event;
};

describe.sequential('global shortcut', () => {
  beforeAll(() => initGlobalShortcut());
  beforeEach(() => {
    document.body.innerHTML = `
      <div class="global-shortcut-wrapper"><input id="plain"><kbd data-shortcut-keys="s">S</kbd></div>
      <div class="global-shortcut-wrapper"><input id="mod"><kbd data-shortcut-keys="mod+k">K</kbd></div>
      <input id="other">`;
  });

  test('a plain key focuses its input, and not while typing elsewhere', () => {
    press({key: 's'});
    expect(document.activeElement?.id).toBe('plain');
    (document.querySelector('#other') as HTMLElement).focus();
    press({key: 's'}, document.querySelector('#other')!);
    expect(document.activeElement?.id).toBe('other');
  });

  test('mod+k focuses its input with Cmd or Ctrl, also while typing elsewhere', () => {
    expect(press({key: 'k', metaKey: true}).defaultPrevented).toBe(true);
    expect(document.activeElement?.id).toBe('mod');
    (document.querySelector('#other') as HTMLElement).focus();
    press({key: 'k', ctrlKey: true}, document.querySelector('#other')!);
    expect(document.activeElement?.id).toBe('mod');
  });

  test('a bare k does not trigger mod+k, and an unregistered combination does nothing', () => {
    press({key: 'k'});
    expect(document.activeElement?.id).not.toBe('mod');
    expect(press({key: 'j', metaKey: true}).defaultPrevented).toBe(false);
  });
});
