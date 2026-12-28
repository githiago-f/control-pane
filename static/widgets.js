'use strict';
// Built-in widgets. Each is panel.widget(type, (node, cfg, ctx) => ({update(data), error(err)})).
// A config layer adds its own the same way in widgets/<name>.js (listed in panel.json
// "scripts"). cfg is the widget's JSON; ctx has tpl/get/test/run/subscribe/... (core.js).

(() => {
  const W = panel.widget, { el, setText } = panel;
  const isObj = v => v && typeof v === 'object' && !Array.isArray(v);
  const rowsOf = (data, path) => { const v = path ? panel.get(data, path) : data; return Array.isArray(v) ? v : v == null ? [] : isObj(v) ? [v] : [v]; };
  const classes = (rules, data) => (rules || []).filter(([expr]) => panel.test(expr, data)).map(([, c]) => c).join(' ');
  // the nearest box's tool area, for filters and toggles
  const toolSlot = ctx => { for (let c = ctx; c; c = c.parent) if (c.tools) return c.tools; return null; };

  // ---------------------------------------------------------------- drawing
  function surface(cv) {
    const w = cv.clientWidth, h = cv.clientHeight, dpr = devicePixelRatio || 1;
    if (!w || !h) return null;
    const pw = Math.round(w * dpr), ph = Math.round(h * dpr);
    if (cv.width !== pw || cv.height !== ph) { cv.width = pw; cv.height = ph; }
    const c = cv.getContext('2d');
    c.setTransform(dpr, 0, 0, dpr, 0, 0);
    c.clearRect(0, 0, w, h);
    return { c, w, h };
  }
  const redraw = new Set();
  new ResizeObserver(() => { for (const f of redraw) f(); }).observe(document.documentElement);
  const onResize = (ctx, f) => { redraw.add(f); ctx.onDestroy(() => redraw.delete(f)); };
  panel.draw = { surface, onResize }; // for board.js and widgets of other layers

  // btop's braille graph: one column of dots per sample, newest at the right, coloured by height
  const PITCH = 4, DOT = 2.6;
  function braille(cv, data, max, grad) {
    const s = surface(cv);
    if (!s) return;
    const cols = Math.floor(s.w / PITCH), rows = Math.floor(s.h / PITCH);
    for (let y = 0; y < rows; y++) {
      const line = new Path2D(), py = s.h - (y + 1) * PITCH + (PITCH - DOT) / 2;
      for (let x = 0; x < cols; x++) {
        const v = data[data.length - cols + x];
        if (v == null) continue;
        const dots = v <= 0 ? 0 : Math.max(1, Math.round(Math.min(v / max, 1) * rows));
        if (y < dots || y === 0) line.rect(x * PITCH, py, DOT, DOT);
      }
      s.c.fillStyle = grad[Math.round(y / Math.max(rows - 1, 1) * 100)];
      s.c.fill(line);
    }
  }
  // ■■■■■□□□
  function blocks(cv, pct, grad) {
    const s = surface(cv);
    if (!s) return;
    const n = Math.max(1, Math.floor((s.w + 2) / 8)), on = pct > 0 ? Math.max(1, Math.round(Math.min(pct, 100) / 100 * n)) : 0;
    for (let i = 0; i < n; i++) {
      s.c.fillStyle = i < on ? grad[Math.round(i / Math.max(n - 1, 1) * 100)] : panel.css('--s0');
      s.c.fillRect(i * 8, 0, 6, s.h);
    }
  }

  // ---------------------------------------------------------------- box: a btop frame
  // {"type":"box","title":"cpu","color":"mauve","note":"{temp|deg}","layout":"row"|{"columns":"1fr 300px"},"children":[...]}
  W('box', (node, w, ctx) => {
    node.classList.add('box');
    node.style.setProperty('--c', ctx.color(w.color || 's2'));
    const title = el('h2', {}, w.title || ''), note = el('span', { class: 'note-text' }), tools = el('span', { class: 'tools' });
    const body = el('div', { class: 'box-body' });
    const L = w.layout || 'column';
    if (typeof L === 'string') body.classList.add('flow-' + L);
    else {
      body.classList.add('flow-grid');
      if (L.columns) body.style.gridTemplateColumns = L.columns;
      if (L.rows) body.style.gridTemplateRows = L.rows;
      if (L.areas) body.style.gridTemplateAreas = L.areas.map(a => '"' + a + '"').join(' ');
    }
    node.append(title, el('span', { class: 'note' }, tools, note), body);
    const inner = ctx.child(body);
    inner.tools = tools;
    for (const c of w.children || []) {
      const child = c.source || !w.source ? c : { ...c, source: w.source, params: w.params, every: w.every };
      body.append(ctx.build(child, inner));
    }
    return { update: d => { setText(note, ctx.tpl(w.note, d)); if (w.title?.includes('{')) setText(title, ctx.tpl(w.title, d)); } };
  });

  // group: children without a frame. {"type":"group","class":"inset","children":[...]}
  W('group', (node, w, ctx) => {
    if (w.layout?.columns) { node.style.display = 'grid'; node.style.gridTemplateColumns = w.layout.columns; node.style.gap = '8px 14px'; }
    else { node.style.display = 'flex'; node.style.flexDirection = w.layout === 'row' ? 'row' : 'column'; node.style.gap = '6px'; }
    const inner = ctx.child(node);
    for (const c of w.children || []) node.append(ctx.build(c.source || !w.source ? c : { ...c, source: w.source, params: w.params, every: w.every }, inner));
  });
  // repeat: the children once per row, kept by key. {"type":"repeat","rows":"mounts","key":"{device}","children":[...]}
  W('repeat', (node, w, ctx) => {
    const have = new Map();
    return {
      update: d => {
        const rows = rowsOf(d, w.rows), seen = new Set();
        let at = node.firstChild;
        rows.forEach((r, i) => {
          const k = w.key ? ctx.tpl(w.key, r) : String(i);
          seen.add(k);
          let item = have.get(k);
          if (!item) {
            const n = el('div', { class: 'repeat-item' }), c = ctx.child(n, r);
            item = { n, c, kids: (w.children || []).map(ch => { const x = ctx.build(ch, c); n.append(x); return x; }) };
            have.set(k, item);
          }
          if (item.n === at) at = at.nextSibling; else node.insertBefore(item.n, at);
          for (const x of item.kids) x._deliver?.(r);
        });
        for (const [k, item] of have) if (!seen.has(k)) { item.n.remove(); item.c.destroy(); have.delete(k); }
      },
    };
  });

  // ---------------------------------------------------------------- text, stat, pre, image
  W('text', (node, w, ctx) => {
    const p = el('p', { class: w.dim ? 'dim' : '' });
    node.append(p);
    const set = d => setText(p, ctx.tpl(w.text, d));
    set(ctx.scope || {});
    return { update: set };
  });
  // {"type":"stat","label":"queries today","value":"{num_dns_queries|num}","sub":"{x} blocked"}
  W('stat', (node, w, ctx) => {
    const v = el('b'), l = el('span', { class: 'dim' }), s = el('span', { class: 'dim' });
    node.append(l, v, s);
    return { update: d => { setText(l, ctx.tpl(w.label, d)); setText(v, ctx.tpl(w.value, d)); setText(s, ctx.tpl(w.sub, d)); v.className = classes(w.class, d); } };
  });
  W('pre', (node, w, ctx) => {
    const p = el('pre', { tabIndex: 0 });
    node.append(p);
    return { update: d => setText(p, ctx.tpl(w.value || '{.}', d)) };
  });
  // an SVG text or a data:image URL; never anything a browser would run
  W('image', (node, w, ctx) => {
    const img = el('img', { alt: w.alt || '' });
    node.append(img);
    return {
      update: d => {
        const v = String(panel.get(d, w.value) ?? '').trim();
        if (v.startsWith('<svg') || v.startsWith('<?xml')) img.src = 'data:image/svg+xml;base64,' + btoa(unescape(encodeURIComponent(v)));
        else if (/^data:image\/(png|jpeg|gif|webp);base64,/.test(v)) img.src = v;
        else img.removeAttribute('src');
      },
    };
  });
  // {"type":"download","label":"download {name}.conf","value":"conf","filename":"{name}.conf"}
  W('download', (node, w, ctx) => {
    let d = {};
    const b = el('button', {
      onclick: () => {
        const url = URL.createObjectURL(new Blob([String(panel.get(d, w.value) ?? '')], { type: w.mime || 'text/plain' }));
        const a = el('a', { href: url, download: ctx.tpl(w.filename || 'download.txt', d) });
        document.body.append(a); a.click(); a.remove();
        setTimeout(() => URL.revokeObjectURL(url), 1000);
      },
    });
    node.append(b);
    return { update: x => { d = x; setText(b, ctx.tpl(w.label || 'download', d)); } };
  });

  // ---------------------------------------------------------------- buttons
  // {"type":"button","label":"restart","action":"container","params":{"id":"{id}","action":"restart"},
  //  "confirm":"Restart {name}?","danger":true,"when":"state == running","key":"r"}
  // or "open": {"title": "...", "widgets": [...]} for a dialog of widgets
  function press(b, scope, ctx) {
    if (b.open) return ctx.openWidgets(ctx.tpl(b.open.title || b.label, scope), b.open.widgets, scope, b.open.wide !== false);
    if (b.action) return ctx.run(b.action, scope, b).then(out => { if (out && b.close) document.getElementById('dialog').close(); return out; });
  }
  W('button', (node, w, ctx) => {
    let scope = ctx.scope || {};
    const btn = el('button', { class: w.danger ? 'danger' : w.primary ? 'primary' : '', onclick: () => press(w, scope, ctx) });
    node.append(btn);
    const set = d => { scope = d ?? {}; setText(btn, ctx.tpl(w.label, scope)); btn.hidden = !panel.test(w.when, scope); };
    set(scope);
    if (w.key) ctx.onDestroy(panel.keys(e => e.key === w.key && !btn.hidden ? (press(w, scope, ctx), true) : false));
    return { update: set };
  });
  W('buttons', (node, w, ctx) => {
    node.classList.add('row');
    const kids = (w.items || []).map(b => ctx.build({ type: 'button', ...b }, ctx.child(node, ctx.scope)));
    node.append(...kids);
    return { update: d => { for (const k of kids) k._deliver(d); } }; // so "when" and labels see the box's data
  });

  // ---------------------------------------------------------------- lines and meters
  // {"type":"lines","rows":"ifaces|where:up","label":"{name}","value":"↓ {in|rate}"}
  // or "items": [{"label":"load avg","value":"{load|join: }"}]
  W('lines', (node, w, ctx) => {
    const pool = [];
    return {
      update: d => {
        const items = w.items ? w.items.filter(it => panel.test(it.when, d)).map(it => ({ it, d })) : rowsOf(d, w.rows).map((r, i) => ({ it: w, d: isObj(r) ? { ...r, _i: i } : { value: r, _i: i } }));
        while (pool.length < items.length) { const l = el('span'), v = el('span', { class: 'dim' }); const n = el('div', { class: 'line' }, l, v); pool.push({ n, l, v }); node.append(n); }
        pool.forEach((p, i) => {
          p.n.hidden = i >= items.length;
          if (p.n.hidden) return;
          const { it, d: x } = items[i];
          setText(p.l, ctx.tpl(it.label, x)); setText(p.v, ctx.tpl(it.value, x));
          p.v.className = it.class ? classes(it.class, x) : 'dim';
          if (it.title) p.n.title = ctx.tpl(it.title, x);
        });
      },
    };
  });
  // {"type":"meters","items":[{"label":"CPU","value":"cpu","text":"{cpu|pct}","gradient":"cpu"}]}
  // or "rows":"cores", "label":"C{_i}", "value":".", "max":100
  W('meters', (node, w, ctx) => {
    if (w.labelWidth) node.style.setProperty('--lw', w.labelWidth);
    if (w.valueWidth) node.style.setProperty('--vw', w.valueWidth);
    const pool = [];
    return {
      update: d => {
        const items = w.items ? w.items.filter(it => panel.test(it.when, d)).map(it => ({ it, d })) : rowsOf(d, w.rows).map((r, i) => ({ it: w, d: isObj(r) ? { ...r, _i: i } : { value: r, _i: i } }));
        while (pool.length < items.length) {
          const name = el('span'), cv = el('canvas'), val = el('b');
          const p = { n: el('div', { class: 'meter' }, name, cv, val), name, cv, val };
          onResize(ctx, () => p.draw?.());
          pool.push(p); node.append(p.n);
        }
        pool.forEach((p, i) => {
          p.n.hidden = i >= items.length;
          if (p.n.hidden) return;
          const { it, d: x } = items[i];
          const v = Number(panel.get(x, it.value ?? (w.rows ? 'value' : '.'))) || 0, max = panel.num(it.max ?? w.max ?? 100, x) || 100;
          const pct = 100 * v / max, grad = ctx.gradient(it.gradient || w.gradient || 'default');
          setText(p.name, ctx.tpl(it.label, x));
          setText(p.val, ctx.tpl(it.text ?? w.text ?? '{' + (it.value ?? 'value') + '|pct}', x));
          p.val.className = pct >= (it.warn ?? w.warn ?? 90) ? 'bad' : '';
          if (it.title) p.n.title = ctx.tpl(it.title, x);
          p.draw = () => blocks(p.cv, pct, grad);
          p.draw();
        });
      },
    };
  });
  // horizontal bars, for top-N lists: {"type":"bars","rows":"top_clients|pairs","label":"{key}","value":"value","text":"{value|num}"}
  W('bars', (node, w, ctx) => {
    const pool = [];
    return {
      update: d => {
        const rows = rowsOf(d, w.rows).slice(0, w.limit || 10), vals = rows.map(r => Number(panel.get(r, w.value)) || 0);
        const max = panel.num(w.max, d) || Math.max(1, ...vals);
        while (pool.length < rows.length) { const l = el('span'), b = el('i'), t = el('b'); const n = el('div', { class: 'bar' }, l, el('span', { class: 'track' }, b), t); pool.push({ n, l, b, t }); node.append(n); }
        pool.forEach((p, i) => {
          p.n.hidden = i >= rows.length;
          if (p.n.hidden) return;
          setText(p.l, ctx.tpl(w.label, rows[i])); setText(p.t, ctx.tpl(w.text || '{' + w.value + '}', rows[i]));
          p.b.style.width = (100 * vals[i] / max).toFixed(1) + '%';
          p.b.style.background = ctx.color(w.color);
        });
        node.classList.toggle('empty', !rows.length);
        if (!rows.length) node.dataset.empty = w.empty || 'nothing yet';
      },
    };
  });

  // ---------------------------------------------------------------- live graph
  // {"type":"braille","value":"cpu","max":100,"gradient":"cpu","seed":{"source":"history","series":"cpu"}}
  W('braille', (node, w, ctx) => {
    const label = w.label ? el('span', { class: 'glabel' }) : null, cv = el('canvas', { role: 'img', 'aria-label': w.title || w.value });
    node.append(...[label, cv].filter(Boolean));
    const keep = w.keep || 1000, trace = [];
    let last;
    const draw = () => {
      const n = Math.floor(cv.clientWidth / PITCH) || 1;
      let max = panel.num(w.max, last);
      if (!max || w.max === 'auto') max = Math.max(panel.num(w.min, last) || 1, ...trace.slice(-n).filter(v => v != null));
      braille(cv, trace, max, ctx.gradient(w.gradient || 'default'));
    };
    onResize(ctx, draw);
    if (w.seed) ctx.fetch(w.seed.source, { range: w.seed.range || '1h', series: w.seed.series })
      .then(h => { trace.unshift(...(h.series[w.seed.series] || []).slice(-keep)); draw(); }).catch(() => {});
    return {
      update: d => {
        last = d;
        trace.push(Number(panel.get(d, w.value)) || 0);
        if (trace.length > keep) trace.shift();
        if (label) setText(label, ctx.tpl(w.label, d));
        draw();
      },
    };
  });

  // ---------------------------------------------------------------- table
  // see README: columns, sort, filter, tree, toggles, buttons (per row), selected (footer
  // buttons for the selected row, with keys), open (Enter / double click), count, keys
  const memo = new Map(); // sort and toggles survive tab switches
  W('table', (node, w, ctx) => {
    const id = w.id || JSON.stringify(w.columns.map(c => c.label));
    const st = memo.get(id) || { sort: w.sort, desc: w.desc ?? true, filter: '', tree: false, sel: null, toggles: {} };
    memo.set(id, st);
    const cols = w.columns.filter(c => c.label != null);
    let rows = [], shown = [], data;

    const head = el('tr'), body = el('tbody'), scroll = el('div', { class: 'scroll', tabIndex: w.keys ? 0 : null }, el('table', {}, el('thead', {}, head), body));
    const count = el('span', { class: 'dim' }), foot = el('div', { class: 'foot' });
    node.append(scroll);
    cols.forEach(c => head.append(el('th', { class: (c.align === 'right' ? 'r ' : '') + (c.narrow === false ? 'opt' : '') + (c.grow ? ' grow' : '') + (c.narrow === true ? ' keep' : ''), scope: 'col' },
      c.sort ? el('button', { onclick: () => sortBy(c.sort), title: c.help || '' }, c.label) : c.label)));

    // tools: filter, toggles, tree
    const slot = toolSlot(ctx) || node.insertBefore(el('div', { class: 'tools row' }), scroll);
    const filter = w.filter ? el('input', { type: 'search', placeholder: 'f filter', 'aria-label': 'Filter', autocomplete: 'off', spellcheck: false, value: st.filter,
      oninput: e => { st.filter = e.target.value; render(); } }) : null;
    const toggle = (label, on, flip) => { const b = el('button', { 'aria-pressed': on, onclick: () => { flip(); b.setAttribute('aria-pressed', b.getAttribute('aria-pressed') !== 'true'); render(); } }, label); return b; };
    const tools = [filter,
      w.tree ? toggle('tree', st.tree, () => { st.tree = !st.tree; }) : null,
      ...(w.toggles || []).map((t, i) => toggle(t.label, !!st.toggles[i], () => { st.toggles[i] = !st.toggles[i]; }))].filter(Boolean);
    slot.append(...tools);
    ctx.onDestroy(() => tools.forEach(t => t.remove()));

    // footer: buttons for the selected row
    const sel = (w.selected || []).map(b => ({ b, n: el('button', { class: b.danger ? 'danger' : '', onclick: () => current() && press(b, current(), ctx) }, b.label) }));
    if (sel.length || w.count) { foot.append(...sel.map(s => s.n), el('span', { class: 'spacer' }), count); node.append(foot); }

    function sortBy(key) {
      if (st.sort === key) st.desc = !st.desc;
      else { st.sort = key; st.desc = !(w.columns.find(c => c.sort === key)?.asc); }
      render();
    }
    const keyOf = r => w.key ? ctx.tpl(w.key, r) : JSON.stringify(r);
    const current = () => shown.find(r => keyOf(r) === st.sel);

    function arrange(list) {
      const f = st.filter.toLowerCase();
      list = list.filter(r => (w.toggles || []).every((t, i) => st.toggles[i] || !panel.test(t.hide, r)));
      if (f) list = list.filter(r => ctx.tpl(w.filter === true ? cols.map(c => c.value).join(' ') : w.filter, r).toLowerCase().includes(f));
      if (st.sort) {
        const dir = st.desc ? -1 : 1;
        list.sort((a, b) => {
          const x = panel.get(a, st.sort), y = panel.get(b, st.sort);
          return (typeof x === 'number' && typeof y === 'number' ? x - y : String(x ?? '').localeCompare(String(y ?? ''))) * dir;
        });
      }
      for (const r of list) r._prefix = '';
      if (!st.tree || !w.tree) return list;
      const idk = w.tree.id, pk = w.tree.parent, ids = new Set(list.map(r => r[idk])), kids = new Map(), out = [];
      for (const r of list) { const k = ids.has(r[pk]) && r[pk] !== r[idk] ? r[pk] : null; if (!kids.has(k)) kids.set(k, []); kids.get(k).push(r); }
      (function walk(k, indent, top) {
        const c = kids.get(k) || [];
        c.forEach((r, i) => {
          const end = i === c.length - 1;
          r._prefix = top ? '' : indent + (end ? '└─ ' : '├─ ');
          out.push(r);
          walk(r[idk], top ? '' : indent + (end ? '   ' : '│  '), false);
        });
      })(null, '', true);
      return out;
    }

    const pool = [];
    function render() {
      if (!data) return;
      const all = rowsOf(data, w.rows).map(r => isObj(r) ? r : { value: r });
      shown = arrange(all);
      while (pool.length < shown.length) {
        const i = pool.length, tds = cols.map(c => el('td', {}));
        const btns = (w.buttons || []).map(b => ({ b, n: el('button', { class: b.danger ? 'danger' : '', onclick: () => press(b, shown[i], ctx) }) }));
        if (w.buttons) tds.push(el('td', {}, el('div', { class: 'acts' }, ...btns.map(x => x.n))));
        const tr = el('tr', { onclick: () => select(i), ondblclick: () => openRow() }, ...tds);
        pool.push({ tr, tds, btns });
      }
      while (body.children.length < shown.length) body.append(pool[body.children.length].tr);
      while (body.children.length > shown.length) body.lastChild.remove();
      shown.forEach((r, i) => {
        const p = pool[i];
        cols.forEach((c, k) => {
          setText(p.tds[k], (c.tree ? r._prefix : '') + ctx.tpl(c.value, r));
          p.tds[k].className = (c.align === 'right' ? 'r ' : '') + (c.narrow === false ? 'opt ' : '') + (c.grow ? 'grow ' : '') + (c.narrow === true ? 'keep ' : '') + (c.tree ? 'tree ' : '') + classes(c.class, r);
          if (c.title) p.tds[k].title = ctx.tpl(c.title, r);
        });
        for (const { b, n } of p.btns) { setText(n, ctx.tpl(b.label, r)); n.hidden = !panel.test(b.when, r); }
        p.tr.className = keyOf(r) === st.sel ? 'sel' : '';
      });
      if (!shown.length && w.empty) body.replaceChildren(el('tr', {}, el('td', { class: 'empty', colSpan: cols.length + 1 }, ctx.tpl(w.empty, data))));
      cols.forEach((c, i) => {
        const th = head.children[i], on = c.sort && c.sort === st.sort;
        if (on) th.setAttribute('aria-sort', st.desc ? 'descending' : 'ascending'); else th.removeAttribute('aria-sort');
        if (c.sort) setText(th.firstChild, c.label + (on ? (st.desc ? ' ↓' : ' ↑') : ''));
      });
      const cur = current();
      for (const s of sel) { s.n.disabled = !cur || !panel.test(s.b.when, cur); setText(s.n, ctx.tpl(s.b.label, cur || {})); }
      setText(count, ctx.tpl(w.count || '', { shown: shown.length, total: all.length, filtered: !!st.filter, selected: cur || {} }));
    }
    function select(i) {
      if (!w.selected && !w.open) return;
      if (!shown.length) return;
      st.sel = keyOf(shown[Math.max(0, Math.min(i, shown.length - 1))]);
      render();
    }
    function move(by) {
      const i = shown.findIndex(r => keyOf(r) === st.sel);
      select(i < 0 ? 0 : i + by);
      const tr = body.querySelector('tr.sel');
      if (!tr) return;
      const top = head.offsetHeight;
      if (tr.offsetTop - top < scroll.scrollTop) scroll.scrollTop = tr.offsetTop - top;
      else if (tr.offsetTop + tr.offsetHeight > scroll.scrollTop + scroll.clientHeight) scroll.scrollTop = tr.offsetTop + tr.offsetHeight - scroll.clientHeight;
    }
    const openRow = () => { const r = current(); if (r && w.open) press({ open: w.open }, r, ctx); };
    if (w.keys) {
      const side = by => () => { const s = cols.filter(c => c.sort); const i = s.findIndex(c => c.sort === st.sort); sortBy(s[(i + by + s.length) % s.length].sort); };
      const keys = {
        ArrowDown: () => move(1), j: () => move(1), ArrowUp: () => move(-1), PageDown: () => move(15), PageUp: () => move(-15), Home: () => move(-1e6), End: () => move(1e6),
        ArrowLeft: side(-1), ArrowRight: side(1), r: () => sortBy(st.sort), Enter: openRow,
        e: () => w.tree && tools.find(t => t.textContent === 'tree')?.click(),
        f: () => filter?.focus(), '/': () => filter?.focus(),
        Escape: () => { st.sel = null; st.filter = ''; if (filter) filter.value = ''; render(); },
      };
      for (const s of sel) if (s.b.key) keys[s.b.key] = () => s.n.disabled || s.n.click();
      ctx.onDestroy(panel.keys(e => keys[e.key] ? (keys[e.key](), true) : false));
    }
    return { update: d => { data = d; render(); } };
  });

  // ---------------------------------------------------------------- history charts
  // {"type":"history","source":"history","ranges":["15m","1h","6h","24h","7d"],"charts":[
  //   {"title":"memory","format":"bytes","binary":true,"max":{"source":"system","path":"mem.total"},
  //    "series":[{"name":"mem","label":"used"},{"name":"swap","label":"swap"}]}]}
  const RANGES = { '15m': '15 min', '1h': '1 hour', '6h': '6 hours', '24h': '24 hours', '7d': '7 days' };
  W('history', (node, w, ctx) => {
    let range = w.range || '1h', hist = null, hover = null;
    const bar = el('div', { class: 'ranges row', role: 'group', 'aria-label': 'Time range' }), grid = el('div', { class: 'charts' });
    node.append(bar, grid);
    for (const k of w.ranges || Object.keys(RANGES)) bar.append(el('button', { 'aria-pressed': k === range, onclick: e => { range = k; hover = null; for (const b of bar.children) b.setAttribute('aria-pressed', b === e.target); load(); } }, RANGES[k] || k));
    const LEFT = 62, points = () => hist ? (Object.values(hist.series)[0] || []).length || 1 : 1;
    const charts = w.charts.map(c => {
      const cv = el('canvas', { tabIndex: 0, role: 'img' }), tip = el('div', { class: 'tip', hidden: true }), legend = el('div', { class: 'legend' });
      const box = el('div', { class: 'box chart' }, el('h2', {}, c.title), legend, cv, tip);
      box.style.setProperty('--c', ctx.color(c.color || 's2'));
      grid.append(box);
      const ch = { c, cv, tip, legend, box };
      const at = e => { const r = cv.getBoundingClientRect(); hover = { ch, i: Math.round((e.clientX - r.left - LEFT) / (r.width - LEFT - 4) * (points() - 1)) }; draw(); };
      cv.addEventListener('pointermove', at); cv.addEventListener('pointerdown', at);
      const off = () => { hover = null; draw(); };
      cv.addEventListener('pointerleave', off); cv.addEventListener('blur', off);
      cv.addEventListener('keydown', e => {
        const d = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
        if (!d) return;
        e.preventDefault();
        hover = { ch, i: (hover?.ch === ch ? hover.i : points()) + d * Math.max(1, Math.round(points() / 100)) };
        draw();
      });
      return ch;
    });
    async function load() {
      grid.classList.add('loading');
      const want = range;
      try { const h = await ctx.fetch(w.source, { range: want }); if (want === range) hist = h; } catch (e) { ctx.toast(e.message, true); }
      grid.classList.remove('loading');
      draw();
    }
    const t = setInterval(() => { if (!document.hidden && !hover) load(); }, w.every || 10000);
    ctx.onDestroy(() => clearInterval(t));
    onResize(ctx, () => draw());
    load();

    function nice(v, binary) {
      if (!(v > 0)) return 1;
      const unit = binary ? 1024 ** Math.floor(Math.log(v) / Math.log(1024)) : 1, p = 10 ** Math.floor(Math.log10(v / unit));
      return unit * p * [1, 2, 4, 5, 10].find(m => v / unit <= m * p * 1.0001);
    }
    const fmt = (c, v) => v == null ? 'no data' : ctx.tpl('{v|' + (c.format || 'fixed:1') + '}', { v });
    function when(ms, full) {
      const d = new Date(ms), time = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false, ...(full && hist.step < 60000 ? { second: '2-digit' } : {}) });
      return full || range === '7d' ? d.toLocaleDateString([], { month: 'short', day: 'numeric' }) + (full ? ' ' + time : '') : time;
    }
    function draw() {
      if (!hist) return;
      const n = points();
      for (const ch of charts) {
        const { c, cv, tip, legend, box } = ch;
        const data = c.series.map(s => hist.series[s.name] || []), colors = c.series.map((s, i) => ctx.color(s.color, i));
        const has = data.some(d => d.some(v => v != null));
        if (c.hideEmpty) box.hidden = !has;
        const s = surface(cv);
        if (!s) continue;
        const g = s.c, top = 8, bottom = s.h - 20, wd = s.w - LEFT - 4;
        let peak = 0;
        for (const d of data) for (const v of d) if (v > peak) peak = v;
        const max = panel.num(c.max, null) || nice(Math.max(peak, panel.num(c.min, null) || 0, c.binary ? 1024 : 0), c.binary);
        const x = i => LEFT + i / Math.max(n - 1, 1) * wd, y = v => bottom - Math.min(v / max, 1) * (bottom - top);
        const ink = colors.map(col => col.startsWith('var(') ? panel.css(col.slice(4, -1)) : col);
        g.font = '11px ' + getComputedStyle(document.body).fontFamily;
        g.textBaseline = 'middle'; g.lineWidth = 1;
        for (const f of [0, .5, 1]) {
          g.strokeStyle = panel.css('--s0'); g.beginPath(); g.moveTo(LEFT, y(max * f)); g.lineTo(s.w - 4, y(max * f)); g.stroke();
          g.fillStyle = panel.css('--o2'); g.textAlign = 'right'; g.fillText(fmt(c, max * f), LEFT - 8, y(max * f));
        }
        const ticks = s.w < 420 ? 3 : 5;
        for (let t = 0; t < ticks; t++) {
          const i = Math.round(t / (ticks - 1) * (n - 1));
          g.textAlign = t === 0 ? 'left' : t === ticks - 1 ? 'right' : 'center';
          g.fillText(when(hist.start + i * hist.step), x(i), s.h - 7);
        }
        data.forEach((d, k) => {
          g.strokeStyle = g.fillStyle = ink[k]; g.lineWidth = 2; g.lineJoin = 'round'; g.beginPath();
          let pen = false;
          d.forEach((v, i) => {
            if (v == null) { pen = false; return; }
            if (!pen && d[i + 1] == null) g.rect(x(i) - .5, y(v) - .5, 1, 1);
            else if (pen) g.lineTo(x(i), y(v)); else g.moveTo(x(i), y(v));
            pen = true;
          });
          g.stroke();
        });
        const at = hover && Math.max(0, Math.min(hover.i, n - 1));
        if (hover) { // on every chart, so a spike can be matched across them
          g.strokeStyle = panel.css('--s2'); g.lineWidth = 1; g.beginPath(); g.moveTo(x(at), top); g.lineTo(x(at), bottom); g.stroke();
          data.forEach((d, k) => { if (d[at] == null) return; g.fillStyle = ink[k]; g.strokeStyle = panel.css('--base'); g.lineWidth = 2; g.beginPath(); g.arc(x(at), y(d[at]), 4, 0, 7); g.fill(); g.stroke(); });
        }
        const key = k => { const i = el('i', { class: 'key' }); i.style.setProperty('--k', colors[k]); return i; };
        const lastOf = d => d.findLast(v => v != null), maxOf = d => d.reduce((a, v) => v != null && (a == null || v > a) ? v : a, null);
        legend.replaceChildren(...(has ? data.map((d, k) => el('span', {}, data.length > 1 ? key(k) : null, data.length > 1 ? c.series[k].label + ' ' : 'now ', fmt(c, lastOf(d)), el('span', { class: 'dim' }, ' · peak ' + fmt(c, maxOf(d))))) : ['no data in this range yet']));
        cv.setAttribute('aria-label', c.title + ', last ' + (RANGES[range] || range) + ': ' + legend.textContent);
        tip.hidden = !(hover && hover.ch === ch);
        if (!tip.hidden) {
          tip.replaceChildren(el('div', { class: 'dim' }, when(hist.start + at * hist.step, true)), ...data.map((d, k) => el('div', {}, key(k), el('b', {}, fmt(c, d[at])), el('span', { class: 'dim' }, ' ' + (c.series[k].label || c.series[k].name)))));
          const px = x(at) + 12;
          tip.style.left = Math.max(4, px + 12 + tip.offsetWidth > s.w ? px - tip.offsetWidth - 12 : px + 12) + 'px';
        }
      }
    }
    return { manual: true };
  });

  // ---------------------------------------------------------------- logs
  // {"type":"log","source":"journal","params":{"unit":"{name}"},"every":3000}
  W('log', (node, w) => {
    const pre = el('pre', { tabIndex: 0, class: 'log' }, 'loading…');
    node.append(pre);
    let text = null;
    return {
      update: d => {
        const t = typeof d === 'string' ? d : Array.isArray(d) ? d.join('\n') : JSON.stringify(d, null, 2);
        if (t === text) return;
        const end = text === null || pre.scrollHeight - pre.scrollTop - pre.clientHeight < 30;
        text = t;
        pre.textContent = t || w.empty || 'no lines';
        if (end) pre.scrollTop = pre.scrollHeight; // follow, unless scrolled up to read
      },
      error: e => { if (text === null) pre.textContent = e.message; },
    };
  });

  // ---------------------------------------------------------------- key/value list
  // {"type":"fields","items":[{"label":"command","value":"{cmd}"}]}: a definition list
  W('fields', (node, w, ctx) => {
    const dl = el('dl');
    node.append(dl);
    return {
      update: d => dl.replaceChildren(...w.items.filter(it => panel.test(it.when, d)).flatMap(it => {
        const v = ctx.tpl(it.value, d);
        return v === '' && !it.always ? [] : [el('dt', {}, ctx.tpl(it.label, d)), el('dd', {}, v)];
      })),
    };
  });

  // ---------------------------------------------------------------- cards (sticky notes)
  // {"type":"cards","rows":"tasks","key":"{store}/{id}","title":"{title}","color":{"field":"status","map":{"todo":"yellow"}},
  //  "meta":["{id}","{project}"],"tags":["{store}","{priority}"],"body":"{description|clip:280}",
  //  "sections":[{"label":"decisões","list":"decisions"},{"label":"próximo passo","text":"{plan}","when":"!closed"}],
  //  "footer":"{tags|join: #}","right":"{updated|datetime}",
  //  "filters":[{"field":"closed","options":[{"label":"open","value":false},{"label":"done","value":true}]},{"field":"store","all":"all"}]}
  W('cards', (node, w, ctx) => {
    const bar = el('div', { class: 'row filters' }), board = el('div', { class: 'board' });
    node.append(bar, board);
    const pick = (w.filters || []).map(f => f.options ? f.options[0].value : null);
    let data;
    const render = () => {
      const all = rowsOf(data, w.rows);
      bar.replaceChildren(...(w.filters || []).flatMap((f, i) => {
        const opts = f.options || [...new Set(all.map(r => panel.get(r, f.field)))].sort().map(v => ({ label: String(v), value: v }));
        if (!f.options && opts.length < 2) return [];
        const list = f.options ? opts : [{ label: f.all || 'all', value: null }, ...opts];
        const btn = o => {
          const n = all.filter(r => (w.filters || []).every((g, j) => j === i || pick[j] == null || panel.get(r, g.field) === pick[j]) && (o.value == null || panel.get(r, f.field) === o.value)).length;
          return el('button', { 'aria-pressed': pick[i] === o.value, onclick: () => { pick[i] = o.value; render(); } }, o.label + ' (' + n + ')');
        };
        return [...(i ? [el('span', { class: 'sep' })] : []), ...list.map(btn)];
      }));
      const shown = all.filter(r => (w.filters || []).every((f, i) => pick[i] == null || panel.get(r, f.field) === pick[i]));
      board.replaceChildren(...shown.map(r => {
        const c = w.color ? (w.color.map || {})[panel.get(r, w.color.field)] || w.color.default : null;
        const card = el('article', { class: 'card ' + classes(w.class, r) });
        if (c) card.style.setProperty('--card', ctx.color(c));
        card.append(el('h3', {}, ctx.tpl(w.title, r)));
        card.append(el('div', { class: 'meta' }, ...(w.meta || []).map(m => ctx.tpl(m, r)).filter(Boolean).map((m, i) => el(i ? 'span' : 'b', {}, m)),
          ...(w.tags || []).map(m => ctx.tpl(m, r)).filter(Boolean).map(m => el('span', { class: 'tag' }, m))));
        const body = ctx.tpl(w.body, r);
        if (body) card.append(el('p', { class: 'desc' }, body));
        for (const s of w.sections || []) {
          if (!panel.test(s.when, r)) continue;
          if (s.list) { const l = rowsOf(r, s.list); if (l.length) card.append(el('div', { class: 'sec' }, s.label), el('ul', {}, ...l.map(x => el('li', {}, s.item ? ctx.tpl(s.item, x) : String(x))))); }
          else { const t = ctx.tpl(s.text, r); if (t) card.append(el('div', { class: 'sec' }, s.label), el('p', { class: 'desc' }, t)); }
        }
        card.append(el('div', { class: 'cfoot' }, el('span', {}, ctx.tpl(w.footer, r)), el('span', {}, ctx.tpl(w.right, r))));
        return card;
      }));
      if (!shown.length) board.append(el('p', { class: 'dim' }, ctx.tpl(w.empty || 'nothing here', data)));
    };
    return { update: d => { data = d; render(); } };
  });

  // ---------------------------------------------------------------- form
  // fields from a source, saved by one action whose map parameter receives the changes:
  // {"type":"form","rows":".","fields":{"name":"{key}","value":"value","secret":"secret","set":"set","readonly":"readonly"},
  //  "submit":{"action":"settings-save","values":"values","clear":"clear","label":"save"}}
  W('form', (node, w, ctx) => {
    const f = w.fields, form = el('form', { class: 'form' });
    node.append(form);
    let rows = [];
    form.addEventListener('submit', async e => {
      e.preventDefault();
      const values = {}, clear = [];
      for (const r of rows) {
        const input = form.elements['f_' + r.name], box = form.elements['c_' + r.name];
        if (!input || r.readonly) continue;
        if (box?.checked) clear.push(r.name);
        else if (r.secret ? input.value !== '' : input.value !== r.value) values[r.name] = input.value;
      }
      const params = { [w.submit.values || 'values']: values };
      if (w.submit.clear) params[w.submit.clear] = clear;
      if (await ctx.run(w.submit.action, {}, { ...w.submit, params })) form.dataset.saved = '1';
    });
    return {
      update: d => {
        if (form.contains(document.activeElement)) return; // do not overwrite what is being typed
        rows = rowsOf(d, w.rows).map(r => ({ name: ctx.tpl(f.name, r), value: String(panel.get(r, f.value) ?? ''), secret: !!panel.get(r, f.secret), set: !!panel.get(r, f.set), readonly: !!panel.get(r, f.readonly), hint: ctx.tpl(f.hint, r) }));
        form.replaceChildren(...rows.flatMap(r => {
          const input = el('input', { name: 'f_' + r.name, id: 'f_' + r.name, type: r.secret ? 'password' : 'text', autocomplete: 'off', readOnly: r.readonly, value: r.secret ? '' : r.value, placeholder: r.secret && r.set ? '••••••••' : '' });
          const note = r.secret ? ' — secret: ' + (r.set ? 'set, leave empty to keep' : 'not set') : r.readonly ? ' — read-only' : r.hint ? ' — ' + r.hint : '';
          return [el('label', { for: 'f_' + r.name }, r.name, el('span', { class: 'dim' }, note)),
            r.secret && r.set ? el('div', { class: 'row' }, input, el('label', { class: 'check' }, el('input', { type: 'checkbox', name: 'c_' + r.name }), 'clear')) : input];
        }), el('div', { class: 'row' }, el('button', { class: 'primary' }, w.submit.label || 'save')));
      },
    };
  });
})();
