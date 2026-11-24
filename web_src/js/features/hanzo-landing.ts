// Interactive Hanzo Forge landing stage: clickable workflow tabs, keyboard arrows, and gentle auto-cycle.
const STAGE_CYCLE_MS = 4400;

export function initHanzoLanding(): void {
  const stage = document.querySelector<HTMLElement>('[data-hanzo-stage]');
  if (!stage) return;

  const tabs = [...stage.querySelectorAll<HTMLButtonElement>('[data-stage-tab]')];
  const panels = [...stage.querySelectorAll<HTMLElement>('[data-stage-panel]')];
  if (!tabs.length || !panels.length) return;

  const reduced = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;
  let active = 0;
  let timer: ReturnType<typeof setInterval> | undefined;
  let manualPause = false;

  const activate = (idx: number, focus = false) => {
    active = (idx + tabs.length) % tabs.length;
    const key = tabs[active].dataset.stageTab;
    for (const [i, tab] of tabs.entries()) {
      const on = i === active;
      tab.classList.toggle('is-active', on);
      tab.setAttribute('aria-selected', String(on));
      tab.tabIndex = on ? 0 : -1;
    }
    for (const panel of panels) {
      const on = panel.dataset.stagePanel === key;
      panel.classList.toggle('is-active', on);
      panel.hidden = !on;
    }
    if (focus) tabs[active].focus();
  };

  const stop = () => {
    if (timer) {
      clearInterval(timer);
      timer = undefined;
    }
    stage.dataset.paused = 'true';
  };

  const start = () => {
    if (reduced || manualPause || document.hidden) return;
    stop();
    delete stage.dataset.paused;
    timer = setInterval(() => activate(active + 1), STAGE_CYCLE_MS);
  };

  for (const [i, tab] of tabs.entries()) {
    tab.addEventListener('click', () => {
      manualPause = true;
      stop();
      activate(i);
    });
    tab.addEventListener('keydown', (e) => {
      if (e.key === 'ArrowRight') {
        e.preventDefault();
        manualPause = true;
        stop();
        activate(active + 1, true);
      } else if (e.key === 'ArrowLeft') {
        e.preventDefault();
        manualPause = true;
        stop();
        activate(active - 1, true);
      } else if (e.key === 'Home') {
        e.preventDefault();
        manualPause = true;
        stop();
        activate(0, true);
      } else if (e.key === 'End') {
        e.preventDefault();
        manualPause = true;
        stop();
        activate(tabs.length - 1, true);
      }
    });
  }

  stage.addEventListener('pointerenter', () => stop());
  stage.addEventListener('pointerleave', () => start());
  stage.addEventListener('focusin', () => stop());
  stage.addEventListener('focusout', (e) => {
    if (!stage.contains(e.relatedTarget as Node | null)) start();
  });
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) stop();
    else start();
  });

  activate(0);
  if (reduced) stage.dataset.paused = 'true';
  else start();
}
