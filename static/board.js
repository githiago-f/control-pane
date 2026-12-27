'use strict';
// The board: a page of cards the visitor builds by clicking (charts, values, the cards of
// modules), saved on the server as data. {"type":"board","board":"casa","lang":"pt"}
// Also the two controls that show the state of a series: "switch" and "slider".

(() => {
  const W = panel.widget, { el, setText } = panel, { surface, onResize } = panel.draw;

  // ---------------------------------------------------------------- texts
  const TEXT = {
    en: {
      chart: '+ chart', module: '+ module', edit: 'edit', done: 'done', undo: 'undo', data: 'data', export: 'export', import: 'import',
      cancel: 'cancel', close: 'close', save: 'save', add: 'add', remove: 'remove', duplicate: 'duplicate', before: 'move back', after: 'move forward', table: 'see as a table', tableShort: 'table',
      empty: 'Nothing here yet. Build a chart with “+ chart”, or turn a module on.', noData: 'no data in this period', never: 'nothing received yet', gone: 'this series does not exist (yet): {0}',
      moduleOff: 'the module “{0}” is off or has a mistake', moduleCard: 'the module “{0}” has no card “{1}”', noModules: 'Every card of the modules that are on is already here.',
      newChart: 'new chart', editCard: 'edit card', kind: 'type', title: 'title', series: 'series', filter: 'filter', color: 'colour', name: 'name in the legend', period: 'period', agg: 'each point is', bucket: 'one point every', auto: 'automatic',
      width: 'width', height: 'height', more: 'more options', unit: 'unit', decimals: 'decimals', min: 'minimum', max: 'maximum', preview: 'preview', pick: 'choose at least one series', noSeries: 'No series yet. Create a token in “data” and send the first measurement.',
      otherUnit: 'another unit: make another chart', otherKind: 'does not fit this type', full: 'this type takes {0} at most', minmax: 'the minimum must be below the maximum',
      types: { line: 'line', area: 'area', bars: 'bars', number: 'number', gauge: 'gauge', timeline: 'timeline' },
      ranges: { '1h': '1 hour', '6h': '6 hours', '24h': '24 hours', '7d': '7 days', '30d': '30 days', '1y': '1 year' },
      aggs: { avg: 'the average', min: 'the lowest', max: 'the highest', last: 'the last', sum: 'the sum', delta: 'the change (counters)' },
      buckets: { '1m': '1 min', '5m': '5 min', '15m': '15 min', '1h': '1 hour', '6h': '6 hours', '1d': '1 day', '7d': '1 week' },
      widths: ['small', 'medium', 'large', 'whole row'], heights: ['low', 'medium', 'tall'],
      on: 'on', off: 'off', ago: '{0} ago', now: 'now', time: 'time', peak: 'peak',
      seriesTitle: 'series received', col: 'name', last: 'last', when: 'when', from: 'from', del: 'delete', delAsk: 'Deletes everything kept of {0}. If the device keeps sending, it starts again from zero.',
      tokens: 'write tokens', tokensText: 'One for each device or script that sends measurements. A token only writes series that start with its name.', tokenName: 'device name (a-z, 0-9, _ and -)', create: 'create token', revoke: 'revoke', revokeAsk: '{0} can no longer send anything.', created: 'created', used: 'last use', points: 'points', notUsed: 'not since the panel started',
      tokenOnce: 'Copy it now: it is not shown again.', copy: 'copy', copied: 'copied', example: 'example', modules: 'modules', brokers: 'MQTT brokers', connected: 'connected', isOn: 'on', isOff: 'off', nothing: 'none',
      importTitle: 'import cards', importText: 'A file exported here. The cards are checked before anything changes.', replace: 'replace this page', append: 'add to this page', badFile: 'this is not a file of cards', saved: 'saved', stale: 'this page was changed in another window: showing the newest', undone: 'undone',
    },
    pt: {
      chart: '+ gráfico', module: '+ módulo', edit: 'editar', done: 'pronto', undo: 'desfazer', data: 'dados', export: 'exportar', import: 'importar',
      cancel: 'cancelar', close: 'fechar', save: 'salvar', add: 'adicionar', remove: 'remover', duplicate: 'duplicar', before: 'mover para trás', after: 'mover para a frente', table: 'ver como tabela', tableShort: 'tabela',
      empty: 'Nada aqui ainda. Monte um gráfico em “+ gráfico” ou ligue um módulo.', noData: 'sem dados neste período', never: 'nada recebido ainda', gone: 'esta série não existe (ainda): {0}',
      moduleOff: 'o módulo “{0}” está desligado ou tem um erro', moduleCard: 'o módulo “{0}” não tem o cartão “{1}”', noModules: 'Todos os cartões dos módulos ligados já estão aqui.',
      newChart: 'novo gráfico', editCard: 'editar cartão', kind: 'tipo', title: 'título', series: 'séries', filter: 'filtrar', color: 'cor', name: 'nome na legenda', period: 'período', agg: 'cada ponto é', bucket: 'um ponto a cada', auto: 'automático',
      width: 'largura', height: 'altura', more: 'mais opções', unit: 'unidade', decimals: 'casas decimais', min: 'mínimo', max: 'máximo', preview: 'prévia', pick: 'escolha pelo menos uma série', noSeries: 'Nenhuma série ainda. Crie um token em “dados” e envie a primeira medida.',
      otherUnit: 'outra unidade: faça outro gráfico', otherKind: 'não serve para este tipo', full: 'este tipo aceita no máximo {0}', minmax: 'o mínimo precisa ser menor que o máximo',
      types: { line: 'linha', area: 'área', bars: 'barras', number: 'número', gauge: 'medidor', timeline: 'linha do tempo' },
      ranges: { '1h': '1 hora', '6h': '6 horas', '24h': '24 horas', '7d': '7 dias', '30d': '30 dias', '1y': '1 ano' },
      aggs: { avg: 'a média', min: 'o menor valor', max: 'o maior valor', last: 'o último valor', sum: 'a soma', delta: 'a variação (contadores)' },
      buckets: { '1m': '1 min', '5m': '5 min', '15m': '15 min', '1h': '1 hora', '6h': '6 horas', '1d': '1 dia', '7d': '1 semana' },
      widths: ['pequena', 'média', 'grande', 'linha inteira'], heights: ['baixa', 'média', 'alta'],
      on: 'ligado', off: 'desligado', ago: 'há {0}', now: 'agora', time: 'hora', peak: 'pico',
      seriesTitle: 'séries recebidas', col: 'nome', last: 'último', when: 'quando', from: 'origem', del: 'apagar', delAsk: 'Apaga tudo o que foi guardado de {0}. Se o aparelho continuar enviando, ela recomeça do zero.',
      tokens: 'tokens de escrita', tokensText: 'Um para cada aparelho ou script que envia medidas. Um token só escreve séries que começam com o nome dele.', tokenName: 'nome do aparelho (a-z, 0-9, _ e -)', create: 'criar token', revoke: 'revogar', revokeAsk: '{0} não consegue mais enviar nada.', created: 'criado', used: 'último uso', points: 'pontos', notUsed: 'nenhum desde que o painel ligou',
      tokenOnce: 'Copie agora: ele não aparece de novo.', copy: 'copiar', copied: 'copiado', example: 'exemplo', modules: 'módulos', brokers: 'brokers MQTT', connected: 'conectado', isOn: 'ligado', isOff: 'desligado', nothing: 'nenhum',
      importTitle: 'importar cartões', importText: 'Um arquivo exportado aqui. Os cartões são conferidos antes de qualquer mudança.', replace: 'trocar esta página', append: 'somar a esta página', badFile: 'este não é um arquivo de cartões', saved: 'salvo', stale: 'esta página mudou em outra janela: mostrando a mais nova', undone: 'desfeito',
    },
  };
  const LOCALE = { en: undefined, pt: 'pt-BR' };
  const say = (s, ...a) => s.replace(/\{(\d)\}/g, (_, i) => a[i] ?? '');

  // ---------------------------------------------------------------- values
  const MOST = { line: 6, area: 6, bars: 4, timeline: 6, number: 1, gauge: 1 };
  const plotted = type => type === 'line' || type === 'area' || type === 'bars';
  const PALETTE = ['p1', 'p2', 'p3', 'p4', 'p5', 'p6'];
  const colorOf = (c, i = 0) => { const m = /^p([1-9])$/.exec(c || ''); return m ? panel.color(null, m[1] - 1) : panel.color(c || null, i); };
  const ink = c => c.startsWith('var(') ? panel.css(c.slice(4, -1)) : c;
  function nameOf(info, v, T) { // what a value of a timeline or a state is called
    const n = info?.names?.[String(v)];
    if (n) return n;
    return info?.kind !== 'state' && !info?.names && (v === 0 || v === 1) ? (v ? T.on : T.off) : String(v);
  }
  function num(v, unit, decimals, lang) {
    if (v == null) return '–';
    const a = Math.abs(v), d = decimals ?? (a >= 100 || Number.isInteger(v) ? 0 : a >= 10 ? 1 : 2);
    return v.toLocaleString(LOCALE[lang], { maximumFractionDigits: d, minimumFractionDigits: decimals ?? 0 }) + (unit ? (unit === '%' ? '' : '\u00a0') + unit : '');
  }
  const lastOf = (x, T, lang) => !x.last ? '–' : x.kind === 'state' || x.names ? nameOf(x, x.last.v, T) : num(x.last.v, x.unit, undefined, lang);
  function age(ms, T) {
    const s = Math.max(0, Math.round(ms / 1000));
    if (s < 15) return T.now;
    return say(T.ago, s < 60 ? s + ' s' : s < 3600 ? Math.round(s / 60) + ' min' : s < 172800 ? Math.round(s / 3600) + ' h' : Math.round(s / 86400) + ' d');
  }

  // ---------------------------------------------------------------- axes
  function ticksOf(lo, hi, n) {
    const raw = (hi - lo) / n || 1, p = 10 ** Math.floor(Math.log10(raw)), step = [1, 2, 2.5, 5, 10].find(m => raw <= m * p * 1.0001) * p;
    const a = Math.floor(lo / step + 1e-9) * step, out = [];
    for (let v = a; v < hi + step * .999; v += step) out.push(Math.abs(v) < step / 1e6 ? 0 : v);
    return { step, at: out };
  }
  const HOUR = 3600e3, DAY = 24 * HOUR;
  // round times (by the visitor's clock) from a to b, about n of them
  function timeTicks(a, b, n, lang) {
    const want = (b - a) / Math.max(1, n), out = [], d = new Date(a);
    const short = o => t => new Date(t).toLocaleString(LOCALE[lang], o);
    if (want > 20 * DAY) {
      const k = Math.ceil(want / (30 * DAY));
      for (let m = new Date(d.getFullYear(), d.getMonth() + 1, 1); m < b; m = new Date(m.getFullYear(), m.getMonth() + k, 1)) out.push(+m);
      return { at: out, text: short({ month: 'short' }) };
    }
    if (want > 12 * HOUR) {
      const k = [1, 2, 5, 7, 14].find(x => want <= x * DAY) || 14;
      for (let m = new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1); m < b; m = new Date(m.getFullYear(), m.getMonth(), m.getDate() + k)) out.push(+m);
      return { at: out, text: short({ day: '2-digit', month: '2-digit' }) };
    }
    const step = [5, 10, 15, 30, 60, 120, 180, 360, 720].map(x => x * 60e3).find(x => want <= x) || 12 * HOUR;
    const day = +new Date(d.getFullYear(), d.getMonth(), d.getDate());
    for (let t = day + Math.ceil((a - day) / step) * step; t < b; t += step) out.push(t);
    return { at: out, text: short({ hour: '2-digit', minute: '2-digit', hour12: false }) };
  }
  function moment(t, step, lang) {
    const day = { day: '2-digit', month: '2-digit' };
    return new Date(t).toLocaleString(LOCALE[lang], step >= DAY ? { weekday: 'short', ...day } : { ...day, hour: '2-digit', minute: '2-digit', hour12: false, ...(step < 60e3 ? { second: '2-digit' } : {}) });
  }

  // ---------------------------------------------------------------- one chart
  // env: {T, lang, catalog: Map(id -> info), onCatalog(fn)}. Loads only while it is visible.
  function chart(body, note, c, ctx, env) {
    const { T, lang } = env, info = s => env.catalog.get(s.id), series = c.series, one = series[0];
    const label = s => s.label || info(s)?.label || s.id;
    const unit = () => c.unit || info(one)?.unit || '';
    const show = (s, v) => v == null ? '–' : c.type === 'timeline' || info(s)?.kind === 'state' ? nameOf(info(s), v, T) : num(v, unit(), c.decimals, lang);
    let data = null, hover = null, seen = false, loadedAt = 0, dead = false;
    const cv = el('canvas', { role: 'img', tabIndex: plotted(c.type) || c.type === 'timeline' ? 0 : null }), tip = el('div', { class: 'tip', hidden: true });
    const legend = el('div', { class: 'legend' }), big = el('b', { class: 'big' }), sub = el('span', { class: 'dim' });
    const single = c.type === 'number' || c.type === 'gauge', live = single && (!c.agg || c.agg === 'last');
    if (single) body.append(big, sub, cv); else body.append(legend, cv, tip);
    body.classList.add('chart-' + c.type);

    async function load() {
      loadedAt = Date.now();
      const ask = { series: series.map(s => s.id).join(';'), range: c.range || '24h', agg: single ? 'avg' : c.agg || (c.type === 'timeline' ? 'last' : 'avg') };
      if (c.bucket && !single) ask.bucket = c.bucket;
      if (c.type === 'bars' && !c.bucket) ask.bucket = { '1h': '5m', '6h': '15m', '24h': '1h', '7d': '1d', '30d': '1d', '1y': '7d' }[ask.range];
      try {
        const [d, whole] = await Promise.all([ctx.fetch('series-data', ask), single && !live ? ctx.fetch('series-data', { ...ask, bucket: 'all', agg: c.agg }) : null]);
        if (dead) return;
        data = d;
        if (whole) data.value = whole.series[one.id][0];
        body.classList.remove('stale');
      } catch (e) { if (dead) return; body.classList.add('stale'); setText(single ? sub : legend, e.message); return; }
      draw();
    }
    const every = () => Math.min(5 * 60e3, Math.max(10e3, data?.step || 0));
    const due = () => { if (seen && !document.hidden && !hover && Date.now() - loadedAt >= every()) load(); };
    const watch = new IntersectionObserver(l => { seen = l[l.length - 1].isIntersecting; if (seen) { if (data) draw(); due(); } });
    watch.observe(body);
    const timer = setInterval(due, 5000);
    ctx.onDestroy(() => { dead = true; clearInterval(timer); watch.disconnect(); });
    onResize(ctx, () => seen && draw());
    env.onCatalog(ctx, () => { if (single) value(); else if (data && !hover) heads(); });

    // the box around the points: where time and values fall
    function plot(s, top, bottom) {
      const g = s.c, vals = series.flatMap(x => data.series[x.id] || []).filter(v => typeof v === 'number');
      if (!vals.length) return null;
      let lo = Math.min(...vals), hi = Math.max(...vals);
      if (c.type !== 'line' || lo >= 0 && lo < hi * .3) { lo = Math.min(0, lo); hi = Math.max(0, hi); }
      if (lo === hi) { const pad = Math.abs(lo) * .1 || 1; lo -= c.type === 'line' ? pad : 0; hi += pad; }
      lo = c.min ?? lo; hi = c.max ?? hi;
      if (hi <= lo) hi = lo + 1;
      const t = ticksOf(lo, hi, bottom - top > 150 ? 4 : 3), d = Math.max(0, Math.min(6, -Math.floor(Math.log10(t.step) + 1e-9) + (/^2\.?5/.test(String(t.step / 10 ** Math.floor(Math.log10(t.step)))) ? 1 : 0)));
      const a = c.min ?? t.at[0], b = c.max ?? t.at[t.at.length - 1];
      const text = v => num(v, unit(), d, lang), left = Math.ceil(Math.max(...t.at.map(v => g.measureText(text(v)).width))) + 10;
      const t0 = data.t[0], t1 = data.end, wd = s.w - left - 6;
      const x = ms => left + (ms - t0) / (t1 - t0) * wd, y = v => bottom - (Math.max(a, Math.min(b, v)) - a) / (b - a) * (bottom - top);
      g.lineWidth = 1; g.textAlign = 'right';
      for (const v of t.at) {
        if (v < a || v > b) continue;
        g.strokeStyle = panel.css(v === 0 ? '--s2' : '--s0'); g.beginPath(); g.moveTo(left, Math.round(y(v)) + .5); g.lineTo(s.w - 6, Math.round(y(v)) + .5); g.stroke();
        g.fillStyle = panel.css('--o2'); g.fillText(text(v), left - 7, y(v));
      }
      return { x, y, left, wd, t0, t1, base: y(Math.max(a, Math.min(b, 0))) };
    }
    function timeAxis(s, p, y) {
      const g = s.c, t = timeTicks(p.t0, p.t1, Math.floor(p.wd / 80), lang);
      g.fillStyle = panel.css('--o2'); g.textAlign = 'center';
      const shift = c.type === 'bars' && data.step >= DAY && t.text(data.t[0]).includes('/') ? data.step / 2 : 0; // a day's bar has its date under it
      for (const at of t.at) { const px = p.x(at + shift), w = g.measureText(t.text(at)).width / 2; if (px - w >= p.left - 4 && px + w <= s.w) g.fillText(t.text(at), px, y); }
    }
    const mid = i => (data.t[i] + (data.t[i + 1] ?? data.end)) / 2;
    const inks = () => series.map((x, i) => ink(colorOf(x.color, i)));

    function lines(s, p) {
      const g = s.c;
      inks().forEach((col, k) => {
        const pts = (data.series[series[k].id] || []).map((v, i) => [i, v]).filter(q => q[1] != null);
        if (!pts.length) return;
        // a device that reports every 10 min leaves empty buckets: only a longer silence is a gap
        const steps = pts.slice(1).map((q, i) => q[0] - pts[i][0]).sort((a, b) => a - b), most = 3 * (steps[Math.floor(steps.length / 2)] || 1);
        const runs = [];
        pts.forEach((q, i) => { if (!i || q[0] - pts[i - 1][0] > most) runs.push([]); runs[runs.length - 1].push([p.x(mid(q[0])), p.y(q[1])]); });
        g.strokeStyle = g.fillStyle = col; g.lineWidth = 2; g.lineJoin = g.lineCap = 'round';
        for (const r of runs) {
          if (r.length === 1) { g.beginPath(); g.arc(r[0][0], r[0][1], 2, 0, 7); g.fill(); continue; }
          g.beginPath(); r.forEach(([a, b], i) => i ? g.lineTo(a, b) : g.moveTo(a, b)); g.stroke();
          if (c.type === 'area' || single) { g.lineTo(r[r.length - 1][0], p.base); g.lineTo(r[0][0], p.base); g.globalAlpha = .12; g.fill(); g.globalAlpha = 1; }
        }
      });
    }
    function bars(s, p) {
      const g = s.c, n = data.t.length, slot = p.wd / n, k = series.length, w = Math.max(1, Math.min(24, (slot - Math.min(4, slot * .3)) / k - (k > 1 ? 1 : 0)));
      inks().forEach((col, j) => {
        g.fillStyle = col; g.beginPath();
        (data.series[series[j].id] || []).forEach((v, i) => {
          if (v == null) return;
          const x = p.x(mid(i)) - (k * (w + (k > 1 ? 1 : 0))) / 2 + j * (w + 1), y = p.y(v), r = Math.min(4, w / 2, Math.abs(y - p.base));
          if (y <= p.base) g.roundRect(x, y, w, p.base - y, [r, r, 0, 0]); else g.roundRect(x, p.base, w, y - p.base, [0, 0, r, r]);
        });
        g.fill();
      });
    }

    // a strip for each series; a value holds until the next one comes
    const STRIP = 24, ROW = 46;
    function strips() {
      return series.map(s => {
        const out = [], vals = data.series[s.id] || [], end = Math.min(data.end, Date.now());
        let cur = data.before[s.id] ?? null, from = data.t[0];
        const close = t => { if (cur != null && t > from) out.push({ v: cur, a: from, b: t }); };
        vals.forEach((v, i) => { if (v != null && v !== cur) { close(data.t[i]); cur = v; from = data.t[i]; } });
        close(end);
        return out;
      });
    }
    // a value keeps its colour: the order in which the series first had it, not what is in view
    function stateInk(s, v) {
      const i = info(s)?.kind === 'state' ? info(s).states.indexOf(v) : typeof v === 'number' && Number.isInteger(v) && v >= 0 ? v : 9;
      if (info(s)?.kind !== 'state' && v === 0) return panel.css('--s1');
      return i >= 0 && i < 6 ? ink(colorOf(PALETTE[info(s)?.kind === 'state' ? i : Math.max(0, i - 1)])) : panel.css('--s2');
    }
    function timeline(s) {
      const g = s.c, p = { left: 2, wd: s.w - 4, t0: data.t[0], t1: data.end };
      p.x = ms => p.left + (ms - p.t0) / (p.t1 - p.t0) * p.wd;
      strips().forEach((row, k) => {
        const y = k * ROW + 18;
        g.textAlign = 'left'; g.fillStyle = panel.css('--sub'); g.fillText(label(series[k]), 2, k * ROW + 8);
        g.fillStyle = panel.css('--s0'); g.fillRect(p.left, y, p.wd, STRIP);
        for (const seg of row) {
          const a = p.x(seg.a), w = Math.max(1, p.x(seg.b) - a - (p.x(seg.b) - a > 4 ? 2 : 0)), text = show(series[k], seg.v), bg = stateInk(series[k], seg.v);
          g.fillStyle = bg; g.fillRect(a, y, w, STRIP);
          if (g.measureText(text).width + 12 < w) { g.fillStyle = bg === panel.css('--s1') || bg === panel.css('--s2') ? panel.css('--text') : panel.css('--crust'); g.fillText(text, a + 6, y + STRIP / 2 + 1); }
        }
      });
      timeAxis(s, p, series.length * ROW + 6);
      return p;
    }

    function gauge(s) {
      const g = s.c, v = current(), lo = c.min ?? 0, hi = c.max ?? (unit() === '%' ? 100 : Math.max(1, ticksOf(0, Math.max(...(data?.series[one.id] || []).filter(x => typeof x === 'number'), Number(v) || 1), 2).at.at(-1)));
      const n = 40, r = Math.min(s.w / 2, s.h) - 14, cx = s.w / 2, cy = s.h - 6, f = Math.max(0, Math.min(1, ((Number(v) || 0) - lo) / (hi - lo)));
      const on = one.color || c.color ? ink(colorOf(one.color || c.color)) : ink(colorOf('p1'));
      for (let i = 0; i < n; i++) {
        const a = Math.PI * (1 + (i + .5) / n);
        g.strokeStyle = v != null && i / n < f ? on : panel.css('--s0'); g.lineWidth = Math.max(2, Math.PI * r / n * .62);
        g.beginPath(); g.moveTo(cx + Math.cos(a) * r * .8, cy + Math.sin(a) * r * .8); g.lineTo(cx + Math.cos(a) * r, cy + Math.sin(a) * r); g.stroke();
      }
      g.fillStyle = panel.css('--o2'); g.textAlign = 'left'; g.fillText(num(lo, '', undefined, lang), cx - r * .74, cy - 2);
      g.textAlign = 'right'; g.fillText(num(hi, '', undefined, lang), cx + r * .74, cy - 2);
    }
    const current = () => live ? info(one)?.last?.v : data?.value;
    function value() {
      const v = current(), last = info(one)?.last;
      setText(big, show(one, v));
      setText(sub, !info(one) ? say(T.gone, one.id) : !last ? T.never : live ? age(Date.now() - last.t, T) : T.aggs[c.agg] + ' · ' + T.ranges[c.range || '24h']);
      if (c.type === 'gauge') { const s = surface(cv); if (s) { font(s.c); gauge(s); } }
      cv.setAttribute('aria-label', (c.title || label(one)) + ': ' + big.textContent);
    }
    const key = col => { const i = el('i', { class: 'key' }); i.style.setProperty('--k', col); return i; };
    function heads() {
      const missing = series.filter(s => !info(s)).map(s => s.id), kids = [];
      if (c.type === 'timeline') {
        series.forEach(s => { const v = info(s)?.last; if (v) kids.push(el('span', {}, series.length > 1 ? label(s) + ': ' : '', show(s, v.v), el('span', { class: 'dim' }, ' · ' + age(Date.now() - v.t, T)))); });
        strips().forEach((row, k) => { // what each colour is, for the pieces too thin to say it
          const is = new Map(row.map(q => [show(series[k], q.v), stateInk(series[k], q.v)]));
          if (is.size > 1) kids.push(el('span', { class: 'keys' }, series.length > 1 ? label(series[k]) + ':' : null, ...[...is].slice(0, 8).map(([t, col]) => el('span', {}, key(col), t))));
        });
      } else {
        series.forEach((s, i) => {
          const vals = (data.series[s.id] || []).filter(v => typeof v === 'number');
          if (vals.length) kids.push(el('span', {}, series.length > 1 ? key(colorOf(s.color, i)) : null, series.length > 1 ? label(s) + ' ' : '', num(vals[vals.length - 1], unit(), c.decimals, lang), el('span', { class: 'dim' }, ' · ' + T.peak + ' ' + num(Math.max(...vals), unit(), c.decimals, lang))));
        });
      }
      if (missing.length) kids.push(el('span', { class: 'warn' }, say(T.gone, missing.join(', '))));
      legend.replaceChildren(...(kids.length ? kids : [el('span', { class: 'dim' }, T.noData)]));
      cv.setAttribute('aria-label', (c.title || series.map(label).join(', ')) + ', ' + T.ranges[c.range || '24h'] + ': ' + legend.textContent);
    }
    const font = g => { g.font = '11px ' + getComputedStyle(document.body).fontFamily; g.textBaseline = 'middle'; };
    let p = null;
    function draw() {
      if (dead) return;
      if (single) { value(); if (c.type === 'gauge' || !data) return; }
      if (!data) return;
      if (c.type === 'timeline') cv.style.height = series.length * ROW + 14 + 'px';
      const s = surface(cv);
      if (!s) return;
      font(s.c);
      if (c.type === 'number') { // the shape of the period, without axes
        const vals = (data.series[one.id] || []).filter(v => typeof v === 'number');
        if (vals.length < 2) return;
        const lo = Math.min(...vals), hi = Math.max(...vals);
        lines(s, { x: ms => 2 + (ms - data.t[0]) / (data.end - data.t[0]) * (s.w - 4), y: v => hi === lo ? s.h / 2 : s.h - 3 - (v - lo) / (hi - lo) * (s.h - 6), base: s.h });
        return;
      }
      heads();
      if (c.type === 'timeline') p = timeline(s);
      else {
        p = plot(s, 8, s.h - 22);
        if (!p) { tip.hidden = true; return; }
        timeAxis(s, p, s.h - 8);
        if (c.type === 'bars') bars(s, p); else lines(s, p);
      }
      pointed(s);
    }
    function pointed(s) {
      tip.hidden = hover == null || !p;
      if (tip.hidden) return;
      const n = data.t.length, i = hover = Math.max(0, Math.min(n - 1, hover)), g = s.c, x = p.x(mid(i));
      const tall = c.type === 'timeline' ? series.length * ROW - 4 : s.h - 22;
      g.strokeStyle = panel.css('--o1'); g.lineWidth = 1; g.beginPath(); g.moveTo(x, 8); g.lineTo(x, tall); g.stroke();
      const held = c.type === 'timeline' ? strips().map(r => r.find(q => q.a <= mid(i) && mid(i) < q.b)?.v) : null;
      const vals = series.map((q, k) => held ? held[k] : data.series[q.id]?.[i]);
      if (!held && c.type !== 'bars') inks().forEach((col, k) => { if (vals[k] == null) return; g.fillStyle = col; g.strokeStyle = panel.css('--base'); g.lineWidth = 2; g.beginPath(); g.arc(x, p.y(vals[k]), 4, 0, 7); g.fill(); g.stroke(); });
      tip.replaceChildren(el('div', { class: 'dim' }, moment(data.t[i], data.step, lang)), ...series.map((q, k) => el('div', {}, held ? null : key(colorOf(q.color, k)), el('b', {}, show(q, vals[k])), el('span', { class: 'dim' }, ' ' + label(q)))));
      tip.style.top = cv.offsetTop + 6 + 'px';
      const w = tip.offsetWidth, px = cv.offsetLeft + x;
      tip.style.left = Math.max(2, px + 14 + w > cv.offsetLeft + s.w ? px - w - 14 : px + 14) + 'px';
    }
    if (!single) {
      const at = e => { if (!data || !p) return; const r = cv.getBoundingClientRect(), ms = p.t0 + (e.clientX - r.left - p.left) / p.wd * (p.t1 - p.t0); const i = data.t.findLastIndex(t => t <= ms); if (hover === i) return; hover = Math.max(0, i); draw(); };
      const off = () => { if (hover == null) return; hover = null; draw(); };
      cv.addEventListener('pointermove', at); cv.addEventListener('pointerdown', at); cv.addEventListener('pointerleave', off); cv.addEventListener('blur', off);
      cv.addEventListener('keydown', e => {
        const d = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
        if (e.key === 'Escape') return off();
        if (!d || !data) return;
        e.preventDefault(); e.stopPropagation();
        hover = (hover ?? data.t.length) + d * Math.max(1, Math.round(data.t.length / 60)); draw();
      });
    }
    if (note && !single) note.append(el('button', { class: 'quiet', title: T.table, 'aria-label': T.table, onclick: table }, T.tableShort));
    function table() { // the same numbers for who cannot use the picture
      if (!data) return;
      const rows = data.t.map((t, i) => [moment(t, data.step, lang), ...series.map(s => { const v = data.series[s.id]?.[i]; return v == null ? null : show(s, v); })]).filter(r => r.slice(1).some(v => v != null)).reverse();
      panel.open(true, el('h3', {}, c.title || series.map(label).join(', ')), el('div', { class: 'scroll sheet', tabIndex: 0 }, el('table', {}, el('thead', {}, el('tr', {}, el('th', { scope: 'col' }, T.time), ...series.map(s => el('th', { class: 'r', scope: 'col' }, label(s))))),
        el('tbody', {}, ...(rows.length ? rows.map(r => el('tr', {}, ...r.map((v, i) => el('td', { class: i ? 'r' : '' }, v ?? '–')))) : [el('tr', {}, el('td', {}, T.noData))])))), bottom(T.close));
    }
    if (single) value();
  }

  // ---------------------------------------------------------------- dialogs
  const dialog = () => document.getElementById('dialog');
  const closeIt = () => dialog().close();
  const bottom = (label, ...more) => el('div', { class: 'row' }, el('button', { type: 'button', onclick: closeIt }, label), ...more);
  const onceClosed = fn => dialog().addEventListener('close', fn, { once: true });
  function ask(T, title, text, label) {
    return new Promise(done => {
      let ok = false;
      const yes = el('button', { class: 'primary danger', onclick: () => { ok = true; closeIt(); } }, label);
      panel.open(false, el('h3', {}, title), el('p', {}, text), bottom(T.cancel, yes));
      onceClosed(() => done(ok));
      yes.focus();
    });
  }
  const field = (label, input, cls) => el('label', { class: cls || '' }, label, input);
  const select = (options, value, onchange) => { const s = el('select', { onchange: () => onchange?.(s.value) }, ...options.map(([v, t]) => el('option', { value: v }, t))); s.value = value; return s; };

  // ---------------------------------------------------------------- the chart editor
  function editor(card, ctx, env, save) {
    const { T, lang } = env, c = structuredClone(card || { type: 'line', series: [], range: '24h', w: 2 });
    const fresh = !card, small = el('p', { class: 'warn', role: 'status' });
    const types = el('div', { class: 'row', role: 'group', 'aria-label': T.kind }), list = el('div', { class: 'picks' }), chosen = el('div', { class: 'chosen' }), stage = el('div', { class: 'box tile stage' });
    const filter = el('input', { type: 'search', placeholder: T.filter, 'aria-label': T.filter, oninput: () => picks() });
    let shown = null, wait;

    const infos = () => { const all = new Map(env.catalog); for (const s of c.series) if (!all.has(s.id)) all.set(s.id, { id: s.id, label: s.id, last: null }); return [...all.values()]; };
    const has = id => c.series.some(s => s.id === id);
    function why(x) { // the reason a series cannot go in this chart, if any
      if (has(x.id)) return '';
      if (x.kind === 'state' && c.type !== 'timeline' && c.type !== 'number') return T.otherKind;
      if (c.series.length >= MOST[c.type] && MOST[c.type] > 1) return say(T.full, MOST[c.type]);
      const first = env.catalog.get(c.series[0]?.id);
      if (plotted(c.type) && first && (first.unit || '') !== (x.unit || '')) return T.otherUnit; // one axis, one unit
      return '';
    }
    function pick(x, on) {
      if (!on) c.series = c.series.filter(s => s.id !== x.id);
      else {
        const s = { id: x.id, color: PALETTE.find(p => !c.series.some(q => q.color === p)) };
        c.series = MOST[c.type] === 1 ? [s] : [...c.series, s];
      }
      all();
    }
    function picks() {
      const f = filter.value.trim().toLowerCase(), at = list.scrollTop, focus = document.activeElement?.dataset?.id;
      list.replaceChildren(...infos().filter(x => !f || (x.id + ' ' + x.label).toLowerCase().includes(f)).map(x => {
        const no = why(x), box = el('input', { type: MOST[c.type] === 1 ? 'radio' : 'checkbox', name: 'series', checked: has(x.id), disabled: !!no, 'data-id': x.id, onchange: e => pick(x, e.target.checked) });
        return el('label', { class: 'pick' + (no ? ' no' : ''), title: no || x.id }, box, el('span', { class: 'pick-name' }, x.label, el('small', { class: 'dim' }, no || (x.label === x.id ? '' : x.id))), el('span', { class: 'dim' }, lastOf(x, T, lang)));
      }));
      if (!env.catalog.size) list.append(el('p', { class: 'dim' }, T.noSeries));
      list.scrollTop = at;
      if (focus) [...list.querySelectorAll('input')].find(i => i.dataset.id === focus)?.focus();
    }
    const SWATCHES = [...PALETTE, 'green', 'yellow', 'red', 'peach', 'sky', 'teal', 'lavender', 'mauve'].filter(n => /^p\d$/.test(n) || panel.css('--' + n));
    function colors() {
      chosen.replaceChildren(...(c.type === 'timeline' ? [] : c.series).map((s, i) => {
        const row = el('div', { class: 'swatches', role: 'radiogroup', 'aria-label': T.color }, ...SWATCHES.map(n => {
          const on = (s.color || PALETTE[i]) === n, b = el('button', { type: 'button', class: 'swatch', role: 'radio', 'aria-checked': String(on), 'aria-label': T.color + ' ' + n, onclick: () => { s.color = n; colors(); preview(); chosen.children[i]?.querySelector('[aria-checked=true]').focus(); } });
          b.style.setProperty('--k', colorOf(n)); return b;
        }));
        return el('div', { class: 'pickcolor' }, el('input', { value: s.label || '', placeholder: env.catalog.get(s.id)?.label || s.id, 'aria-label': T.name, title: T.name, maxLength: 60, oninput: e => { s.label = e.target.value.trim() || undefined; preview(); } }), row);
      }));
    }
    function kinds() {
      types.replaceChildren(...Object.entries(T.types).map(([k, t]) => el('button', { type: 'button', 'aria-pressed': String(c.type === k), onclick: () => {
        c.type = k;
        const fits = c.series.map(s => env.catalog.get(s.id)).filter(Boolean).filter(x => x.kind !== 'state' || k === 'timeline' || k === 'number').map(x => x.id);
        const unit = env.catalog.get(fits[0])?.unit || '';
        c.series = c.series.filter(s => fits.includes(s.id) && (!plotted(k) || (env.catalog.get(s.id).unit || '') === unit)).slice(0, MOST[k]);
        if (fresh) { c.w = { number: 1, gauge: 1 }[k] || 2; form.w.value = c.w; }
        all(); types.querySelector('[aria-pressed=true]').focus();
      } }, t)));
      form.agg.parentNode.hidden = c.type === 'timeline' || c.type === 'gauge';
      form.bucket.parentNode.hidden = c.type === 'number' || c.type === 'gauge';
      form.range.parentNode.hidden = c.type === 'gauge';
    }
    const number = k => el('input', { type: 'text', inputMode: 'decimal', value: c[k] == null ? '' : String(c[k]).replace('.', lang === 'pt' ? ',' : '.'), oninput: e => {
      const t = e.target.value.trim().replace(',', '.'), v = Number(t);
      e.target.setCustomValidity(t !== '' && (isNaN(v) || k === 'decimals' && !(v >= 0 && v <= 6 && Number.isInteger(v))) ? '0-6' : '');
      if (t === '') delete c[k]; else if (e.target.validity.valid) c[k] = v;
      preview();
    } });
    const opts = o => Object.entries(o);
    const form = {
      title: el('input', { value: c.title || '', maxLength: 80, oninput: e => { c.title = e.target.value; preview(); } }),
      range: select(opts(T.ranges), c.range || '24h', v => { c.range = v; preview(); }),
      agg: select([['', T.auto], ...opts(T.aggs)], c.agg || '', v => { c.agg = v || undefined; preview(); }),
      bucket: select([['', T.auto], ...opts(T.buckets)], c.bucket || '', v => { c.bucket = v || undefined; preview(); }),
      w: select(T.widths.map((t, i) => [i + 1, t]), c.w || 2, v => { c.w = Number(v); }),
      h: select(T.heights.map((t, i) => [i + 1, t]), c.h || 1, v => { c.h = Number(v); }),
      unit: el('input', { value: c.unit || '', maxLength: 12, oninput: e => { c.unit = e.target.value.trim() || undefined; preview(); } }),
      decimals: number('decimals'), min: number('min'), max: number('max'),
    };
    function preview() {
      clearTimeout(wait);
      wait = setTimeout(() => {
        shown?.destroy(); shown = null;
        const body = el('div', { class: 'tile-body' });
        stage.replaceChildren(el('h2', {}, c.title || T.preview), body);
        if (!c.series.length) { body.append(el('p', { class: 'dim' }, T.pick)); return; }
        if (c.min != null && c.max != null && c.min >= c.max) { body.append(el('p', { class: 'warn' }, T.minmax)); return; }
        shown = panel.context(body); chart(body, null, structuredClone(c), shown, env);
      }, 250);
    }
    function all() { kinds(); picks(); colors(); setText(small, ''); preview(); }

    panel.open(true, el('form', { class: 'build', onsubmit: e => {
      e.preventDefault();
      if (!c.series.length) { setText(small, T.pick); return; }
      if (c.min != null && c.max != null && c.min >= c.max) { setText(small, T.minmax); return; }
      c.title = (c.title || '').trim();
      closeIt(); save(JSON.parse(JSON.stringify(c)));
    } },
    el('h3', {}, card ? T.editCard : T.newChart),
    el('div', { class: 'build-cols' },
      el('div', { class: 'build-form' }, types, field(T.title, form.title),
        el('div', { class: 'label' }, T.series), env.catalog.size > 8 ? filter : null, list, chosen,
        el('div', { class: 'pairs' }, field(T.period, form.range), field(T.agg, form.agg), field(T.width, form.w), field(T.height, form.h)),
        el('details', { open: c.unit || c.min != null || c.max != null || c.decimals != null || c.bucket ? true : null }, el('summary', {}, T.more), el('div', { class: 'pairs' }, field(T.bucket, form.bucket), field(T.unit, form.unit), field(T.decimals, form.decimals), field(T.min, form.min), field(T.max, form.max)))),
      stage),
    small, bottom(T.cancel, el('button', { class: 'primary' }, card ? T.save : T.add))));
    all();
    onceClosed(() => { clearTimeout(wait); shown?.destroy(); });
  }

  // ---------------------------------------------------------------- the board
  W('board', (node, w, ctx) => {
    const lang = TEXT[w.lang] ? w.lang : 'en', T = TEXT[lang], id = w.board;
    const catalog = new Map(), listeners = new Set(), tiles = new Map();
    const env = { T, lang, catalog, onCatalog: (c, fn) => { listeners.add(fn); c.onDestroy(() => listeners.delete(fn)); } };
    let cards = [], rev = 0, modules = [], editing = false, saving = Promise.resolve();
    const past = [];
    const btn = (k, fn, cls) => el('button', { class: cls || '', onclick: fn }, T[k]);
    const undo = btn('undo', () => { if (past.length) { cards = past.pop(); render(); push(T.undone); } });
    const more = [undo, btn('export', exportIt), btn('import', importIt)];
    const edit = btn('edit', () => { editing = !editing; mode(); });
    const bar = el('div', { class: 'row bd-bar' }, btn('chart', () => editor(null, ctx, env, c => change([...cards, { ...c, id: freshID() }])), 'primary'), btn('module', addModule), btn('data', dataDialog), el('span', { class: 'spacer' }), ...more, edit);
    const wrong = el('div', { class: 'errors', role: 'alert', hidden: true }), grid = el('div', { class: 'bd-grid' });
    node.append(bar, wrong, grid);

    function mode() {
      grid.classList.toggle('editing', editing);
      setText(edit, editing ? T.done : T.edit); edit.setAttribute('aria-pressed', editing);
      for (const b of more) b.hidden = !editing;
      undo.disabled = !past.length;
    }
    const freshID = () => { let i; do i = 'c' + Math.random().toString(36).slice(2, 8); while (cards.some(c => c.id === i)); return i; };
    function change(next) { past.push(cards); if (past.length > 30) past.shift(); cards = next; render(); push(); }
    // saves run one after the other, each from the revision the one before it made
    function push(msg) {
      const sent = cards;
      saving = saving.then(async () => {
        if (sent !== cards) return; // a newer change is waiting right behind
        try { rev = (await panel.api('action/board-save', { board: id, rev: String(rev), cards: sent })).data.rev; ctx.toast(msg || T.saved); } catch (e) {
          await load().catch(() => {});
          past.length = 0; mode();
          ctx.toast(/another window/.test(e.message) ? T.stale : e.message, true);
        }
      });
    }

    async function load() {
      const b = await ctx.fetch('board', { board: id });
      cards = b.cards; rev = b.rev; modules = b.modules;
      wrong.hidden = !b.errors.length;
      wrong.replaceChildren(...b.errors.map(e => el('div', {}, e)));
      render();
    }

    // what a card shows: itself, or the module's card with this one's title and size over it
    function specOf(c) {
      if (c.type !== 'module') return { spec: c };
      const m = modules.find(x => x.id === c.module);
      if (!m?.enabled) return { error: say(T.moduleOff, c.module) };
      const k = m.cards?.find(x => x.id === c.card);
      if (!k) return { error: say(T.moduleCard, c.module, c.card) };
      return { spec: { ...k, title: c.title || k.title || m.title, w: c.w || k.w, h: c.h || k.h, color: c.color || k.color } };
    }
    function build(c) {
      const { spec, error } = specOf(c), body = el('div', { class: 'tile-body' }), note = el('span', { class: 'tile-note' }), child = ctx.child(body);
      const title = spec?.title || (spec?.series || []).map(s => s.label || catalog.get(s.id)?.label || s.id).join(', ') || c.title || c.module;
      const tool = (icon, k, fn) => el('button', { 'aria-label': T[k] + ': ' + title, title: T[k], 'data-do': k, onclick: fn }, icon);
      const tools = el('div', { class: 'tile-tools' }, tool('◀', 'before', () => move(c.id, -1)), tool('▶', 'after', () => move(c.id, 1)), tool(T.edit, 'edit', () => editCard(c.id)), tool(T.duplicate, 'duplicate', () => { const i = cards.findIndex(x => x.id === c.id); change(cards.toSpliced(i + 1, 0, { ...structuredClone(cards[i]), id: freshID() })); }), tool('✕', 'remove', () => change(cards.filter(x => x.id !== c.id))));
      const n = el('article', { class: 'box tile w' + (spec?.w || 1) + ' h' + (spec?.h || 1), 'data-card': c.id }, el('h2', { title }, title), note, tools, body);
      n.style.setProperty('--c', ctx.color(spec?.color || 's2'));
      if (error) body.append(el('p', { class: 'warn' }, error));
      else if (spec.type === 'widgets') for (const x of spec.widgets) body.append(child.build(x.source || !spec.source ? x : { ...x, source: spec.source }, child));
      else try { chart(body, note, spec, child, env); } catch (e) { body.append(el('p', { class: 'werr' }, String(e))); }
      return { n, child, sig: JSON.stringify([c, spec]) };
    }
    function render() {
      const keep = new Set(cards.map(c => c.id));
      for (const [k, t] of tiles) if (!keep.has(k)) { t.child.destroy(); t.n.remove(); tiles.delete(k); }
      cards.forEach((c, i) => {
        let t = tiles.get(c.id);
        if (!t || t.sig !== JSON.stringify([c, specOf(c).spec])) { t?.child.destroy(); t?.n.remove(); t = build(c); tiles.set(c.id, t); }
        if (grid.children[i] !== t.n) grid.insertBefore(t.n, grid.children[i] || null);
      });
      grid.querySelector('.bd-empty')?.remove();
      if (!cards.length) grid.append(el('p', { class: 'dim bd-empty' }, T.empty));
      mode();
    }
    function move(k, by) {
      const i = cards.findIndex(c => c.id === k), j = i + by;
      if (j < 0 || j >= cards.length) return;
      const next = [...cards]; [next[i], next[j]] = [next[j], next[i]];
      change(next);
      const t = tiles.get(k).n;
      t.scrollIntoView({ block: 'nearest' }); t.querySelector('[data-do=' + (by < 0 ? 'before' : 'after') + ']').focus();
    }
    const swap = c => change(cards.map(x => x.id === c.id ? c : x));
    function editCard(k) {
      const c = cards.find(x => x.id === k);
      if (c.type !== 'module') return editor(c, ctx, env, n => swap({ ...n, id: k }));
      const spec = specOf(c).spec || {}, title = el('input', { value: c.title || '', placeholder: spec.title || '', maxLength: 80 });
      const wd = select(T.widths.map((t, i) => [i + 1, t]), spec.w || 1), ht = select(T.heights.map((t, i) => [i + 1, t]), spec.h || 1);
      panel.open(false, el('form', { onsubmit: e => { e.preventDefault(); closeIt(); swap({ ...c, title: title.value.trim(), w: Number(wd.value), h: Number(ht.value) }); } },
        el('h3', {}, T.editCard), field(T.title, title), el('div', { class: 'pairs' }, field(T.width, wd), field(T.height, ht)), bottom(T.cancel, el('button', { class: 'primary' }, T.save))));
    }
    function addModule() {
      const free = modules.filter(m => m.enabled).flatMap(m => (m.cards || []).filter(k => !cards.some(c => c.module === m.id && c.card === k.id)).map(k => [m, k]));
      panel.open(false, el('h3', {}, T.module.slice(2)), free.length ? el('div', { class: 'picks' }, ...free.map(([m, k]) => el('div', { class: 'line pickline' }, el('span', {}, k.title || m.title, el('small', { class: 'dim' }, ' ' + m.title)),
        el('button', { onclick: e => { change([...cards, { id: freshID(), type: 'module', module: m.id, card: k.id }]); e.target.closest('.pickline').remove(); } }, T.add)))) : el('p', { class: 'dim' }, T.noModules),
      ...modules.filter(m => !m.enabled).map(m => el('p', { class: 'dim' }, m.title + ': ' + T.isOff + (m.text ? ' — ' + m.text : ''))), bottom(T.close));
    }

    // ------------------------------------------------ export, import
    function exportIt() {
      const url = URL.createObjectURL(new Blob([JSON.stringify({ kind: 'control-pane-board', version: 1, cards }, null, 2) + '\n'], { type: 'application/json' }));
      const a = el('a', { href: url, download: id + '.json' });
      document.body.append(a); a.click(); a.remove(); setTimeout(() => URL.revokeObjectURL(url), 1000);
    }
    function importIt() {
      const file = el('input', { type: 'file', accept: '.json,application/json' }), note = el('p', { class: 'bad', role: 'status' });
      const take = add => async () => {
        let got;
        try { got = JSON.parse(await file.files[0].text()); } catch { got = null; }
        if (got?.kind !== 'control-pane-board' || !Array.isArray(got.cards) || !got.cards.every(c => c && typeof c === 'object')) { setText(note, T.badFile); return; }
        const next = add ? [...cards] : [];
        for (const c of got.cards) next.push(next.some(x => x.id === c.id) ? { ...c, id: freshID() } : c);
        // the server checks them: the page only changes once it accepted
        try { await saving; rev = (await panel.api('action/board-save', { board: id, rev: String(rev), cards: next })).data.rev; } catch (e) { setText(note, e.message); return; }
        past.push(cards); cards = next; closeIt(); render(); ctx.toast(T.saved);
      };
      panel.open(false, el('h3', {}, T.importTitle), el('p', {}, T.importText), file, note, bottom(T.cancel, el('button', { onclick: take(true) }, T.append), el('button', { class: 'primary', onclick: take(false) }, T.replace)));
    }

    // ------------------------------------------------ data: series, tokens, connections
    async function dataDialog() {
      let tokens, brokers, list;
      try { [tokens, brokers, list] = await Promise.all([ctx.fetch('ingest-tokens'), ctx.fetch('brokers'), ctx.fetch('series')]); } catch (e) { ctx.toast(e.message, true); return; }
      take(list);
      const act = async (name, params) => { try { return (await panel.api('action/' + name, params)).data || {}; } catch (e) { ctx.toast(e.message, true); return null; } };
      const table = (heads, rows) => rows.length ? el('div', { class: 'scroll' }, el('table', { class: 'spaced' }, el('thead', {}, el('tr', {}, ...heads.map(h => el('th', { scope: 'col' }, h)))), el('tbody', {}, ...rows.map(r => el('tr', {}, ...r.map(v => el('td', {}, v))))))) : el('p', { class: 'dim' }, T.nothing);
      const name = el('input', { required: true, pattern: '[a-z0-9][a-z0-9_\\-]{0,31}', autocomplete: 'off', spellcheck: false, 'aria-label': T.tokenName, placeholder: T.tokenName });
      const once = el('div');
      const make = el('form', { class: 'row token-new', onsubmit: async e => {
        e.preventDefault();
        const got = await act('ingest-token-new', { name: name.value });
        if (!got) return;
        const secret = el('pre', { tabIndex: 0 }, got.token);
        once.replaceChildren(el('p', { class: 'warn' }, T.tokenOnce), secret, el('div', { class: 'row' }, el('button', { type: 'button', onclick: async () => { try { await navigator.clipboard.writeText(got.token); ctx.toast(T.copied); } catch { getSelection().selectAllChildren(secret); } } }, T.copy)),
          el('p', { class: 'dim' }, T.example), el('pre', { tabIndex: 0 }, "curl -H 'Authorization: Bearer " + got.token.split('.')[0] + ".…' \\\n  -d '{\"values\": {\"temp\": 21.5}}' \\\n  " + new URL('api/ingest', location.href).href));
        name.value = '';
      } }, name, el('button', { class: 'primary' }, T.create));
      const day = t => new Date(t).toLocaleDateString(LOCALE[lang]);
      const sect = (t, ...kids) => el('section', {}, el('h4', {}, t), ...kids);
      const again = async (q, name, params) => { if (await q) await act(name, params); dataDialog(); };
      panel.open(true, el('h3', {}, T.data),
        sect(T.seriesTitle, table([T.col, T.last, T.when, T.from, ''], list.filter(s => s.last).map(s => [el('span', {}, s.label === s.id ? s.id : s.label, s.label === s.id ? null : el('small', { class: 'dim' }, ' ' + s.id)), lastOf(s, T, lang), age(Date.now() - s.last.t, T), s.source,
          el('button', { class: 'danger', 'aria-label': T.del + ' ' + s.id, onclick: () => again(ask(T, T.del + ' ' + s.id, say(T.delAsk, s.id), T.del), 'series-delete', { series: s.id }) }, T.del)]))),
        sect(T.tokens, el('p', { class: 'dim' }, T.tokensText), table([T.col, T.created, T.used, T.points, ''], tokens.map(t => [t.name, day(t.created), t.lastUsed ? age(Date.now() - t.lastUsed, T) : T.notUsed, String(t.points),
          el('button', { class: 'danger', 'aria-label': T.revoke + ' ' + t.name, onclick: () => again(ask(T, T.revoke + ' ' + t.name, say(T.revokeAsk, t.name), T.revoke), 'ingest-token-revoke', { name: t.name }) }, T.revoke)])), make, once),
        sect(T.modules, modules.length ? el('ul', { class: 'plain' }, ...modules.map(m => el('li', {}, el('b', { class: m.enabled ? 'ok' : 'dim' }, m.enabled ? T.isOn : T.isOff), ' ' + m.title, m.text ? el('span', { class: 'dim' }, ' — ' + m.text) : null))) : el('p', { class: 'dim' }, T.nothing)),
        sect(T.brokers, brokers.length ? el('ul', { class: 'plain' }, ...brokers.map(b => el('li', {}, b.name + ': ', el('span', { class: b.ok ? 'ok' : 'bad' }, b.ok ? T.connected : b.state)))) : el('p', { class: 'dim' }, T.nothing)),
        bottom(T.close));
    }

    function take(list) { catalog.clear(); for (const s of list || []) catalog.set(s.id, s); for (const f of listeners) f(); }
    let ready = false;
    ctx.subscribe('series', {}, list => {
      if (list) take(list);
      if (ready) return;
      ready = true; // titles and units come with the catalogue, so the cards wait for it
      load().catch(e => { wrong.hidden = false; wrong.replaceChildren(e.message); });
    });
    mode();
    return { manual: true };
  });

  // ---------------------------------------------------------------- controls that show a series
  // Both set a value through an action and show it at once; the series then says what the
  // device really did. Without a series they only remember what was asked here.
  function follow(ctx, w, show) {
    let asked = null, until = 0;
    if (w.series) ctx.subscribe('series', {}, list => {
      const s = (list || []).find(x => x.id === w.series), v = s?.last?.v;
      if (asked != null && String(v) !== String(asked) && Date.now() < until) return; // it is still moving
      asked = null;
      show(v ?? null, s);
    });
    return async (v, back) => {
      asked = v; until = Date.now() + 1000 * (w.settle || 15);
      const params = { ...w.params, [w.param || 'value']: v };
      if (!await ctx.run(w.action, ctx.scope || {}, { params, confirm: w.confirm, done: w.done })) { asked = null; back(); }
    };
  }
  // {"type":"switch","label":"lamp","action":"lamp-set","param":"state","values":["off","on"],"series":"lamp.state"}
  W('switch', (node, w, ctx) => {
    const [off, on] = w.values || [0, 1];
    let is = null;
    const b = el('button', { role: 'switch', class: 'switch', onclick: () => { const was = is; paint(is !== true); set(is ? on : off, () => paint(was)); } }, el('i'));
    const paint = v => { is = v; b.setAttribute('aria-checked', String(v === true)); };
    node.append(el('label', { class: 'control' }, ctx.tpl(w.label, ctx.scope || {}), b));
    b.setAttribute('aria-label', ctx.tpl(w.label, ctx.scope || {}));
    paint(null);
    const set = follow(ctx, w, v => paint(v == null ? null : String(v) === String(on)));
  });
  // {"type":"slider","label":"blind","action":"blind-set","param":"pos","min":0,"max":100,"step":5,"unit":"%","series":"blind.pos"}
  W('slider', (node, w, ctx) => {
    let at = null, wait;
    const out = el('output', {}, '–'), text = v => v == null ? '–' : v + (w.unit === '%' ? '%' : w.unit ? '\u00a0' + w.unit : '');
    const r = el('input', { type: 'range', min: w.min ?? 0, max: w.max ?? 100, step: w.step ?? 1, oninput: () => setText(out, text(r.value)), onchange: () => { clearTimeout(wait); wait = setTimeout(send, 350); } }); // several key presses are one order
    const send = () => { const was = at, v = Number(r.value); at = v; set(v, () => paint(was)); };
    const paint = v => { at = v; if (v != null) r.value = v; setText(out, text(v)); };
    node.append(el('label', { class: 'control' }, el('span', { class: 'line' }, el('span', {}, ctx.tpl(w.label, ctx.scope || {})), out), r));
    const set = follow(ctx, w, v => { if (!r.matches(':active')) paint(v); });
  });
})();
