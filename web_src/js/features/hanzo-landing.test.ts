import {readFileSync} from 'node:fs';
import {join} from 'node:path';
import {describe, expect, test} from 'vitest';
import {initHanzoLanding} from './hanzo-landing.ts';

const root = join(import.meta.dirname, '../../..');

describe('hanzo landing stage', () => {
  test('switches tabs on click and keyboard arrows', () => {
    document.body.innerHTML = `
      <div class="hanzo-stage" data-hanzo-stage>
        <button type="button" class="hanzo-stage-tab is-active" role="tab" aria-selected="true" data-stage-tab="queue">Merge Queue</button>
        <button type="button" class="hanzo-stage-tab" role="tab" aria-selected="false" data-stage-tab="ci">Actions CI</button>
        <button type="button" class="hanzo-stage-tab" role="tab" aria-selected="false" data-stage-tab="cd">Deploy CD</button>
        <div data-stage-panel="queue">Queue</div>
        <div data-stage-panel="ci" hidden>CI</div>
        <div data-stage-panel="cd" hidden>CD</div>
      </div>
    `;

    initHanzoLanding();

    const tabs = [...document.querySelectorAll<HTMLButtonElement>('[data-stage-tab]')];
    const panels = [...document.querySelectorAll<HTMLElement>('[data-stage-panel]')];

    expect(tabs[0].getAttribute('aria-selected')).toBe('true');
    expect(panels[0].hidden).toBe(false);
    expect(panels[1].hidden).toBe(true);

    tabs[1].click();
    expect(tabs[1].getAttribute('aria-selected')).toBe('true');
    expect(panels[1].hidden).toBe(false);
    expect(panels[0].hidden).toBe(true);

    tabs[1].dispatchEvent(new KeyboardEvent('keydown', {key: 'ArrowRight', bubbles: true}));
    expect(tabs[2].getAttribute('aria-selected')).toBe('true');
    expect(panels[2].hidden).toBe(false);

    tabs[2].dispatchEvent(new KeyboardEvent('keydown', {key: 'Home', bubbles: true}));
    expect(tabs[0].getAttribute('aria-selected')).toBe('true');
    expect(panels[0].hidden).toBe(false);
  });

  test('landing and footer templates contain no canonical or AI-slop phrasing', () => {
    for (const rel of [
      'templates/home.tmpl',
      'templates/shared/hanzo/hero-graphic.tmpl',
      'templates/base/footer_content.tmpl',
    ]) {
      const text = readFileSync(join(root, rel), 'utf8');
      expect(text, `${rel} should not mention canonical`).not.toMatch(/canonical/i);
      expect(text, `${rel} should not contain hype slop`).not.toMatch(/engineered for high-velocity|passive mirror|Sovereign Edition/i);
    }
  });
});
