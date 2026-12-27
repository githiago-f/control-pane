'use strict';
// The page is built from /api/config: tabs of widgets bound to sources, header buttons,
// theme. This file is the framework: templates, data subscriptions, actions, dialogs, layout.
// Widget types live in widgets.js (and in any widgets/*.js a config layer adds) and register
// with panel.widget(type, factory). Everything from the box is set as text, never as HTML.

const panel = (() => {
  const widgets = {}, formats = {}, pipes = {};
  let cfg = null, tab = null, mounted = null, ticks = {}, info = {};

  // ---------------------------------------------------------------- DOM helpers
  function el(tag, props = {}, ...kids) {
    const n = document.createElement(tag);
    for (const [k, v] of Object.entries(props || {})) {
      if (v == null || v === false) continue;
      if (k === 'class') n.className = v;
      else if (k.startsWith('on')) n.addEventListener(k.slice(2), v);
      else if (k in n && typeof n[k] !== 'object') n[k] = v;
      else n.setAttribute(k, v === true ? '' : v);
    }
    n.append(...kids.flat().filter(k => k != null && k !== false));
    return n;
  }
  const setText = (n, s) => { s = s == null ? '' : String(s); if (n.textContent !== s) n.textContent = s; };
  const css = name => getComputedStyle(document.documentElement).getPropertyValue(name).trim();

  // ---------------------------------------------------------------- values and templates
  // get(data, "mem.total"), get(row, "top_clients|pairs"), "$info.hostname", "." = data itself
  function get(data, path) {
    if (path == null || path === '' || path === '.') return data;
    const [p, ...fns] = String(path).split('|');
    let v;
    if (p === '.' || p === '') v = data;
    else {
      v = p.startsWith('$') ? { info, extra: cfg?.extra || {}, now: Date.now() } : data;
      for (const k of (p.startsWith('$') ? p.slice(1) : p).split('.')) { if (v == null) break; v = v[k]; }
    }
    for (const f of fns) { const [name, ...args] = f.split(':'); v = pipes[name] ? pipes[name](v, ...args) : v; }
    return v;
  }
  // "{mem.used|bytes} of {mem.total|bytes}"; {{ is a literal brace
  function tpl(t, data) {
    if (t == null) return '';
    if (typeof t !== 'string') return String(t);
    if (cfg?.formats?.[t]) t = cfg.formats[t];
    return t.replace(/\{\{|\{([^{}]+)\}/g, (m, expr) => {
      if (m === '{{') return '{';
      const [path, ...fmts] = splitTop(expr);
      let v = get(data, path);
      for (const f of fmts) {
        const [name, ...args] = f.split(':');
        v = formats[name] ? formats[name](v, args.join(':'), data) : v;
      }
      return v == null ? '' : typeof v === 'object' ? JSON.stringify(v) : String(v);
    });
  }
  // a path's own pipes (|pairs) go with the path; formats follow after a space-less '|'
  function splitTop(expr) {
    const parts = expr.split('|');
    const head = [parts.shift()];
    while (parts.length && pipes[parts[0].split(':')[0]] && !formats[parts[0].split(':')[0]]) head.push(parts.shift());
    return [head.join('|'), ...parts];
  }
  // "cpu >= 80", "!kernel", "state == running && !self", "a || b"
  function test(expr, data) {
    if (expr == null || expr === '') return true;
    if (typeof expr === 'boolean') return expr;
    return expr.split('||').some(any => any.split('&&').every(one => {
      one = one.trim();
      if (one.startsWith('!')) return !truthy(get(data, one.slice(1).trim()));
      const m = one.match(/^(.+?)\s*(==|!=|>=|<=|>|<|~)\s*(.+)$/);
      if (!m) return truthy(get(data, one));
      const a = get(data, m[1].trim());
      let b = m[3].trim();
      b = /^'.*'$|^".*"$/.test(b) ? b.slice(1, -1) : b === 'true' ? true : b === 'false' ? false : b === 'null' ? null : isNaN(Number(b)) ? b : Number(b);
      switch (m[2]) {
        case '==': return a == b; case '!=': return a != b; case '>=': return a >= b; case '<=': return a <= b;
        case '>': return a > b; case '<': return a < b; case '~': return String(a ?? '').toLowerCase().includes(String(b).toLowerCase());
      }
    }));
  }
  const truthy = v => Array.isArray(v) ? v.length > 0 : !!v;
  // a number from a number, a path, or {"source": ..., "path": ...} (the latest streamed value)
  function num(spec, data) {
    if (spec == null) return null;
    if (typeof spec === 'number') return spec;
    if (typeof spec === 'object') return Number(get(latest(spec.source), spec.path)) || null;
    const v = Number(get(data, spec));
    return isNaN(v) ? null : v;
  }

  // ---------------------------------------------------------------- server
  async function api(path, body) {
    const res = await fetch('api/' + path, body ? { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) } : {});
    if (res.status === 401) { toLogin(); throw new Error('logged out'); }
    const data = await res.json().catch(() => ({ error: 'the server answered ' + res.status }));
    if (!res.ok) throw new Error(data.error || 'failed');
    return data;
  }
  const toLogin = () => location.reload(); // the page itself redirects to the login

  let toastTimer;
  function toast(msg, bad) {
    const t = document.getElementById('toast');
    t.textContent = msg;
    t.className = 'show' + (bad ? ' error' : '');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { t.className = bad ? 'error' : ''; }, bad ? 7000 : 3500);
  }

  // ---------------------------------------------------------------- sources
  const spec = (kind, name) => (tab?.[kind]?.[name]) || cfg?.[kind]?.[name] || null;
  const latest = name => { const s = spec('sources', name); return s?.stream ? ticks[s.stream] : polled.get(name)?.data; };
  const polled = new Map(); // key -> {name, params, every, data, error, subs:Set, timer}

  function fill(params, scope) {
    const out = {};
    for (const [k, v] of Object.entries(params || {})) out[k] = typeof v === 'string' ? tpl(v, scope) : v;
    return out;
  }
  async function fetchSource(name, params = {}) {
    const q = new URLSearchParams({ tab: tab?.id || '', ...params });
    return (await api('source/' + encodeURIComponent(name) + '?' + q)).data;
  }
  // subscribe(name, params, fn, every): fn(data, error) now and on every change; returns unsubscribe
  function subscribe(name, params, fn, every) {
    const s = spec('sources', name);
    if (!s) { fn(null, new Error('no source ' + name)); return () => {}; }
    if (s.stream) {
      const sub = { stream: s.stream, fn };
      streamSubs.add(sub);
      if (ticks[s.stream] !== undefined) fn(ticks[s.stream]);
      return () => streamSubs.delete(sub);
    }
    const key = name + '?' + JSON.stringify(params || {});
    let p = polled.get(key);
    if (!p) {
      p = { name, params, every: every || s.every || 10000, subs: new Set() };
      polled.set(key, p);
      const load = async () => {
        if (document.hidden && p.data !== undefined) return;
        try { p.data = await fetchSource(name, params); p.error = null; } catch (e) { p.error = e; }
        for (const f of p.subs) f(p.data, p.error);
      };
      p.load = load;
      load();
      p.timer = setInterval(load, p.every);
    } else {
      p.every = Math.min(p.every, every || p.every);
      if (p.data !== undefined || p.error) fn(p.data, p.error);
    }
    p.subs.add(fn);
    return () => { p.subs.delete(fn); if (!p.subs.size) { clearInterval(p.timer); polled.delete(key); } };
  }
  const streamSubs = new Set();
  function refresh(names) {
    for (const p of polled.values()) if (!names || names.includes(p.name)) p.load();
  }

  // ---------------------------------------------------------------- actions
  // run(name, scope, {params, confirm, done}) — asks for missing parameters, confirms, posts,
  // reports, refreshes, and shows the result when the action says how
  async function run(name, scope = {}, opts = {}) {
    const a = spec('actions', name);
    if (!a) { toast('no action ' + name, true); return; }
    const params = fill(opts.params, scope);
    const ask = Object.entries(a.params || {}).filter(([k, p]) => params[k] == null && !p.default && !p.optional && !p.type && !(k === 'confirm' && a.typed));
    const all = { ...scope, ...params };
    if (ask.length) {
      const got = await promptParams(opts.title ? tpl(opts.title, all) : a.label || name, ask);
      if (!got) return;
      Object.assign(params, got); Object.assign(all, got);
    }
    const question = opts.confirm ?? a.confirm, typed = a.typed && tpl(a.typed, all);
    if (question || typed) {
      if (!await confirm(tpl(opts.title || a.label || name, all), tpl(question || '', all), opts.label ? tpl(opts.label, all) : a.label || name, typed, a.danger || opts.danger)) return;
      if (typed && a.params?.confirm) params.confirm = typed;
    }
    try {
      const res = await api('action/' + encodeURIComponent(name) + '?tab=' + encodeURIComponent(tab?.id || ''), params);
      const out = { ...all, ...(res.data && typeof res.data === 'object' && !Array.isArray(res.data) ? res.data : { result: res.data }) };
      toast(tpl(opts.done || a.done || (a.label || name) + ': done', out));
      refresh(a.refresh);
      if (a.show) openWidgets(tpl(a.label || name, out), a.show, out);
      return out;
    } catch (e) { toast(e.message, true); }
  }

  // ---------------------------------------------------------------- dialogs
  const dialog = () => document.getElementById('dialog');
  let onClose = [];
  function open(wide, ...content) {
    const d = dialog();
    for (const f of onClose.splice(0)) f();
    d.className = wide ? 'wide' : '';
    d.replaceChildren(...content.filter(n => n != null));
    if (!d.open) d.showModal();
  }
  const closer = (label = 'cancel') => el('button', { type: 'button', onclick: () => dialog().close() }, label);
  function confirm(title, text, label, typed, danger) {
    return new Promise(done => {
      let ok = false;
      const btn = el('button', { class: danger ? 'primary danger' : 'primary', disabled: !!typed, onclick: () => { ok = true; dialog().close(); } }, label);
      const input = typed && el('input', { 'aria-label': 'Type ' + typed, placeholder: typed, autocomplete: 'off', oninput: () => { btn.disabled = input.value !== typed; } });
      open(false, el('h3', {}, title), text ? el('p', {}, text) : null, typed ? el('p', { class: 'dim' }, 'Type ' + typed + ' to confirm.') : null, input || null, el('div', { class: 'row' }, closer(), btn));
      onClose.push(() => done(ok));
      (input || btn).focus();
    });
  }
  function promptParams(title, list) {
    return new Promise(done => {
      let out = null;
      const inputs = list.map(([k, p]) => {
        const i = p.enum ? el('select', { name: k }, ...p.enum.map(v => el('option', { value: v }, v)))
          : el('input', { name: k, type: p.secret ? 'password' : 'text', pattern: p.pattern ? p.pattern.replace(/^\^|\$$/g, '') : null, required: true, autocomplete: 'off' });
        return [k, i, el('label', {}, p.label || k, i)];
      });
      const form = el('form', { onsubmit: e => { e.preventDefault(); out = Object.fromEntries(inputs.map(([k, i]) => [k, i.value])); dialog().close(); } },
        el('h3', {}, title), ...inputs.map(x => x[2]), el('div', { class: 'row' }, closer(), el('button', { class: 'primary' }, 'ok')));
      open(false, form);
      onClose.push(() => done(out));
      inputs[0]?.[1].focus();
    });
  }
  // a dialog of widgets, with data as their scope (and each one's own source if it has one)
  function openWidgets(title, list, data, wide = true) {
    const box = el('div', { class: 'dialog-body' });
    const ctx = context(box, data);
    for (const w of list) box.append(build(w, ctx));
    open(wide, el('h3', {}, title), box, el('div', { class: 'row' }, closer('close')));
    onClose.push(() => ctx.destroy());
  }
  addEventListener('DOMContentLoaded', () => dialog().addEventListener('close', () => { for (const f of onClose.splice(0)) f(); }));

  // ---------------------------------------------------------------- widgets
  // context: what a widget gets. scope = the data around it (a row, an action result).
  function context(root, scope, parent) {
    const cleanups = [];
    const ctx = {
      root, scope, parent, tab: () => tab,
      el, setText, get, tpl, test, num, css, toast, run, fetch: fetchSource, refresh, open, openWidgets, confirm, latest,
      gradient, color, info: () => info, config: () => cfg,
      subscribe: (name, params, fn, every) => { const u = subscribe(name, fill(params, scope), fn, every); cleanups.push(u); return u; },
      onDestroy: f => cleanups.push(f),
      child: (node, s = scope) => { const c = context(node, s, ctx); cleanups.push(() => c.destroy()); return c; },
      build: (w, c = ctx) => build(w, c),
      destroy: () => { for (const f of cleanups.splice(0)) f(); },
    };
    return ctx;
  }

  // build one widget node; binds it to its source, applies the common options
  function build(w, ctx) {
    const make = widgets[w.type];
    const node = el('div', { class: 'w w-' + (w.type || 'unknown') + (w.class ? ' ' + w.class : '') });
    if (w.area) node.style.gridArea = w.area;
    if (w.span) node.style.gridColumn = 'span ' + w.span;
    if (w.height) node.style.height = typeof w.height === 'number' ? w.height + 'px' : w.height;
    if (w.fill) node.classList.add('fill');
    if (!make) { node.append(el('div', { class: 'werr' }, 'unknown widget type "' + w.type + '"')); return node; }
    const c = ctx.child(node);
    let inst;
    try { inst = make(node, w, c) || {}; } catch (e) { node.append(el('div', { class: 'werr' }, String(e))); return node; }
    const deliver = (data, err) => {
      node.classList.toggle('stale', !!err);
      if (err) node.title = err.message; else node.removeAttribute('title');
      if (err && data == null) { inst.error?.(err); return; }
      let v = w.select ? get(data, w.select) : data;
      // in a dialog or a row, fetched data keeps the fields around it ({name} of the row)
      if (w.source && v && typeof v === 'object' && !Array.isArray(v) && ctx.scope && typeof ctx.scope === 'object') v = { ...ctx.scope, ...v };
      if (w.when) node.hidden = !test(w.when, v ?? ctx.scope);
      try { inst.update?.(v, err); } catch (e) { console.error(w.type, e); }
    };
    node._deliver = deliver; // a container (repeat) hands a child its new row this way
    if (w.source && !inst.manual) c.subscribe(w.source, w.params, deliver, w.every);
    else if (ctx.scope !== undefined) deliver(ctx.scope);
    return node;
  }

  // ---------------------------------------------------------------- theme
  const gradients = {};
  const hex = h => /^#[0-9a-f]{6}$/i.test(h) ? [1, 3, 5].map(i => parseInt(h.slice(i, i + 2), 16)) : (h = css(h.startsWith('--') ? h : '--' + h)) && /^#/.test(h) ? hex(h) : [128, 128, 128];
  function gradient(name) {
    if (gradients[name]) return gradients[name];
    const stops = (cfg?.theme?.gradients?.[name] || cfg?.theme?.gradients?.default || ['#a6e3a1', '#f9e2af', '#f38ba8']).map(hex);
    const mix = (a, b, t) => a.map((v, i) => Math.round(v + (b[i] - v) * t));
    return (gradients[name] = Array.from({ length: 101 }, (_, i) => {
      if (stops.length === 1) return 'rgb(' + stops[0].join() + ')';
      const x = i / 100 * (stops.length - 1), k = Math.min(Math.floor(x), stops.length - 2);
      return 'rgb(' + mix(stops[k], stops[k + 1], x - k).join() + ')';
    }));
  }
  // a named colour ("mauve", "--red", "#abcdef") or the n-th of the palette
  function color(c, i = 0) {
    if (c == null) { const p = cfg?.theme?.palette || ['#5b8def', '#e0823d']; return p[i % p.length]; }
    if (/^#|^rgb/.test(c)) return c;
    return 'var(--' + c.replace(/^--/, '') + ')';
  }
  function applyTheme() {
    const root = document.documentElement.style;
    for (const [k, v] of Object.entries(cfg.theme?.vars || {})) root.setProperty(k.startsWith('--') ? k : '--' + k, v);
    for (const k of Object.keys(gradients)) delete gradients[k];
  }

  // ---------------------------------------------------------------- tabs and layout
  function mountTab(t) {
    mounted?.destroy();
    streamSubs.clear();
    tab = t;
    const main = document.getElementById('main');
    const grid = el('section', { class: 'tab-grid', id: 'tab-' + t.id, role: 'tabpanel' });
    const L = t.layout || {};
    if (L.columns) grid.style.gridTemplateColumns = L.columns;
    if (L.rows) grid.style.gridTemplateRows = L.rows;
    if (L.areas) grid.style.gridTemplateAreas = L.areas.map(a => '"' + a + '"').join(' ');
    grid.classList.toggle('fit', !!L.fill);
    grid.classList.toggle('auto', !L.columns && !L.areas);
    main.replaceChildren(grid);
    mounted = context(grid, undefined);
    for (const w of t.widgets) grid.append(build(w, mounted));
    document.body.classList.toggle('fit', !!L.fill);
    for (const b of document.querySelectorAll('#tabs [role=tab]')) {
      const on = b.dataset.tab === t.id;
      b.setAttribute('aria-selected', on); b.tabIndex = on ? 0 : -1;
    }
    document.title = (t.title || t.id) + ' · ' + (info.hostname || cfg.title || '');
  }
  function show(id, write = true) {
    const t = cfg.tabs.find(x => x.id === id) || cfg.tabs[0];
    if (write) history.replaceState(null, '', '#' + t.id);
    mountTab(t);
  }

  function renderShell() {
    applyTheme();
    for (const s of cfg.styles) if (!document.querySelector('link[href="' + s + '"]')) document.head.append(el('link', { rel: 'stylesheet', href: s }));
    setText(document.getElementById('brand-title'), cfg.title || '');
    setText(document.getElementById('brand-host'), info.hostname ? '· ' + info.hostname : '');
    document.getElementById('links').replaceChildren(...cfg.links.map(l => el('a', { href: l.href }, l.label)));
    const hb = document.getElementById('buttons'), hctx = context(hb, {});
    hb.replaceChildren(...(cfg.buttons || []).map(b => build({ type: 'button', ...b }, hctx)));
    if (cfg.logout) hb.append(el('form', { method: 'post', action: cfg.logout, class: 'inline' }, el('button', {}, 'log out')));
    document.getElementById('tabs').replaceChildren(...cfg.tabs.map((t, i) => el('button', { role: 'tab', 'data-tab': t.id, onclick: () => show(t.id) },
      i < 9 ? el('sup', {}, String(i + 1)) : null, t.title || t.id)));
    const errs = document.getElementById('errors');
    errs.hidden = !cfg.errors?.length;
    errs.replaceChildren(el('b', {}, 'config: '), ...(cfg.errors || []).map(e => el('div', {}, e)));
    setText(document.getElementById('facts'), [info.os, info.kernel, info.cpu].filter(Boolean).join(' · '));
  }

  async function loadConfig() {
    cfg = await api('config');
    info = cfg.info || {};
    for (const s of cfg.scripts) {
      if (document.querySelector('script[src="' + s + '"]')) continue;
      await new Promise(ok => document.head.append(el('script', { src: s, onload: ok, onerror: () => { toast('could not load ' + s, true); ok(); } })));
    }
    renderShell();
    show(location.hash.slice(1), false);
  }

  // ---------------------------------------------------------------- keys
  // widgets register key handlers for the visible tab; digits switch tabs
  const keyHandlers = new Set();
  addEventListener('keydown', e => {
    if (e.ctrlKey || e.metaKey || e.altKey || dialog().open) return;
    if (e.target.matches('input,select,textarea')) { if (e.key === 'Escape' || e.key === 'Enter' && e.target.type === 'search') e.target.blur(); return; }
    const n = Number(e.key);
    if (n >= 1 && n <= 9 && cfg?.tabs[n - 1]) return show(cfg.tabs[n - 1].id);
    if (e.target.matches('[role=tab]') && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) {
      const i = cfg.tabs.indexOf(tab), to = cfg.tabs[(i + (e.key === 'ArrowRight' ? 1 : -1) + cfg.tabs.length) % cfg.tabs.length];
      show(to.id); document.querySelector('[data-tab="' + to.id + '"]').focus(); return;
    }
    if (e.key === 'Enter' && e.target.matches('button,a,summary')) return;
    for (const h of keyHandlers) if (h(e) === true) { e.preventDefault(); return; }
  });

  // ---------------------------------------------------------------- stream
  let seen = 0;
  const live = (cls, text) => { const n = document.getElementById('live'); n.className = 'live ' + cls; setText(n, text); };
  function connect() {
    const es = new EventSource('api/stream');
    es.addEventListener('tick', e => {
      Object.assign(ticks, JSON.parse(e.data));
      seen = performance.now();
      live('on', 'live');
      setText(document.getElementById('facts'), [info.os, info.kernel, info.cpu, ticks.system ? 'up ' + formats.duration(ticks.system.uptime) : ''].filter(Boolean).join(' · '));
      for (const s of streamSubs) if (ticks[s.stream] != null) s.fn(ticks[s.stream]);
    });
    es.addEventListener('config', () => loadConfig().then(() => toast('configuration reloaded')).catch(e => toast(e.message, true)));
    es.addEventListener('logout', () => { es.close(); toLogin(); });
    es.onerror = () => {
      live('off', 'reconnecting');
      if (es.readyState !== EventSource.CLOSED) return;
      api('config').catch(() => {}).finally(() => setTimeout(connect, 3000));
    };
  }
  setInterval(() => { if (seen && performance.now() - seen > 4 * (cfg?.interval || 2000)) live('off', 'no data'); }, 2000);
  addEventListener('hashchange', () => cfg && show(location.hash.slice(1), false));

  addEventListener('DOMContentLoaded', async () => {
    try { await loadConfig(); } catch (e) { toast(e.message, true); }
    connect();
  });

  return {
    widget: (type, make) => { widgets[type] = make; },
    format: (name, fn) => { formats[name] = fn; },
    pipe: (name, fn) => { pipes[name] = fn; },
    keys: fn => { keyHandlers.add(fn); return () => keyHandlers.delete(fn); },
    el, setText, get, tpl, test, num, css, gradient, color, toast, run, api, build, context, openWidgets, open, confirm,
    formats, pipes,
  };
})();

// ---------------------------------------------------------------- formats: {value|name:arg}
(() => {
  const F = panel.format, n = v => Number(v);
  function bytes(v) {
    if (v == null || v === '' || isNaN(v)) return '';
    v = Number(v);
    const u = ['B', 'K', 'M', 'G', 'T', 'P'];
    let i = 0;
    while (Math.abs(v) >= 1023.5 && i < u.length - 1) { v /= 1024; i++; }
    return (i === 0 || Math.abs(v) >= 100 ? Math.round(v) : v.toFixed(1)) + u[i];
  }
  F('bytes', bytes);
  F('rate', v => v == null || v === '' ? '' : bytes(v) + '/s');
  F('pct', v => v == null || v === '' ? '' : Math.round(v) + '%');
  F('deg', v => v == null || v === '' ? '' : Math.round(v) + '°C');
  F('fixed', (v, d) => v == null || v === '' || isNaN(v) ? '' : n(v).toFixed(Number(d || 1)));
  F('round', v => v == null || v === '' ? '' : Math.round(v));
  F('num', v => v == null || v === '' ? '' : n(v).toLocaleString());
  F('div', (v, d) => v == null || v === '' ? v : n(v) / n(d));
  F('mul', (v, d) => v == null || v === '' ? v : n(v) * n(d));
  F('duration', s => {
    if (s == null || s === '') return '';
    s = n(s);
    if (isNaN(s)) return '';
    const sign = s < 0 ? '-' : '';
    s = Math.abs(s);
    const d = Math.floor(s / 86400), h = Math.floor(s % 86400 / 3600), m = Math.floor(s % 3600 / 60);
    return sign + (d ? d + 'd ' : '') + String(h).padStart(2, '0') + ':' + String(m).padStart(2, '0');
  });
  const date = v => v == null || v === '' ? null : new Date(typeof v === 'number' && v < 1e12 ? v * 1000 : v);
  F('datetime', v => { const d = date(v); return d && !isNaN(d) ? d.toLocaleString([], { dateStyle: 'short', timeStyle: 'short' }) : v; });
  F('date', v => { const d = date(v); return d && !isNaN(d) ? d.toLocaleDateString() : v; });
  F('time', v => { const d = date(v); return d && !isNaN(d) ? d.toLocaleTimeString([], { hour12: false }) : v; });
  F('ago', v => {
    const d = date(v); if (!d || isNaN(d)) return v ?? '';
    const s = Math.round((Date.now() - d) / 1000);
    return s < 60 ? s + 's ago' : s < 3600 ? Math.round(s / 60) + 'm ago' : s < 86400 ? Math.round(s / 3600) + 'h ago' : Math.round(s / 86400) + 'd ago';
  });
  F('clip', (v, k) => { const s = String(v ?? ''); return s.length > n(k) ? s.slice(0, n(k) - 1) + '…' : s; });
  F('upper', v => String(v ?? '').toUpperCase());
  F('lower', v => String(v ?? '').toLowerCase());
  F('join', (v, sep) => Array.isArray(v) ? v.join(sep || ', ') : v);
  F('len', v => v == null ? 0 : v.length ?? Object.keys(v).length);
  // {cmd|or:@name} falls back to another field, {x|or:none} to a text
  F('or', (v, alt, data) => v == null || v === '' || (Array.isArray(v) && !v.length) ? (alt.startsWith('@') ? panel.get(data, alt.slice(1)) : alt) : v);
  // {state|map:running=up;exited=down;*=other}
  F('map', (v, spec) => { let def = v; for (const kv of spec.split(';')) { const [k, ...x] = kv.split('='); if (String(v) === k) return x.join('='); if (k === '*') def = x.join('='); } return def; });
  F('pctof', (v, path, data) => { const t = Number(panel.get(data, path)); return t ? Math.round(100 * v / t) + '%' : ''; });
  F('nz', v => Number(v) ? v : '');
  F('slice', (v, ab) => { const [a, b] = ab.split(':').map(Number); return String(v ?? '').slice(a, isNaN(b) ? undefined : b); });
  F('prefix', (v, p) => v == null || v === '' ? '' : p + v);
  F('suffix', (v, p) => v == null || v === '' ? '' : v + p);
  F('pad', (v, k) => String(v ?? '').padStart(n(k)));
  F('yesno', (v, spec) => { const [y, no] = (spec || 'yes/no').split('/'); return v ? y : no; });
  F('json', v => JSON.stringify(v));
  F('first', v => Array.isArray(v) ? v[0] : v);

  // pipes: shape a value inside a path, "rows": "top_clients|pairs"
  const P = panel.pipe;
  // [{"a": 1}, {"b": 2}] or {"a": 1} -> [{key: "a", value: 1}, ...]
  P('pairs', v => Array.isArray(v) ? v.flatMap(o => Object.entries(o || {}).map(([key, value]) => ({ key, value }))) : Object.entries(v || {}).map(([key, value]) => ({ key, value })));
  P('values', v => Object.values(v || {}));
  P('keys', v => Object.keys(v || {}));
  P('len', v => v == null ? 0 : v.length ?? Object.keys(v).length);
  P('sum', (v, f) => (v || []).reduce((a, x) => a + (Number(f ? panel.get(x, f) : x) || 0), 0));
  P('max', (v, f) => Math.max(...(v || []).map(x => Number(f ? panel.get(x, f) : x) || 0)));
  P('first', v => Array.isArray(v) ? v[0] : v);
  P('last', v => Array.isArray(v) ? v[v.length - 1] : v);
  P('reverse', v => Array.isArray(v) ? [...v].reverse() : v);
  P('take', (v, k) => Array.isArray(v) ? v.slice(0, Number(k)) : v);
  P('where', (v, expr) => Array.isArray(v) ? v.filter(x => panel.test(expr.replace(/;/g, ':'), x)) : v);
  P('sort', (v, f, dir) => Array.isArray(v) ? [...v].sort((a, b) => { const x = panel.get(a, f), y = panel.get(b, f); return (x > y ? 1 : x < y ? -1 : 0) * (dir === 'desc' ? -1 : 1); }) : v);
  P('pluck', (v, f) => Array.isArray(v) ? v.map(x => panel.get(x, f)) : v);
  P('index', v => Array.isArray(v) ? v.map((x, i) => ({ i, value: x, ...(typeof x === 'object' ? x : {}) })) : v);
  P('count', (v, f, val) => (v || []).filter(x => String(panel.get(x, f)) === String(val)).length);
})();
