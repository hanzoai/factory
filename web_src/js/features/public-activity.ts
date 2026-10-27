import {GET} from '../modules/fetch.ts';

/** The portal reads reachable public Git history; no synthetic cells or counts. */
export function initPublicActivity() {
  const root = document.querySelector<HTMLElement>('[data-public-activity]');
  if (!root) return;
  const set = (key: string, value: string) => {
    for (const el of document.querySelectorAll(`[data-activity-${key}]`)) el.textContent = value;
  };
  const svg = document.querySelector('[data-activity-heatmap]');
  const stream = document.querySelector('[data-activity-latest]');
  const ns = 'http://www.w3.org/2000/svg';
  const refresh = async () => {
    if (document.visibilityState === 'hidden') return;
    try {
      const res = await GET(`${window.config.appSubUrl}/v1/activity?scope=ecosystem`, {headers: {Accept: 'application/json'}});
      if (!res.ok) return;
      const data = await res.json();
      if (!data.complete || !data.daily || !data.commits) return;
      for (const key of ['repos', 'orgs', 'active30', 'stars']) set(key, Number(data[key]).toLocaleString());
      set('year', Number(data.commits.year || 0).toLocaleString());
      set('read', `Updated ${new Date(data.read).toLocaleString()} · public Git history`);
      if (svg) {
        svg.replaceChildren();
        const from = Date.parse(`${data.from}T00:00:00Z`);
        const end = Date.parse(`${data.to}T00:00:00Z`);
        const max = Math.max(1, ...Object.values(data.daily) as number[]);
        const offset = new Date(from).getUTCDay();
        for (let i = 0, day = from; day <= end; i++, day += 86400000) {
          const key = new Date(day).toISOString().slice(0, 10);
          const value = data.daily[key] || 0;
          const cell = document.createElementNS(ns, 'rect');
          cell.setAttribute('x', String(Math.floor((i + offset) / 7) * 14));
          cell.setAttribute('y', String(((i + offset) % 7) * 14));
          for (const [k, v] of Object.entries({width: '11', height: '11', rx: '2', class: `heat-cell lvl-${value ? Math.max(1, Math.ceil(value / max * 5)) : 0}`})) cell.setAttribute(k, v);
          const title = document.createElementNS(ns, 'title');
          title.textContent = `${key}: ${value.toLocaleString()} public commits`;
          cell.append(title); svg.append(cell);
        }
      }
      if (stream) {
        stream.replaceChildren();
        for (const commit of data.latest || []) {
          const row = document.createElement('div'); row.className = 'pulse-item';
          const link = document.createElement('a'); link.className = 'pulse-repo';
          // The API returns only this Forge's public repository URLs.
          const url = new URL(commit.url, window.location.origin);
          if (url.origin !== window.location.origin && !['https://git.hanzo.ai', 'https://forge.hanzo.ai'].includes(url.origin)) continue;
          link.href = url.href; link.textContent = `${commit.repo} · ${commit.sha.slice(0, 8)}`;
          const message = document.createElement('div'); message.className = 'pulse-msg'; message.textContent = commit.message;
          const at = document.createElement('time'); at.dateTime = commit.at; at.textContent = new Date(commit.at).toLocaleString();
          row.append(link, message, at); stream.append(row);
        }
      }
    } catch { /* Keep the last measured data when the service is unreachable. */ }
  };
  void refresh();
  setInterval(refresh, 30000);
  window.addEventListener('focus', refresh);
  document.addEventListener('visibilitychange', refresh);
}
