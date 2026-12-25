'use strict';
// PEX: one-page app. State arrives over /api/stream (SSE); actions go to /api/cmd.

const S = {
  me: null, series: [], markets: [], byId: {}, details: {}, lb: [], tr: {}, offset: 0, adminLogin: false,
  flips: [], flipForm: { call: 'HEADS', stake: '10', to: '' },
  cat: 'all', q: '', ticket: { mid: 0, side: 'BUY', price: '', theo: '', spread: '', qty: '1', exp: 'gto', custom: '', ao: false },
};
// API: '' when this server serves the page; the server's URL when the page is on GitHub Pages (config.js).
const API = String(window.QT_API || '').replace(/\/$/, '');
let tok = localStorage.getItem('qt_tok') || '';
const setTok = t => { tok = t || ''; if (tok) localStorage.setItem('qt_tok', tok); else localStorage.removeItem('qt_tok'); };
const withTok = u => API + u + (tok ? (u.includes('?') ? '&' : '?') + 't=' + encodeURIComponent(tok) : '');
const $ = (s, el = document) => el.querySelector(s);
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const now = () => Date.now() + S.offset;
const STATUS = { PROPOSED: 'Proposed', PENDING: 'Upcoming', AUCTION: 'Auction', OPEN: 'Live', CLOSED: 'Closed', SETTLED: 'Settled', REJECTED: 'Rejected' };
const ORDER = { OPEN: 0, AUCTION: 1, PENDING: 2, CLOSED: 3, SETTLED: 4, PROPOSED: 5, REJECTED: 6 };

// ---------------------------------------------------------------- formatting
const num = v => String(Number(v.toFixed(2)));
// Stored price units per 1 as shown: 1 for Yes/No (cents), else 100 × the market's multiplier.
const per = m => m.kind === 'BINARY' ? 1 : 100 * (m.mult || 1);
// A masked market's prices, result and P&L come as '***' (NaN once we do maths on them).
const MASK = '***', hid = c => c === MASK || Number.isNaN(c);
// As shown: P&L is '$***', and so are the prices of a market that asks for a money amount.
const moneyQ = m => m && m.kind !== 'BINARY' && /\$|\b(AUD|USD|dollars?|profits?|P\s?[\/&]?\s?L|PnL)\b/i.test(m.question || '');
const masked = m => moneyQ(m) ? '$' + MASK : MASK;
const fp = (m, c) => c == null ? '—' : hid(c) ? masked(m) : m.kind === 'BINARY' ? `${c}¢` : num(c / per(m));
const money = c => (c < 0 ? '-' : '') + '$' + Math.abs(c / 100).toFixed(2);
const signed = c => hid(c) ? '$' + MASK : `<span class="${c > 0.5 ? 'pos' : c < -0.5 ? 'neg' : ''}">${c > 0.5 ? '+' : ''}${money(c)}</span>`;
const kfmt = n => n >= 1000 ? num(n / 1000) + 'k' : String(n);
const seriesName = id => (S.series.find(s => s.id === id) || {}).name || '';
const sydney = (t, o) => new Date(t).toLocaleString('en-AU', { timeZone: 'Australia/Sydney', ...o });
const startsOf = m => (S.series.find(s => s.id === m.seriesId) || {}).starts;
const RESOLVE_AFTER = 90 * 60e3; // markets resolve 1h30 after the lecture goes live
const startLabel = (m, long) => {
  const t = startsOf(m); if (!t) return '';
  const hm = { hour: 'numeric', minute: '2-digit' };
  return ' · Live ' + sydney(t, long ? { weekday: 'short', day: 'numeric', month: 'short', ...hm } : { weekday: 'short', ...hm })
    + ' · Resolves end of lecture (expected ' + sydney(new Date(new Date(t).getTime() + RESOLVE_AFTER), hm) + ')';
};
const gtoOK = m => { const t = startsOf(m); return !!t && new Date(t).getTime() > now(); };
const clock = t => new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
function left(ends) {
  const s = Math.max(0, Math.round((new Date(ends).getTime() - now()) / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
}
const tickTxt = m => m.mult > 1 ? `tick ${fp(m, m.tick)}` : `tick $${fp(m, m.tick)}`;
const multTxt = m => m.mult > 1 ? ` × $${m.mult}` : '';
const kindDesc = m => m.kind === 'BINARY' ? 'Pays $1 if YES'
  : m.kind === 'CALL' ? `Call, strike ${fp(m, m.strike)} · pays max(result − ${fp(m, m.strike)}, 0)${multTxt(m)} · ${tickTxt(m)}`
  : m.kind === 'PUT' ? `Put, strike ${fp(m, m.strike)} · pays max(${fp(m, m.strike)} − result, 0)${multTxt(m)} · ${tickTxt(m)}`
  : m.kind === 'STRADDLE' ? `Straddle, strike ${fp(m, m.strike)} · pays |result − ${fp(m, m.strike)}|${multTxt(m)} · ${tickTxt(m)}`
  : m.legs ? m.mult > 1 ? `Pays (${spreadName(m)}) × $${m.mult}, can be negative · tick ${fp(m, m.tick)}` : `Pays ${spreadName(m)}, can be negative · ${tickTxt(m)}`
  : `Pays the result${multTxt(m)} · ${tickTxt(m)}`;
const kindShort = m => m.word ? 'Word' : m.kind === 'BINARY' ? 'Yes/No' : m.kind === 'CALL' ? `Call ${fp(m, m.strike)}` : m.kind === 'PUT' ? `Put ${fp(m, m.strike)}` : m.kind === 'STRADDLE' ? `Straddle ${fp(m, m.strike)}` : 'Number';
const isOpt = m => m.kind === 'CALL' || m.kind === 'PUT' || m.kind === 'STRADDLE';
const pill = m => `<span class="pill ${m.status}">${STATUS[m.status]}${m.status === 'AUCTION' && m.auctionEnds ? ` · <span data-ends="${m.auctionEnds}">${left(m.auctionEnds)}</span>` : ''}</span>`;

// The value a market "shows": settlement, auction indicative, mid, last.
function headline(m) {
  if (m.masked) return MASK;
  if (m.settle != null) return m.settle;
  if (m.status === 'AUCTION') return m.indPrice ?? m.last ?? null;
  if (m.bid != null && m.ask != null) return Math.round((m.bid + m.ask) / 2 / m.tick) * m.tick;
  return m.last ?? m.bid ?? m.ask ?? null;
}
// A spread pays its first leg's result minus its second's. Each leg's fair is
// its settlement, mid or last, whichever it shows.
const impliedNote = (m, r) => r.implied ? ` · ${r.implied} implied: see your ${m.legs.map(l => l.name).join(' and ')} positions` : '';
const spreadName = m => m.legs.map(l => esc(l.name)).join(' − ');
const legFair = (m, l) => { const u = S.byId[l.marketId], h = u ? headline(u) : null; return h == null || hid(h) ? h : h / per(u) * per(m); }; // in m's price units
function spreadFair(m) { const [a, b] = m.legs.map(l => legFair(m, l)); return a == null || b == null ? null : hid(a) || hid(b) ? MASK : a - b; }
const kindOrFair = m => m.legs ? `Fair ${fp(m, spreadFair(m))} (${m.legs.map(l => `${esc(l.name)} ${fp(m, legFair(m, l))}`).join(' − ')})` : kindShort(m);
// iPhone's decimal keypad has no minus key, so spreads get the full keyboard.
const keypad = m => m?.legs ? 'text' : 'decimal';
function mark(m) {
  if (m.masked) return NaN;
  if (m.settle != null) return m.settle;
  if (m.status !== 'AUCTION' && m.bid != null && m.ask != null) return (m.bid + m.ask) / 2;
  if (m.last != null) return m.last;
  return m.kind === 'BINARY' ? 50 : 0;
}
function bigValue(m) {
  if (m.masked) return `${masked(m)}<small>${STATUS[m.status].toLowerCase()}</small>`;
  const h = headline(m);
  if (m.status === 'SETTLED') return m.kind === 'BINARY' ? (m.settle ? 'YES' : 'NO') + '<small>resolved</small>' : `${fp(m, m.settle)}<small>settled</small>`;
  if (h == null) return `—<small>no trades</small>`;
  if (m.kind === 'BINARY') return `${h}%<small>${m.status === 'AUCTION' ? 'indicative' : 'chance'}</small>`;
  return `${fp(m, h)}<small>${m.status === 'AUCTION' ? 'indicative' : m.bid != null && m.ask != null ? 'mid' : 'last'}</small>`;
}
function pnlOf(p) { const m = S.byId[p.marketId]; return m?.status === 'REJECTED' ? 0 : m ? m.masked ? NaN : p.cash + p.qty * mark(m) : p.pnl; }
// Your P&L over every market and coin flip; the server adds up the masked ones.
const myTotal = () => S.me.positions.reduce((a, p) => a + (pnlOf(p) || 0), (S.me.maskedPnl || 0) + flipPnl());

// ---------------------------------------------------------------- network
async function post(url, body) {
  const headers = { 'Content-Type': 'application/json' };
  if (tok) headers.Authorization = 'Bearer ' + tok;
  const r = await fetch(API + url, { method: 'POST', headers, body: JSON.stringify(body || {}) });
  const j = await r.json().catch(() => ({ ok: false, error: 'Server error.' }));
  if (!j.ok) throw new Error(j.error || 'Something went wrong.');
  return j.data;
}
async function cmd(op, body) {
  if (!S.me) { openLogin(); throw new Error('Log in first.'); }
  // The multiplier our prices assume, so the server can refuse them if it has just changed.
  const m = S.byId[body?.marketId || body?.rfq?.marketId];
  return post('/api/cmd', { op, ...(m && { mult: m.mult || 1 }), ...body });
}
async function act(op, body, okMsg) {
  try { const d = await cmd(op, body); if (okMsg) toast(typeof okMsg === 'function' ? okMsg(d) : okMsg); return d; }
  catch (e) { if (S.me) toast(e.message, true); return undefined; }
}

// Visit counting (server: visits.go). While on screen, the page says so every 25s,
// under a random ID that stands for this browser.
let vid = localStorage.getItem('qt_vid') || '';
if (!/^[0-9a-f]{16}$/.test(vid)) localStorage.setItem('qt_vid', vid = [...crypto.getRandomValues(new Uint8Array(8))].map(b => b.toString(16).padStart(2, '0')).join(''));
const seen = () => { if (!document.hidden && es?.readyState === EventSource.OPEN) post('/api/view', { v: vid }).catch(() => {}); };
setInterval(seen, 25e3);
document.addEventListener('visibilitychange', seen);

let es;
function connect() {
  if (es) es.close();
  es = new EventSource(withTok('/api/stream?v=' + vid));
  // A down server (e.g. 502 from the proxy) closes the stream for good; retry.
  es.onerror = () => { downSoon(); if (es.readyState === EventSource.CLOSED) { clearTimeout(connect.t); connect.t = setTimeout(connect, 700); } };
  es.onopen = () => { setDown(false); seen(); };
  if (!S.build) downSoon(5000);
  const on = (ev, fn) => es.addEventListener(ev, e => { fn(JSON.parse(e.data)); render(); });
  on('snapshot', d => {
    setDown(false);
    // A restart that shipped new web files: reload to pick them up.
    if (S.build && d.build && d.build !== S.build) { location.reload(); return; }
    S.build = d.build;
    S.offset = d.serverTime - Date.now();
    S.me = d.me; S.series = d.series; S.lb = d.leaderboard; S.adminLogin = d.adminLogin;
    setMarkets(d.markets);
    S.details = {}; for (const x of d.details) S.details[x.id] = x;
    S.chat = d.chat || []; S.news = d.news || []; S.flips = d.flips || [];
    checkPings(); checkRFQs(); checkFlips(); if (S.me && !S.pushOn) enablePush(false);
  });
  on('markets', d => { S.series = d.series; setMarkets(d.markets); });
  on('detail', d => { S.details[d.id] = d; });
  on('chat', d => { S.chat = d; checkPings(); });
  on('news', d => { S.news = d; });
  on('flips', d => { S.flips = d; checkFlips(); });
  on('me', d => { S.me = d; checkRFQs(); });
  on('leaderboard', d => {
    // Someone went anonymous (or back): cached trader pages may show old names.
    if (d.map(r => r.id).join() !== S.lb.map(r => r.id).join()) S.tr = {};
    S.lb = d;
  });
}
// Server unreachable: show a banner, after a grace period so a quick restart doesn't flash it.
let downT = 0;
function setDown(v) { clearTimeout(downT); downT = 0; $('#offline').hidden = !v; }
function downSoon(ms = 3000) {
  if (downT || !$('#offline').hidden) return;
  downT = setTimeout(() => { downT = 0; if (es?.readyState !== EventSource.OPEN) setDown(true); }, ms);
}
function setMarkets(ms) { S.markets = ms; S.byId = {}; for (const m of ms) S.byId[m.id] = m; }

// ---------------------------------------------------------------- render helpers
// Live updates must not replace a button between mousedown and mouseup, or the
// click is lost; hold DOM writes while pressed and re-render after the click.
let pressing = false, held = false;
function setHTML(el, html) { if (!el || el._h === html) return; if (pressing) { held = true; return; } el.innerHTML = html; el._h = html; }
document.addEventListener('pointerdown', () => { pressing = true; }, true);
const release = () => { pressing = false; if (held) { held = false; setTimeout(render, 0); } };
document.addEventListener('pointerup', release, true);
document.addEventListener('pointercancel', release, true);
function toast(msg, bad) {
  if (bad && $('#dlg-rfq').open) { $('#rfq-pop-err').textContent = msg; return; } // toasts sit behind the pop-up
  const t = document.createElement('div');
  t.className = 'toast' + (bad ? ' bad' : ''); t.textContent = msg;
  $('#toasts').append(t); setTimeout(() => t.remove(), 3200);
}
// Charts leave out outliers (a stray 0.01 bid, a fat-finger trade): prices far
// outside the bulk, by 3× the interquartile range (at least a few ticks).
function inliers(vals, m) {
  if (vals.length < 4) return () => true;
  const s = [...vals].sort((a, b) => a - b), q = f => s[Math.round(f * (s.length - 1))];
  const q1 = q(.25), q3 = q(.75), iqr = Math.max(q3 - q1, m.kind === 'BINARY' ? 5 : m.tick * 3);
  return v => v >= q1 - 3 * iqr && v <= q3 + 3 * iqr;
}
// What a market's charts draw. An archived market stops where its result was
// proposed (d.chartEnd). A masked one is sent as a bare shape, without prices.
function chartData(m) {
  const d = S.details[m.id] || {}, end = d.chartEnd || 0, upTo = t => !end || t <= end;
  return { tr: (d.chart || []).filter(p => upTo(p[0])), qs: (d.quotes || []).filter(q => upTo(q.t)), end, live: m.status === 'OPEN' || !!end };
}
// Home card chart: best bid/ask (green/red step lines, band filled) and
// trades (blue step line) so far. The SVG stretches to its box, so the axis
// labels (price on the right, time below) are HTML around it.
function mini(m, w = 280, h = 56) {
  const { qs, end, live } = chartData(m);
  let { tr } = chartData(m), ax = '';
  const R = b => `<div class="mini${m.masked ? ' noax' : ''}"><svg viewBox="0 0 ${w} ${h}" preserveAspectRatio="none">${b}</svg>${ax}</div>`;
  const all = [...tr.map(p => p[1]), ...qs.flatMap(q => [q.b, q.a]).filter(v => v != null)], ok = m.masked ? () => true : inliers(all, m);
  const vals = all.filter(ok);
  if (!vals.length) return R(`<line x1="0" x2="${w}" y1="${h / 2}" y2="${h / 2}" stroke="#e6e8ec" stroke-dasharray="3 4" vector-effect="non-scaling-stroke"/>`);
  let lo = Math.min(...vals), hi = Math.max(...vals);
  if (m.kind === 'BINARY' && !m.masked) { lo = Math.max(0, lo - 5); hi = Math.min(100, hi + 5); }
  else { const pad = hi === lo ? m.tick * 3 : (hi - lo) * 0.1; lo -= pad; hi += pad; }
  if (hi === lo) hi = lo + m.tick;
  const t0 = Math.min(tr[0]?.[0] ?? Infinity, qs[0]?.t ?? Infinity), t1 = Math.max(end || now(), t0 + 1000);
  const x = t => ((t - t0) / (t1 - t0) * w).toFixed(1), y = v => (3 + (1 - (v - lo) / (hi - lo)) * (h - 6)).toFixed(1);
  const steps = k => {
    let path = '', prev = null;
    qs.forEach((q, i) => {
      const v = q[k] != null && ok(q[k]) ? q[k] : null, tNext = i + 1 < qs.length ? qs[i + 1].t : (live ? t1 : q.t);
      if (v == null) { prev = null; return; }
      path += prev == null ? `M${x(q.t)},${y(v)}` : `V${y(v)}`;
      path += `H${x(tNext)}`; prev = v;
    });
    return path;
  };
  // Band between bid and ask wherever both sides were quoted.
  const band = qs.map((q, i) => { if (q.b == null || q.a == null || !ok(q.b) || !ok(q.a)) return '';
    const tNext = i + 1 < qs.length ? qs[i + 1].t : (live ? t1 : q.t), x0 = +x(q.t), x1 = +x(tNext);
    return x1 > x0 ? `<rect x="${x0}" y="${y(q.a)}" width="${(x1 - x0).toFixed(1)}" height="${(y(q.b) - y(q.a)).toFixed(1)}"/>` : ''; }).join('');
  let tp = '';
  tr = tr.filter(p => ok(p[1]));
  if (tr.length) { tp = `M${x(tr[0][0])},${y(tr[0][1])}`; for (let i = 1; i < tr.length; i++) tp += `H${x(tr[i][0])}V${y(tr[i][1])}`; tp += `H${x(live ? t1 : tr[tr.length - 1][0])}`; }
  const ln = (dd, c, sw) => dd ? `<path d="${dd}" fill="none" stroke="${c}" stroke-width="${sw}" stroke-linejoin="round" vector-effect="non-scaling-stroke"/>` : '';
  const lab = v => m.kind === 'BINARY' ? Math.round(v) + '¢' : num(v / per(m)), hm = t => new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  if (!m.masked) ax = `<div class="ax-y"><span>${lab(hi)}</span><span>${lab((lo + hi) / 2)}</span><span>${lab(lo)}</span></div><div class="ax-x"><span>${hm(t0)}</span><span>${live && !end ? 'now' : hm(t1)}</span></div>`;
  const gl = m.masked ? '' : [0, .5, 1].map(f => `<line x1="0" x2="${w}" y1="${y(lo + f * (hi - lo))}" y2="${y(lo + f * (hi - lo))}" stroke="#eef0f3" vector-effect="non-scaling-stroke"/>`).join('');
  return R(`${gl}<g fill="var(--blue)" fill-opacity=".06">${band}</g>${ln(steps('b'), 'var(--green)', 1.5)}${ln(steps('a'), 'var(--red)', 1.5)}${ln(tp, 'var(--blue)', 2)}`);
}
// Market chart: best bid and best ask as step lines over time, trades as dots
// sized by quantity.
function chart(m) {
  const { tr, qs, end, live } = chartData(m);
  const W = phone() ? 400 : 760, H = phone() ? 230 : 240, P = { l: 8, r: m.masked ? 8 : 46, t: 10, b: m.masked ? 10 : 22 };
  if (!tr.length && !qs.length) return `<svg class="chart" viewBox="0 0 ${W} ${H}"><text x="${W / 2}" y="${H / 2}" text-anchor="middle" fill="#9aa3af" font-size="13">No orders or trades${end ? '' : ' yet'}</text></svg>`;
  const all = [...tr.map(p => p[1]), ...qs.flatMap(q => [q.b, q.a]).filter(v => v != null)], ok = m.masked ? () => true : inliers(all, m);
  const vals = all.filter(ok);
  let lo = Math.min(...vals), hi = Math.max(...vals);
  if (m.kind === 'BINARY' && !m.masked) { lo = Math.max(0, lo - 10); hi = Math.min(100, hi + 10); }
  else { const pad = hi === lo ? m.tick * 5 : (hi - lo) * 0.12; lo -= pad; hi += pad; }
  if (hi === lo) hi = lo + m.tick;
  const t0 = Math.min(tr[0]?.[0] ?? Infinity, qs[0]?.t ?? Infinity), t1 = Math.max(end || now(), t0 + 1000);
  const x = t => (P.l + (t - t0) / (t1 - t0) * (W - P.l - P.r)).toFixed(1), y = v => (P.t + (1 - (v - lo) / (hi - lo)) * (H - P.t - P.b)).toFixed(1);
  // One step path per side, with a gap wherever that side of the book was empty.
  const steps = k => {
    let path = '', prev = null;
    qs.forEach((q, i) => {
      const v = q[k] != null && ok(q[k]) ? q[k] : null, tNext = i + 1 < qs.length ? qs[i + 1].t : (live ? t1 : q.t);
      if (v == null) { prev = null; return; }
      path += prev == null ? `M${x(q.t)},${y(v)}` : `V${y(v)}`;
      path += `H${x(tNext)}`; prev = v;
    });
    return path;
  };
  const grid = m.masked ? '' : [0, .25, .5, .75, 1].map(f => { const v = lo + f * (hi - lo), yy = y(v);
    return `<line x1="${P.l}" x2="${W - P.r}" y1="${yy}" y2="${yy}" stroke="#eef0f3"/><text x="${W - P.r + 6}" y="${+yy + 4}" font-size="11" fill="#9aa3af">${m.kind === 'BINARY' ? Math.round(v) + '¢' : num(v / per(m))}</text>`; }).join('');
  const maxQ = Math.max(1, ...tr.filter(p => ok(p[1])).map(p => p[2] || 1));
  const dots = tr.filter(p => ok(p[1])).map(p => `<circle cx="${x(p[0])}" cy="${y(p[1])}" r="${(3 + 3 * Math.sqrt((p[2] || 1) / maxQ)).toFixed(1)}" fill="var(--blue)" fill-opacity=".8" stroke="#fff" stroke-width="1"><title>${p[2] || 1} @ ${fp(m, m.masked ? '***' : p[1])} · ${clock(p[0])}</title></circle>`).join('');
  const key = (c, t, dot) => `<span><i style="background:${c}${dot ? ';border-radius:50%;height:8px' : ''}"></i>${t}</span>`;
  return `<div class="chart-key">${key('var(--green)', 'Best bid')}${key('var(--red)', 'Best ask')}${key('var(--blue)', 'Trades', 1)}</div>
    <svg class="chart" viewBox="0 0 ${W} ${H}">${grid}
    <path d="${steps('b')}" fill="none" stroke="var(--green)" stroke-width="2" stroke-linejoin="round"/>
    <path d="${steps('a')}" fill="none" stroke="var(--red)" stroke-width="2" stroke-linejoin="round"/>
    ${dots}
    ${m.masked ? '' : `<text x="${P.l}" y="${H - 5}" font-size="11" fill="#9aa3af">${clock(t0)}</text><text x="${W - P.r}" y="${H - 5}" font-size="11" fill="#9aa3af" text-anchor="end">${end ? clock(t1) : 'now'}</text>`}</svg>`;
}

const phone = () => matchMedia('(max-width: 700px)').matches;

// ---------------------------------------------------------------- routing
function route() {
  const h = location.hash.replace(/^#\/?/, '');
  const [page, id] = h.split('/');
  return { page: page || 'home', id: +id || 0 };
}
let lastRoute = '';
function render() {
  const r = route(), key = r.page + r.id;
  if (key !== lastRoute) { lastRoute = key; $('#view').innerHTML = ''; $('#view')._h = null; window.scrollTo(0, 0); }
  document.querySelectorAll('[data-nav]').forEach(a => a.classList.toggle('on', a.dataset.nav === (r.page === 'viewers' ? 'admin' : r.page)));
  $('#nav-admin').hidden = !S.me?.admin;
  $('#btn-propose').textContent = S.me?.admin ? 'New market' : 'Propose market';
  renderUser();
  renderFlipPop();
  renderRFQPop();
  const acked = S.acked || (S.acked = {}), nt = S.me?.notices?.find(n => !acked[n.id]), dn = $('#dlg-notice');
  if (nt && !document.querySelector('dialog[open]')) {
    dn.dataset.id = nt.id; dn.dataset.mid = nt.marketId || '';
    $('#notice-title').textContent = nt.news ? '📰 News' + (S.news?.find(n => n.id === nt.id)?.by ? ' from ' + S.news.find(n => n.id === nt.id).by : '') : nt.marketId ? 'New market launched' : 'Message from the admin';
    $('#notice-view').hidden = !nt.marketId; $('#notice-ok').textContent = nt.marketId || nt.news ? 'Dismiss' : 'Understood';
    $('#notice-text').textContent = nt.text; $('#notice-time').textContent = sydney(nt.time, { weekday: 'short', hour: 'numeric', minute: '2-digit' }); dn.showModal(); }
  maybeAskPush();
  const nIn = (S.me?.rfqs || []).filter(q => q.to === S.me.id && q.status === 'OPEN').length + S.flips.filter(askedMe).length;
  setHTML($('#rfq-badge'), nIn ? `<span class="badge">${nIn}</span>` : '');
  if (r.page === 'm') renderMarket(r.id);
  else if (r.page === 'portfolio') renderPortfolio();
  else if (r.page === 'leaderboard') renderLeaderboard();
  else if (r.page === 'u') renderTrader(r.id);
  else if (r.page === 'trades') renderTape();
  else if (r.page === 'rfq') renderRFQ();
  else if (r.page === 'bots') renderBots();
  else if (r.page === 'desk') renderDesk(r.id);
  else if (r.page === 'admin') renderAdmin();
  else if (r.page === 'viewers') renderViewers();
  else renderHome();
}
function renderUser() {
  if (!S.me) return setHTML($('#userbox'), `<button class="btn" id="btn-login">Log in</button>`);
  const pnl = myTotal();
  setHTML($('#userbox'), `<a class="user-chip" href="#/portfolio"><b>${esc(S.me.realName || S.me.name)}${S.me.anon ? ' <span class="muted" title="Anonymous: others see ' + esc(S.me.name) + '">🕶</span>' : ''}</b><span class="num">${signed(pnl)}</span></a>
    <button class="link-btn" id="btn-logout" title="Log out">Log out</button>`);
}

// ---------------------------------------------------------------- home
// Settled Exotics drop off the home page (still reachable by link).
const settledExotic = m => m.status === 'SETTLED' && /exotic/i.test(seriesName(m.seriesId));
function visible() {
  const q = S.q.trim().toLowerCase();
  return S.markets.filter(m => {
    if (m.status === 'REJECTED' || settledExotic(m)) return false;
    if (q && !(m.question.toLowerCase().includes(q) || seriesName(m.seriesId).toLowerCase().includes(q))) return false;
    if (S.cat === 'proposed') return m.status === 'PROPOSED';
    if (m.status === 'PROPOSED') return false;
    if (S.cat === 'all') return true;
    if (S.cat === 'other') return m.seriesId === 0;
    return m.seriesId === +S.cat;
  }).sort((a, b) => ORDER[a.status] - ORDER[b.status] || b.volume - a.volume || a.id - b.id);
}
// Home groups markets by series: one block per lecture, one row per market.
function seriesWhen(s) {
  if (!s.starts) return '';
  const t = new Date(s.starts), hm = { hour: 'numeric', minute: '2-digit' };
  return `Live ${sydney(t, { weekday: 'short', day: 'numeric', month: 'short', ...hm })} · Resolves end of lecture (expected ${sydney(new Date(t.getTime() + RESOLVE_AFTER), hm)})`;
}
function valText(m) {
  if (m.masked) return masked(m);
  if (m.status === 'SETTLED') return m.kind === 'BINARY' ? (m.settle ? 'YES' : 'NO') : fp(m, m.settle);
  const h = headline(m);
  return h == null ? '—' : m.kind === 'BINARY' ? h + '%' : fp(m, h);
}
// The live counter a market settles from (its own, or its base count market's).
const counterOf = m => { const c = m.counted ? m : S.byId[m.of]; return c?.counted && !['SETTLED', 'REJECTED'].includes(c.status) ? c : null; };
// Sell is always left of Buy, like bid / ask, on every screen.
function srow(m) {
  const cnt = counterOf(m);
  const sub = [cnt ? `<span class="live-count">● ${cnt.count} so far</span>` : '', kindOrFair(m), `${kfmt(m.volume)} traded`, m.proposer ? 'by ' + esc(m.proposer) : ''].filter(Boolean).join(' · ');
  const btns = m.status === 'OPEN'
    ? `<button class="tbtn sell" data-trade="${m.id}" data-side="SELL">Sell ${m.bid != null ? fp(m, m.bid) : ''}</button><button class="tbtn buy" data-trade="${m.id}" data-side="BUY">Buy ${m.ask != null ? fp(m, m.ask) : ''}</button>`
    : pill(m);
  return `<a class="srow" href="#/m/${m.id}"><div><div class="q">${m.word ? `“${esc(m.word)}”` : esc(m.question)}</div><div class="sub">${sub}</div></div>
    <div class="val">${bigValue(m)}</div>${mini(m)}<div class="srow-btns">${btns}</div></a>`;
}
function seriesBlock(s, ms) {
  const st = ms.reduce((a, m) => ORDER[m.status] < ORDER[a] ? m.status : a, 'REJECTED');
  const vol = ms.reduce((a, m) => a + m.volume, 0);
  const newestFirst = /exotic/i.test(s.name); // Exotics: most recently proposed on top
  return `<section class="series"><div class="series-h"><div><h2>${esc(s.name)}</h2><div class="when">${seriesWhen(s) || `${ms.length} market${ms.length === 1 ? '' : 's'}`}</div></div>
    <div class="meta"><span>${kfmt(vol)} traded</span><span class="pill ${st}">${STATUS[st]}</span></div></div>
    ${ms.filter(m => !m.word).sort((a, b) => ORDER[a.status] - ORDER[b.status] || (newestFirst ? b.id - a.id : a.id - b.id)).map(srow).join('')}
</section>`;
}
const newsRow = n => `<div class="news-row"><span>${esc(n.text)}${S.byId[n.marketId] ? ` <a class="qlink" href="#/m/${n.marketId}">View market →</a>` : ''}</span><span class="muted">${n.by ? 'by ' + esc(n.by) + ' · ' : ''}${sydney(n.time, { weekday: 'short', hour: 'numeric', minute: '2-digit' })}</span></div>`;
// The post-news form: in Admin, and on the home page for traders allowed to post.
const NEWS_FORM = `<div class="panel"><h3>Post news</h3><form id="news-form" autocomplete="off"><label>Announce to everyone <span class="muted">(pops up for every trader, pushed if they have notifications on, and listed on the home page)</span><textarea id="nw-text" rows="2" maxlength="300" required></textarea></label>
  <div class="inline"><select id="nw-mk" aria-label="Market (optional)"></select><button class="btn btn-sm btn-dark">Post news</button></div></form><div id="nw-list" style="margin-top:12px"></div></div>`;
function syncNewsForm() {
  const sel = $('#nw-mk'), was = sel?.value;
  if (!sel) return;
  setHTML(sel, `<option value="0">No market (optional)</option>${S.markets.filter(m => m.status !== 'REJECTED').map(m => `<option value="${m.id}">${esc(m.question)}</option>`).join('')}`);
  if (was) sel.value = was;
  if (!sel.value) sel.value = '0';
  setHTML($('#nw-list'), (S.news || []).filter(n => S.me.admin || n.by === S.me.name).map(n => `<div class="news-row"><span>${esc(n.text)}</span><button class="btn btn-sm" data-newsdel="${n.id}">Delete</button></div>`).join(''));
}
function renderHome() {
  const v = $('#view');
  if (v._h !== 'home') v.innerHTML = `<div class="mock-bar"><b>Mock money today</b> — all $ amounts are mock (tick $1, mock). Nothing is paid out.</div><div id="home-news"></div><div id="home-post"></div><div id="home-login"></div><div class="tabs" id="tabs"></div><div id="groups"></div>`, v._h = 'home';
  setHTML($('#home-news'), S.news?.length ? `<div class="news"><h3>📰 News</h3>${S.news.slice(0, 3).map(newsRow).join('')}${S.news.length > 3 ? `<details><summary class="muted">Older</summary>${S.news.slice(3).map(newsRow).join('')}</details>` : ''}</div>` : '');
  setHTML($('#home-post'), S.me?.reporter ? NEWS_FORM : ''); syncNewsForm();
  setHTML($('#home-login'), S.me ? '' : `<div class="login-bar">Log in with your name to trade and propose markets.<button class="btn btn-dark btn-sm" data-login>Log in</button></div>`);
  const count = f => S.markets.filter(m => m.status !== 'REJECTED' && !settledExotic(m) && f(m)).length;
  const tabs = [['all', 'All', count(m => m.status !== 'PROPOSED')],
    ...S.series.map(s => [String(s.id), s.name, count(m => m.seriesId === s.id && m.status !== 'PROPOSED')]),
    ['other', 'Other', count(m => m.seriesId === 0 && m.status !== 'PROPOSED')],
    ['proposed', 'Proposed', count(m => m.status === 'PROPOSED')]];
  setHTML($('#tabs'), tabs.filter(([k, , c]) => k !== 'other' || c).map(([k, n, c]) => `<button class="tab ${S.cat === k ? 'on' : ''}" data-cat="${k}">${esc(n)}<span class="c">${c}</span></button>`).join(''));
  const list = visible();
  const groups = [...S.series, { id: 0, name: 'Other' }].map(s => ({ s, ms: list.filter(m => m.seriesId === s.id) })).filter(g => g.ms.length);
  const rank = g => Math.min(...g.ms.map(m => ORDER[m.status]));
  groups.sort((a, b) => rank(a) - rank(b)); // settled last, otherwise the admin's category order (stable sort)
  setHTML($('#groups'), (groups.length ? groups.map(g => seriesBlock(g.s, g.ms)).join('')
    : `<div class="empty">${S.cat === 'proposed' ? 'No proposals waiting.' : 'No markets right now.'} <br><br><button class="btn" data-propose>Propose one</button></div>`) + archivedBlock());
}
// While nothing is on, the settled Exotics that dropped off the home page come back below, newest first.
function archivedBlock() {
  if (S.cat === 'proposed' || S.markets.some(m => ['OPEN', 'AUCTION', 'PENDING', 'CLOSED'].includes(m.status))) return '';
  const q = S.q.trim().toLowerCase();
  const ms = S.markets.filter(m => settledExotic(m) && (S.cat === 'all' || m.seriesId === +S.cat)
    && (!q || m.question.toLowerCase().includes(q) || seriesName(m.seriesId).toLowerCase().includes(q))).sort((a, b) => b.id - a.id);
  return ms.length ? `<section class="series"><div class="series-h"><div><h2>Archived</h2><div class="when">${ms.length} settled market${ms.length === 1 ? '' : 's'}</div></div>
    <div class="meta"><span>${kfmt(ms.reduce((a, m) => a + m.volume, 0))} traded</span></div></div>${ms.map(srow).join('')}</section>` : '';
}

// ---------------------------------------------------------------- coin flips
// Open requests are cards on the RFQ page, and nowhere else; anyone can take the other side. The
// server draws the result when the coin lands, so nothing here knows it early.
// Cards are kept and updated in place: rebuilding one would restart its animation.
const LAND_MS = 1200; // matches the landing animation in style.css
const COIN = `<div class="coin-toss"><div class="coin"><i class="cf ch">H</i><i class="cf ct">T</i></div></div><div class="coin-sh"></div>`;
const side = s => s === 'HEADS' ? 'heads' : 'tails', otherSide = s => s === 'HEADS' ? 'tails' : 'heads';
const inFlip = f => !!S.me && (f.from === S.me.name || f.to === S.me.name);
const askedMe = f => !!S.me && f.status === 'OPEN' && f.ask === S.me.name;
const landed = f => f.status === 'DONE' && !((S.landing || {})[f.id] > Date.now()); // result can be shown
const flipWinner = f => f.result === f.call ? f.from : f.to;
const bucks = f => '$' + f.stake / 100;
const flipMsg = f => flipWinner(f) === S.me.name ? `You won ${bucks(f)}!` : `You lost ${bucks(f)}`;
// While your coin lands, your P&L stays as it was, so it doesn't give the result away.
const flipPnl = () => S.flipHold ?? S.me.flipPnl ?? 0;
function checkFlips() {
  const was = S.flipSt, st = S.flipSt = {};
  for (const f of S.flips) {
    st[f.id] = f.status;
    if (!was) continue;
    if (f.status === 'DONE' && was[f.id] && was[f.id] !== 'DONE') {
      (S.landing || (S.landing = {}))[f.id] = Date.now() + LAND_MS;
      const mine = inFlip(f);
      if (mine) S.flipHold ??= S.me.flipPnl || 0;
      setTimeout(() => {
        delete S.landing[f.id];
        if (mine) S.flipHold = null;
        const d = $('#dlg-flip');
        if (mine && S.me && !(d.open && +d.dataset.id === f.id)) toast(`🪙 ${flipMsg(f)} (coin flip, ${side(f.result)})`);
        render();
      }, LAND_MS);
    } else if (f.status === 'DECLINED' && was[f.id] === 'OPEN' && inFlip(f)) toast(`🪙 ${f.ask} passed on your flip`);
  }
}
// The coin wobbles on the caller's side while waiting, spins in the air, then lands on the result.
function setCoin(el, f) {
  const st = f.status === 'OPEN' ? 'idle' : f.status === 'DECLINED' ? 'still' : f.status === 'FLIPPING' ? 'spin' : ['spin', 'land'].includes(el.dataset.st) ? 'land' : 'still';
  const cls = `coin-stage ${st}${(f.result || f.call) === 'TAILS' ? ' tails' : ''}`;
  el.dataset.st = st;
  if (el.className !== cls) el.className = cls;
}
function flipCard(el, f) {
  const nm = n => n === S.me?.name ? 'You' : esc(n), mine = f.from === S.me?.name;
  let q, sub, btn;
  if (f.status === 'OPEN') {
    q = mine ? `Your flip for ${bucks(f)}` : `${esc(f.from)} wants to flip ${f.ask ? (askedMe(f) ? 'you' : esc(f.ask)) + ' ' : ''}for ${bucks(f)}`;
    sub = mine ? `You have ${side(f.call)} · waiting for ${esc(f.ask || 'someone')}` : f.ask && !askedMe(f) ? `${esc(f.from)}: ${side(f.call)} · ${esc(f.ask)}: ${otherSide(f.call)}` : `They have ${side(f.call)} · you'd get ${otherSide(f.call)}`;
    btn = mine ? `<button class="tbtn flip-btn ghost" data-flipcancel="${f.id}">Cancel request</button>` : f.ask && !askedMe(f) ? `<span class="pill">Waiting for ${esc(f.ask)}</span>`
      : `${f.ask ? `<button class="tbtn flip-btn ghost" data-flipno="${f.id}">Decline</button>` : ''}<button class="tbtn flip-btn" data-fliptake="${f.id}">Take ${otherSide(f.call)} for ${bucks(f)}</button>`;
  } else if (f.status === 'DECLINED') {
    q = `${esc(f.ask)} passed on your flip`; sub = `${bucks(f)} · you had ${side(f.call)}`;
    btn = `<button class="tbtn flip-btn ghost" data-flipcancel="${f.id}">Dismiss</button>`;
  } else if (landed(f)) {
    const w = flipWinner(f);
    q = `${nm(w)} won ${bucks(f)} off ${w === f.from ? nm(f.to).replace('You', 'you') : nm(f.from).replace('You', 'you')}`;
    sub = `Landed ${side(f.result)} · ${clock(f.lands)}`;
    btn = `<span class="pill SETTLED">Settled</span>`;
  } else {
    q = `${nm(f.from)} vs ${nm(f.to).replace('You', 'you')}`;
    sub = `${nm(f.from)}: ${side(f.call)} · ${nm(f.to)}: ${otherSide(f.call)}`;
    btn = `<span class="pill">In the air…</span>`;
  }
  setHTML($('.q', el), q); setHTML($('.sub', el), sub); setHTML($('.val', el), bucks(f)); setHTML($('.srow-btns', el), btn);
  setCoin($('.coin-stage', el), f);
  el.classList.toggle('won', landed(f) && inFlip(f) && flipWinner(f) === S.me.name);
}
function renderFlips() {
  const box = $('#flips'), F = S.flipForm;
  if (!box) return; // not on the RFQ page
  if (pressing) { held = true; return; }
  if (!box.firstElementChild) box.innerHTML = `<section class="series flips"><div class="series-h"><div><h2>Coin flips</h2><div class="when">Up to $50 a side · counts in your main P&amp;L, not equal-weighted</div></div></div>
    <form class="srow flip-card" id="flip-form" autocomplete="off"><div><div class="q">Flip a coin</div><div class="sub">Winner takes the other's stake</div></div>
      <div class="fc-mid"><div class="coin-stage still">${COIN}</div><div class="fc-ctl"><div class="fc-seg"><button type="button" data-fcall="HEADS">Heads</button><button type="button" data-fcall="TAILS">Tails</button></div>
        <span class="pick-wrap"><input id="fl-to" placeholder="Anyone, or a name" autocomplete="off" aria-label="Who to ask (blank: anyone)"><div class="pick-list" hidden></div></span>
        <div class="fc-stake"><span>$</span><input id="fl-stake" type="number" inputmode="numeric" min="1" max="50" step="1" required aria-label="Stake in dollars">${[5, 20, 50].map(n => `<button type="button" data-fstake="${n}">${n}</button>`).join('')}</div></div></div>
      <div class="srow-btns"><button class="tbtn flip-btn" id="fl-go"></button></div></form></section>`, $('#fl-stake').value = F.stake, $('#fl-to').value = F.to;
  const out = S.me && S.flips.some(f => f.status === 'OPEN' && f.from === S.me.name), go = $('#fl-go');
  $('#flip-form .coin-stage').classList.toggle('tails', F.call === 'TAILS');
  document.querySelectorAll('[data-fcall]').forEach(b => b.classList.toggle('on', b.dataset.fcall === F.call));
  go.disabled = !!out;
  go.textContent = !S.me ? 'Log in to flip' : out ? 'You have a request out' : `${F.to.trim() ? 'Ask for' : 'Request'} ${side(F.call)}${+F.stake ? ` for $${+F.stake}` : ''}`;
  // Everything live, plus the latest results.
  const done = S.flips.filter(f => f.status === 'DONE').sort((a, b) => new Date(b.lands) - new Date(a.lands)).slice(0, 3);
  const fs = S.flips.filter(f => f.status === 'DECLINED' ? inFlip(f) : f.status !== 'DONE' || done.includes(f));
  const grid = $('.flips', box), keep = new Set(fs.map(f => 'fl-' + f.id));
  grid.querySelectorAll('[id^="fl-"].flip-card').forEach(el => { if (!keep.has(el.id)) el.remove(); });
  let at = $('#flip-form').nextElementSibling;
  for (const f of fs) {
    let el = document.getElementById('fl-' + f.id);
    if (!el) {
      el = document.createElement('div'); el.id = 'fl-' + f.id; el.className = 'srow flip-card';
      el.innerHTML = `<div><div class="q"></div><div class="sub"></div></div><div class="val"></div><div class="fc-mid"><div class="coin-stage">${COIN}</div></div><div class="srow-btns"></div>`;
      grid.insertBefore(el, at); // the others stay put: moving one would restart its coin
    } else at = el.nextElementSibling;
    flipCard(el, f);
  }
}
// Your own flip plays big in the middle of the screen, wherever you are on the
// site. A flip someone asks you for by name pops up there too, to take or decline.
document.body.insertAdjacentHTML('beforeend', `<dialog id="dlg-flip" class="dlg" tabindex="-1"><h2 id="flip-t"></h2><div class="muted" id="flip-s"></div><div class="coin-stage big" id="flip-coin">${COIN}</div><div id="flip-conf"></div>
  <div id="flip-b"></div></dialog>`);
function renderFlipPop() {
  const d = $('#dlg-flip');
  let f = d.open && S.flips.find(x => x.id === +d.dataset.id);
  if (d.open && (!f || !inFlip(f) && !askedMe(f))) return d.close();
  if (!f) {
    const fs = S.flips.filter(x => !S.flipHid?.[x.id + x.status]);
    f = fs.find(x => x.status === 'FLIPPING' && inFlip(x)) || fs.find(askedMe);
    if (!f || pressing || document.querySelector('dialog[open]')) return;
    d.dataset.id = f.id; $('#flip-coin').dataset.st = ''; $('#flip-conf').innerHTML = '';
    S.flipPopAt = Date.now();
    d.showModal(); d.focus(); // not on a button: a stray Enter would take it
  }
  // Each stage pops up once: closing it early leaves a toast with the result.
  (S.flipHid || (S.flipHid = {}))[f.id + f.status] = true;
  if (askedMe(f) && !document.hidden && S.flipSeen !== f.id) { S.flipSeen = f.id; cmd('flip.seen', { flipId: f.id }).catch(() => { S.flipSeen = 0; }); }
  const ask = askedMe(f), mine = f.from === S.me.name, show = landed(f), won = show && flipWinner(f) === S.me.name;
  setHTML($('#flip-t'), show ? `<span class="${won ? 'pos' : 'neg'}">${flipMsg(f)}</span>` : ask ? `${esc(f.from)} wants to flip you for ${bucks(f)}` : `Flipping for ${bucks(f)}`);
  setHTML($('#flip-b'), ask ? `<button type="button" class="btn" data-close>Later</button> <button type="button" class="btn" data-flipno="${f.id}">Decline</button> <button type="button" class="btn btn-dark" data-fliptake="${f.id}">Take ${otherSide(f.call)}</button>`
    : `<button type="button" class="btn btn-dark" data-close>Close</button>`);
  setHTML($('#flip-s'), show ? `It landed ${side(f.result)}` : `You: <b>${mine ? side(f.call) : otherSide(f.call)}</b> · ${esc(mine ? f.to : f.from)}: <b>${mine ? otherSide(f.call) : side(f.call)}</b>`);
  setCoin($('#flip-coin'), f); $('#flip-coin').classList.add('big');
  if (won && !$('#flip-conf').firstChild) $('#flip-conf').innerHTML = Array.from({ length: 28 }, (_, i) => { const a = Math.random() * 2 * Math.PI, r = 70 + Math.random() * 110;
    return `<i style="--x:${(Math.cos(a) * r).toFixed()}px;--y:${(Math.sin(a) * r).toFixed()}px;--t:${(Math.random() * 720 - 360).toFixed()}deg;background:${['#f5b301', '#04af52', '#2e5cff', '#df0c10'][i % 4]}"></i>`; }).join('');
}
document.addEventListener('visibilitychange', () => { if (!document.hidden && $('#dlg-flip').open) renderFlipPop(); });
// Portfolio: your finished flips.
function flipPanel() {
  const fs = S.me.flips || [];
  if (!fs.length) return '';
  return `<div class="panel"><h3>Coin flips <span class="muted" style="font-size:13px;font-weight:480">${signed(flipPnl())} · in P&amp;L, not equal-weighted</span></h3><table><tr><th>Time</th><th>Against</th><th>You had</th><th>Landed</th><th class="r">P&amp;L</th></tr>
    ${fs.map(f => { const mine = f.from === S.me.name; return `<tr><td class="muted">${clock(f.lands)}</td><td>${esc(mine ? f.to : f.from)}</td><td>${mine ? side(f.call) : otherSide(f.call)}</td><td>${side(f.result)}</td><td class="r">${signed(flipWinner(f) === S.me.name ? f.stake : -f.stake)}</td></tr>`; }).join('')}</table></div>`;
}

// ---------------------------------------------------------------- market page
function renderMarket(id) {
  const v = $('#view'), m = S.byId[id];
  if (!m) return setHTML(v, `<div class="empty">Market not found. <a href="#/" class="qlink">Back to markets</a></div>`);
  if (v._h !== 'mk') {
    v._h = 'mk';
    v.innerHTML = `<div id="mk-head"></div><div class="layout"><div>
      <div class="panel" id="mk-top"><div id="mk-stats"></div><div id="mk-chart"></div></div>
      <div id="mk-banner"></div><div class="panel" id="mk-legs"></div><div class="panel" id="mk-count"></div><div class="panel" id="mk-res"></div>
      <div class="cols2"><div class="panel" id="mk-bookp"><h3 id="mk-book-h">Order book</h3><div id="mk-book"></div></div>
      <div class="panel" id="mk-tradesp"><h3>Recent trades</h3><div id="mk-trades"></div></div></div>
      <div class="panel" id="mk-chatp"><h3 class="chat-h">Chat <span class="muted chat-all">· all markets</span><span id="mk-notif"></span></h3><div class="chat" id="mk-chat"></div>
        <form id="chat-form" class="chat-form" autocomplete="off"><div class="mention-box" id="chat-sug" hidden></div><input id="chat-in" maxlength="300" placeholder="Say something… (@ to mention)"><button class="btn btn-dark btn-sm">Send</button></form></div></div>
      <div class="side"><div class="panel ticket" id="mk-ticket"></div><div class="panel" id="mk-rfq"></div><div class="panel" id="mk-mine"></div><div class="panel" id="mk-hold"></div><div class="panel" id="mk-sib"></div><div class="panel admin-box" id="mk-admin" hidden></div></div></div><div class="dock" id="mk-dock"></div>`;
  }
  const ser = seriesName(m.seriesId);
  setHTML($('#mk-head'), `<div class="crumbs"><a href="#/" data-cat="all">Markets</a> › <a href="#/" data-cat="${m.seriesId || 'other'}">${esc(ser || 'Other')}</a>${startLabel(m, true)}</div>
    <div class="mk-head"><div><h1>${esc(m.question)}</h1>
    <div class="mk-sub">${pill(m)}<span>${kindDesc(m)}</span>${m.proposer ? `<span>· Proposed by <b>${esc(m.proposer)}</b></span>` : ''}</div>
    ${m.description ? `<div class="mk-desc">${esc(m.description)}</div>` : ''}</div></div>`);
  const d = S.details[id] || { bids: [], asks: [], trades: [], chart: [] };
  setHTML($('#mk-stats'), `<div class="stats">
    <div class="stat"><div class="k">${m.status === 'SETTLED' ? 'Result' : m.status === 'AUCTION' ? 'Indicative' : m.kind === 'BINARY' ? 'Chance' : 'Price'}</div><div class="v">${m.masked ? masked(m) : m.status === 'SETTLED' ? (m.kind === 'BINARY' ? (m.settle ? 'YES' : 'NO') : fp(m, m.settle)) : (() => { const h = headline(m); return h == null ? '—' : m.kind === 'BINARY' ? h + '%' : fp(m, h); })()}</div></div>
    <div class="stat"><div class="k">Best bid</div><div class="v pos">${m.status === 'AUCTION' ? '—' : fp(m, m.bid)}</div></div>
    <div class="stat"><div class="k">Best ask</div><div class="v neg">${m.status === 'AUCTION' ? '—' : fp(m, m.ask)}</div></div>
    <div class="stat"><div class="k">Last</div><div class="v">${fp(m, m.last)}</div></div>
    <div class="stat"><div class="k">Volume</div><div class="v">${m.volume}</div></div></div>`);
  setHTML($('#mk-chart'), chart(m));
  setHTML($('#mk-banner'), m.status === 'AUCTION' ? `<div class="banner">🔔 <b>Opening auction.</b> Orders collect without trading, then everything that crosses fills at one price when the market opens${m.auctionEnds ? ` in <b data-ends="${m.auctionEnds}">${left(m.auctionEnds)}</b>` : ''}.
      Indicative open: <b>${m.indPrice != null ? fp(m, m.indPrice) : '—'}</b> · <b>${m.indVol || 0}</b> would match.</div>`
    : m.status === 'PENDING' ? `<div class="banner done">This market hasn't opened yet.</div>`
    : m.status === 'PROPOSED' ? `<div class="banner done">Proposed — waiting for the admin to approve it.</div>` : '');
  $('#mk-book-h').textContent = m.status === 'AUCTION' ? 'Auction book' : 'Order book';
  setHTML($('#mk-book'), book(m, d));
  const tm = !phone(); // phones drop the time column so names fit
  setHTML($('#mk-trades'), d.trades.length ? `<table class="trades"><colgroup>${tm ? '<col class="c-t">' : ''}<col class="c-p"><col class="c-q"><col><col></colgroup><tr>${tm ? '<th>Time</th>' : ''}<th class="r">Price</th><th class="r">Qty</th><th>Buyer</th><th>Seller</th></tr>${mergeFills(d.trades).slice(0, 10).map(t =>
    `<tr class="${S.me && (t.buyer === S.me.name || t.seller === S.me.name) ? 'my' : ''}">${tm ? `<td class="muted">${clock(t.time)}</td>` : ''}<td class="r ${t.aggressor === 'BUY' ? 'pos' : t.aggressor === 'SELL' ? 'neg' : ''}">${fp(m, t.price)}${t.aggressor ? '' : ' <span class="muted" style="font-size:11px">auction</span>'}</td><td class="r">${t.qty}</td><td class="who">${who(t.buyer)}</td><td class="who">${who(t.seller)}</td></tr>`).join('')}</table>`
    : `<div class="book-empty">No trades yet</div>`);
  fitNames();
  renderChat();
  setHTML($('#mk-notif'), S.me && window.Notification?.permission === 'default' ? `<button class="link-btn" data-notif="1">🔔 Alert me when I'm @mentioned</button>` : '');
  renderLegs(m);
  renderCounter(m);
  renderResolution(m);
  renderTicket(m);
  renderMine(m);
  const rq = $('#mk-rfq'); rq.hidden = m.status !== 'OPEN';
  setHTML(rq, rq.hidden ? '' : `<div class="rfq-cta"><div><b>Request a quote</b><div class="muted">Ask one trader for a price, your size and tick.</div></div><button class="btn btn-sm" data-rfqmk="${m.id}">RFQ</button></div>`);
  renderDock(m);
  renderHolders(m, d.holders || []);
  renderSiblings(m);
  renderMarketAdmin(m);
}
// Keeps the view pinned to the newest message unless you've scrolled up to read.
// One chat for everyone, shown on every market page; a message sent from
// another market is tagged with a link to it.
function renderChat() {
  const el = $('#mk-chat'), cs = S.chat || [], here = route().id, atEnd = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
  const from = c => { const m = c.marketId !== here && S.byId[c.marketId]; return m ? ` <a class="msg-from" href="#/m/${m.id}">${esc(m.word ? `“${m.word}”` : m.question)}</a>` : ''; };
  setHTML(el, cs.length ? cs.map(c => `<div class="msg${c.name === S.me?.name ? ' me' : ''}${pings(c.text) ? ' ping' : ''}"><span class="msg-h"><b>${who(c.name)}</b> <span class="muted">${clock(c.time)}</span>${from(c)}<button class="react-add" data-rpick="${c.id}" title="React">+🙂</button></span><span class="msg-t">${mentions(c.text)}</span>${reacts(c)}</div>`).join('')
    : `<div class="book-empty">No messages yet. Say hi.</div>`);
  if (atEnd || !el._seen) el.scrollTop = el.scrollHeight;
  el._seen = true;
  $('#chat-in').placeholder = S.me ? 'Say something… (@ to mention)' : 'Log in to chat';
}
// Emoji reactions: chips under a message (click to toggle yours); the + in
// its header opens the picker.
const EMOJIS = ['👍', '👎', '😂', '🔥', '🚀', '💀', '👀', '❤️'];
function reacts(c) {
  const rs = c.reacts || [], open = S.rpick === c.id;
  if (!rs.length && !open) return '';
  return `<div class="reacts">${rs.map(r => `<button class="react${r.names.includes(S.me?.name) ? ' on' : ''}" data-react="${r.emoji}" data-cid="${c.id}" title="${esc(r.names.join(', '))}">${r.emoji} <span>${r.names.length}</span></button>`).join('')}${open ? `<div class="react-pick">${EMOJIS.map(em => `<button data-react="${em}" data-cid="${c.id}">${em}</button>`).join('')}</div>` : ''}</div>`;
}
// @mentions: names are first_last (letters, - and ' inside) or admin.
const MENTION = /@([a-z][a-z'-]*_[a-z][a-z'-]*|admin)\b/gi;
const pings = t => !!S.me && [...t.matchAll(MENTION)].some(x => x[1].toLowerCase() === S.me.name);
const mentions = t => esc(t).replace(/@([a-z][a-z-]*(?:&#39;[a-z-]*)*_[a-z][a-z-]*(?:&#39;[a-z-]*)*|admin)\b/gi,
  (all, n) => `<span class="mention${n.replace(/&#39;/g, "'").toLowerCase() === S.me?.name ? ' me' : ''}">${all}</span>`);
// Ping alerts: a toast (click to open the market), a system notification
// while the tab is in the background, and an unread count in the tab title.
// The last chat id handled is kept per user, so pings missed while away show
// once on the next visit and old ones never replay.
const baseTitle = document.title;
let unread = 0;
function askNotify() { if (window.Notification?.permission === 'default') Notification.requestPermission().then(() => render()); }
function checkPings() {
  if (!S.me) return;
  const key = 'qt_ping_' + S.me.name, saved = localStorage.getItem(key);
  const msgs = (S.chat || []).map(c => ({ c, mid: c.marketId }));
  const top = msgs.reduce((a, x) => Math.max(a, x.c.id), +saved || 0);
  if (saved === null) return localStorage.setItem(key, top); // new device: start from now
  const fresh = msgs.filter(x => x.c.id > +saved && x.c.name !== S.me.name && pings(x.c.text)).sort((a, b) => a.c.id - b.c.id);
  localStorage.setItem(key, top);
  if (!fresh.length) return;
  const r = route(), hidden = document.hidden;
  const seen = fresh.filter(x => hidden || r.page !== 'm'); // market pages show the chat
  if (!seen.length) return;
  if (hidden) { unread += seen.length; document.title = `(${unread}) ${baseTitle}`; }
  for (const { c, mid } of seen.slice(-3)) {
    const m = S.byId[mid] || S.markets.find(x => x.status === 'OPEN') || S.markets[0];
    const go = m ? `#/m/${m.id}` : '#/';
    const t = document.createElement('div');
    t.className = 'toast ping'; t.textContent = `💬 ${c.name} mentioned you in chat: ${c.text}`;
    t.onclick = () => { location.hash = go; t.remove(); };
    $('#toasts').append(t); setTimeout(() => t.remove(), 10000);
    if (hidden && window.Notification?.permission === 'granted') {
      const n = new Notification(`${c.name} mentioned you`, { body: c.text, tag: 'ping' + c.id });
      n.onclick = () => { window.focus(); location.hash = go; n.close(); };
    }
  }
}
document.addEventListener('visibilitychange', () => { if (!document.hidden && unread) { unread = 0; document.title = baseTitle; } });
// Everyone we know of, for the @ suggestions: chat, this market's holders and
// trades first, then the leaderboard.
function mentionNames() {
  const d = S.details[route().id] || {}, seen = new Set();
  for (const n of [...(S.chat || []).map(c => c.name).reverse(), ...(d.holders || []).map(h => h.name),
    ...(d.trades || []).flatMap(t => [t.buyer, t.seller]), ...(S.lb || []).map(r => r.name)]) if (n) seen.add(n);
  seen.delete(S.me?.name);
  return [...seen];
}
const sug = { list: [], i: 0 };
function suggest() {
  const inp = $('#chat-in'), box = $('#chat-sug');
  if (!inp || !box) return;
  const m = inp.value.slice(0, inp.selectionStart).match(/(?:^|\s)@([a-z'_-]*)$/i);
  const q = m ? m[1].toLowerCase() : null;
  sug.list = q === null ? [] : mentionNames().filter(n => n.startsWith(q) || n.split('_').some(p => p.startsWith(q))).slice(0, 6);
  sug.i = Math.min(sug.i, Math.max(sug.list.length - 1, 0));
  box.hidden = !sug.list.length;
  box.innerHTML = sug.list.map((n, i) => `<div class="mention-opt${i === sug.i ? ' on' : ''}" data-mention="${esc(n)}">@${esc(n)}</div>`).join('');
}
function pickMention(n) {
  const inp = $('#chat-in'), pos = inp.selectionStart;
  const before = inp.value.slice(0, pos).replace(/@[a-z'_-]*$/i, '@' + n + ' ');
  inp.value = before + inp.value.slice(pos).replace(/^\S*\s?/, '');
  inp.setSelectionRange(before.length, before.length);
  inp.focus(); sug.i = 0; suggest();
}
document.addEventListener('keydown', e => {
  if (e.target.id !== 'chat-in' || !sug.list.length || $('#chat-sug').hidden) return;
  if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { sug.i = (sug.i + (e.key === 'ArrowDown' ? 1 : sug.list.length - 1)) % sug.list.length; suggest(); }
  else if (e.key === 'Tab' || e.key === 'Enter') pickMention(sug.list[sug.i]);
  else if (e.key === 'Escape') $('#chat-sug').hidden = true;
  else return;
  e.preventDefault();
});
document.addEventListener('mousedown', e => {
  const o = e.target.closest('[data-mention]');
  if (o) { e.preventDefault(); pickMention(o.dataset.mention); }
});
document.addEventListener('focusout', e => { if (e.target.id === 'chat-in') setTimeout(() => { const b = $('#chat-sug'); if (b) b.hidden = true; }, 0); });
// Shrink each buyer/seller name until it fits its column on one line (13px
// down to 10px); only a name too long even at 10px wraps.
function fitNames() {
  document.querySelectorAll('.trades .who').forEach(td => {
    td.style.fontSize = ''; td.style.whiteSpace = 'nowrap';
    for (let f = 13; td.scrollWidth > td.clientWidth && f > 10; f -= 0.5) td.style.fontSize = f - 0.5 + 'px';
    if (td.scrollWidth > td.clientWidth) td.style.whiteSpace = '';
  });
}
addEventListener('resize', () => requestAnimationFrame(fitNames));
// Back-to-back fills in one market between the same two traders at the same
// price (nothing else traded in between) show as one row with the total qty.
// Expects one market's trades, newest first.
function mergeFills(ts) {
  const out = [];
  for (const t of ts) {
    const p = out[out.length - 1];
    if (p && p.m === t.m && p.price === t.price && p.buyer === t.buyer && p.seller === t.seller && p.aggressor === t.aggressor) p.qty += t.qty;
    else out.push({ ...t });
  }
  return out;
}
const who = n => n === S.me?.name ? '<b>You</b>' : esc(n);
// A side of the book with a spread's implied levels merged in (after real
// orders at the same price), best first, at most n rows.
function bookSide(d, side, n) {
  const real = d[side] || [], imp = (side === 'bids' ? d.impliedBids : d.impliedAsks) || [], sgn = side === 'bids' ? -1 : 1;
  return [...real, ...imp.map(l => ({ ...l, imp: true }))].sort((a, b) => sgn * (a.price - b.price) || (a.imp ? 1 : 0) - (b.imp ? 1 : 0)).slice(0, n);
}
const impTag = '<span class="imp-tag" title="Implied by orders in the two markets behind this spread">implied</span>';
function book(m, d) {
  const asks = bookSide(d, 'asks', 8), bids = bookSide(d, 'bids', 8);
  if (!bids.length && !asks.length) return `<div class="book-empty">${m.status === 'OPEN' || m.status === 'AUCTION' ? 'No orders yet — be the first.' : 'Book is empty.'}</div>`;
  const maxQ = Math.max(1, ...asks.map(l => l.qty), ...bids.map(l => l.qty));
  const mine = (side, price) => S.me ? S.me.orders.filter(o => o.marketId === m.id && o.side === side && o.price === price).reduce((a, o) => a + o.remaining, 0) : 0;
  const row = (l, cls, side) => { const q = l.imp ? 0 : mine(cls === 'bid' ? 'BUY' : 'SELL', l.price);
    return `<tr class="${cls}${q ? ' my' : ''}${l.imp ? ' imp' : ''}" data-price="${l.price}" data-side="${side}"><td class="p">${fp(m, l.price)}${l.imp ? impTag : ''}</td><td class="r">${l.qty}<span class="bar" style="width:${l.qty / maxQ * 100}%"></span></td>
      <td class="r you">${q ? `${q} <button class="x-btn" title="Cancel your orders at ${fp(m, l.price)}" data-cxside="${cls === 'bid' ? 'BUY' : 'SELL'}" data-cxprice="${l.price}">✕</button>` : ''}</td></tr>`; };
  const spread = m.status !== 'AUCTION' && bids.length && asks.length ? `Spread ${fp(m, asks[0].price - bids[0].price)}` : m.status === 'AUCTION' ? 'Bids ▼ · Asks ▲ (may cross until the open)' : '';
  return `<table class="book"><tr><th>Price</th><th class="r">Qty</th><th class="r">You</th></tr>
    ${asks.slice().reverse().map(l => row(l, 'ask', 'BUY')).join('')}
    <tr class="mid"><td colspan="3">${spread || '&nbsp;'}</td></tr>
    ${bids.map(l => row(l, 'bid', 'SELL')).join('')}</table>`;
}

// The ticket is rebuilt only when the market or its status changes, so typing isn't interrupted.
function renderTicket(m) {
  const el = $('#mk-ticket'), T = S.ticket, gto = gtoOK(m), key = m.id + m.status + (S.me ? 1 : 0) + gto;
  if (T.mid !== m.id) { Object.assign(T, { mid: m.id, side: T.side === 'QUOTE' ? 'QUOTE' : 'BUY', price: '', theo: '', spread: '', ao: false, exp: 'gto' }); }
  if (T.exp === 'gto' && !gto) T.exp = 'gtc';
  if (el._k === key) return updateTicket(m);
  el._k = key;
  if (m.status !== 'OPEN' && m.status !== 'AUCTION') {
    el.innerHTML = `<div class="closed-note">${m.status === 'SETTLED' ? `Settled at <b>${m.kind === 'BINARY' ? (m.settle ? 'YES' : 'NO') : fp(m, m.settle)}</b>.` : 'Trading is not open.'}</div>`;
    return;
  }
  const unit = m.kind === 'BINARY' ? '¢' : '';
  el.innerHTML = `${m.status === 'OPEN' ? '<div class="quick" id="t-quick"></div>' : ''}<div class="seg"><button class="sell" data-tside="SELL">Sell${m.kind === 'BINARY' ? ' Yes' : ''}</button><button class="buy" data-tside="BUY">Buy${m.kind === 'BINARY' ? ' Yes' : ''}</button><button class="quote" data-tside="QUOTE">Quote</button></div>
    <form id="ticket-form" autocomplete="off">
      <label id="t-price-row">Limit price ${unit ? `<span class="muted">(¢)</span>` : ''}<div class="stepper"><button type="button" data-step="-1">−</button><input id="t-price" inputmode="${keypad(m)}" placeholder="${m.kind === 'BINARY' ? '0 – 100' : 'price'}"><button type="button" data-step="1">+</button></div></label>
      <div class="two" id="t-quote-row"><label>Theo${unit ? ` <span class="muted">(¢)</span>` : ''}<input id="t-theo" inputmode="${keypad(m)}" placeholder="fair value"></label>
        <label>Spread${unit ? ` <span class="muted">(¢)</span>` : ''}<input id="t-spread" inputmode="decimal" placeholder="width"></label></div>
      <label>Quantity<input id="t-qty" type="number" min="1" max="5" step="1"></label>
      <label>Expires<select id="t-exp">${gto ? `<option value="gto">Good till live (${sydney(startsOf(m), { hour: 'numeric', minute: '2-digit' })})</option>` : ''}<option value="gtc">Good till cancelled</option><option value="60">In 1 minute</option><option value="300">In 5 minutes</option>
        <option value="900">In 15 minutes</option><option value="3600">In 1 hour</option><option value="custom">At a time…</option></select></label>
      <label id="t-custom-row" hidden>Expiry time<input id="t-custom" type="datetime-local" step="1"></label>
      ${m.status === 'AUCTION' ? `<label class="check"><input type="checkbox" id="t-ao"> <span>Auction only<br><span class="muted">Cancelled if it doesn't fill at the open.</span></span></label>` : ''}
      <div class="summary" id="t-sum"></div>
      <button class="btn submit" id="t-submit" type="submit"></button>
    </form>`;
  $('#t-price').value = T.price; $('#t-theo').value = T.theo; $('#t-spread').value = T.spread; $('#t-qty').value = T.qty; $('#t-exp').value = T.exp; $('#t-custom').value = T.custom;
  if ($('#t-ao')) $('#t-ao').checked = T.ao;
  updateTicket(m);
}
function parsePrice(m, s) {
  if (String(s).trim() === '') return null;
  const v = Number(String(s).replace(/[−–—]/g, '-')); // phones may type a dash for minus
  if (!isFinite(v)) return null;
  return Math.round(v * per(m));
}
function updateTicket(m) {
  const T = S.ticket, f = $('#ticket-form');
  if (!f) return;
  if ($('#t-quick')) setHTML($('#t-quick'), `<button class="qbtn sell" data-quick="SELL" ${m.bid == null ? 'disabled' : ''}>Market Sell<b>1 @ ${fp(m, m.bid)}</b></button>
    <button class="qbtn buy" data-quick="BUY" ${m.ask == null ? 'disabled' : ''}>Market Buy<b>1 @ ${fp(m, m.ask)}</b></button>`);
  document.querySelectorAll('[data-tside]').forEach(b => b.classList.toggle('on', b.dataset.tside === T.side));
  $('#t-custom-row').hidden = T.exp !== 'custom';
  const p = parsePrice(m, T.price), q = Math.floor(+T.qty) || 0, buy = T.side === 'BUY', quote = T.side === 'QUOTE';
  $('#t-price-row').hidden = quote; $('#t-quote-row').hidden = !quote;
  const sub = $('#t-submit');
  if (quote) {
    const qp = quotePrices(m), ok = qp && q;
    sub.className = 'btn submit btn-dark';
    sub.textContent = !S.me ? 'Log in to trade' : ok ? `Quote ${q} × ${fp(m, qp.bid)} / ${fp(m, qp.ask)}` : 'Quote';
    let sum = qp ? `<div><span>Bid / Ask</span><b>${fp(m, qp.bid)} / ${fp(m, qp.ask)}</b></div>` : '';
    sum += `<div><span>Replaces</span><b>your orders here</b></div>`;
    const exp = expiryDate();
    if (exp) sum += `<div><span>Expires</span><b>${clock(exp.getTime() - S.offset)}</b></div>`;
    return setHTML($('#t-sum'), sum);
  }
  sub.className = 'btn submit ' + (buy ? 'btn-green' : 'btn-red');
  sub.textContent = S.me ? `${buy ? 'Buy' : 'Sell'}${q ? ' ' + q : ''}${p != null ? ' @ ' + fp(m, p) : ''}${m.status === 'AUCTION' ? ' (auction)' : ''}` : 'Log in to trade';
  let sum = '';
  if (p != null && q) {
    if (m.kind === 'BINARY') {
      const cost = buy ? p * q : (100 - p) * q;
      sum = `<div><span>${buy ? 'Cost' : 'Risk'}</span><b>${money(cost)}</b></div><div><span>Payout if ${buy ? 'YES' : 'NO'}</span><b>${money(100 * q)}</b></div><div><span>Profit if right</span><b class="pos">${money(100 * q - cost)}</b></div>`;
    } else sum = `<div><span>Notional</span><b>${money(p * q)}</b></div><div><span>P&amp;L per 1 move</span><b>$${(q * (m.mult || 1)).toLocaleString()}</b></div>`;
  }
  const exp = expiryDate();
  if (exp) sum += `<div><span>Expires</span><b>${clock(exp.getTime() - S.offset)}</b></div>`;
  setHTML($('#t-sum'), sum);
}
// Mirrors the server: half the spread each side, widened out to the tick.
function quotePrices(m) {
  const T = S.ticket, theo = parsePrice(m, T.theo), sp = parsePrice(m, T.spread);
  if (theo == null || sp == null || sp <= 0) return null;
  let bid = Math.floor((2 * theo - sp) / (2 * m.tick)) * m.tick, ask = Math.ceil((2 * theo + sp) / (2 * m.tick)) * m.tick;
  if (m.max > m.min) { bid = Math.max(bid, m.min); ask = Math.min(ask, m.max); } // Yes/No and bounded number markets
  return bid < ask ? { bid, ask } : null;
}
function expiryDate() {
  const T = S.ticket;
  if (T.exp === 'gtc') return null;
  if (T.exp === 'gto') { const t = startsOf(S.byId[T.mid]); return t ? new Date(t) : null; }
  if (T.exp === 'custom') { const d = T.custom ? new Date(T.custom) : null; return d && !isNaN(d) ? new Date(d.getTime() + S.offset) : null; }
  return new Date(now() + +T.exp * 1000);
}
async function submitTicket() {
  const m = S.byId[S.ticket.mid], T = S.ticket;
  if (!S.me) return openLogin();
  const price = parsePrice(m, T.price), qty = Math.floor(+T.qty);
  if (T.side === 'QUOTE') {
    const theo = parsePrice(m, T.theo), spread = parsePrice(m, T.spread);
    if (theo == null) return toast('Enter a theo.', true);
    if (spread == null || spread <= 0) return toast('Enter a positive spread.', true);
    if (!qty) return toast('Enter a quantity.', true);
    if (T.exp === 'custom' && !expiryDate()) return toast('Pick an expiry time.', true);
    const r = await act('quote', { marketId: m.id, theo, spread, qty, expires: expiryDate() });
    if (r) { const f = r.buy.filled + (r.sell ? r.sell.filled : 0); toast(`Quoting ${fp(m, r.bid)} / ${fp(m, r.ask)}${f ? ` (${f} filled)` : ''}`); }
    return;
  }
  if (price == null) return toast('Enter a price.', true);
  if (!qty) return toast('Enter a quantity.', true);
  if (T.exp === 'custom' && !expiryDate()) return toast('Pick an expiry time.', true);
  const r = await act('order', { marketId: m.id, side: T.side, price, qty, auctionOnly: m.status === 'AUCTION' && T.ao, expires: expiryDate() });
  if (r) toast(r.filled ? `Filled ${r.filled}${r.remaining ? `, ${r.remaining} resting` : ''}${impliedNote(m, r)}` : `Order placed: ${r.remaining} resting`);
}
// Phone only (hidden by CSS on wider screens): a bar pinned to the bottom with
// your position and one-tap 1-lot buy/sell, plus a jump to the full ticket.
function renderDock(m) {
  const el = $('#mk-dock'), open = m.status === 'OPEN' || m.status === 'AUCTION';
  el.hidden = !open;
  if (!open) return;
  if (!S.me) return setHTML(el, `<button class="btn btn-dark dock-login" data-login>Log in to trade</button>`);
  const p = S.me.positions.find(p => p.marketId === m.id), n = S.me.orders.filter(o => o.marketId === m.id).length;
  const pos = p && p.qty ? `${p.qty > 0 ? 'Long' : 'Short'} <b>${Math.abs(p.qty)}</b> · ${signed(pnlOf(p))}` : 'No position';
  setHTML(el, `<div class="dock-info"><span>${pos}</span>${n ? `<span class="muted">${n} order${n === 1 ? '' : 's'}</span>` : ''}</div>
    <div class="dock-btns">${m.status === 'OPEN' ? `<button class="qbtn sell" data-quick="SELL" ${m.bid == null ? 'disabled' : ''}>Sell 1<b>${fp(m, m.bid)}</b></button>
    <button class="qbtn buy" data-quick="BUY" ${m.ask == null ? 'disabled' : ''}>Buy 1<b>${fp(m, m.ask)}</b></button>` : ''}<button class="btn dock-more" data-toticket>Order</button></div>`);
}
function renderMine(m) {
  const el = $('#mk-mine');
  if (!S.me) return setHTML(el, `<h3>Your position</h3><div class="muted" style="margin-bottom:10px">Log in to trade.</div><button class="btn btn-dark btn-sm" data-login>Log in</button>`);
  const p = S.me.positions.find(p => p.marketId === m.id);
  const os = S.me.orders.filter(o => o.marketId === m.id);
  // Same rule as the server: position plus open orders on a side must stay within the limit,
  // and open orders on a side never total more than the limit.
  const lim = 15, q = p ? p.qty : 0, side = s => os.filter(o => o.side === s).reduce((a, o) => a + o.remaining, 0);
  const full = Math.max(q, 0) + side('BUY') >= lim || Math.max(-q, 0) + side('SELL') >= lim, live = m.status === 'OPEN' || m.status === 'AUCTION';
  setHTML(el, `<h3>Your position <span class="muted" style="font-size:13px;font-weight:480">limit ±${lim}</span></h3>
    ${full && live ? `<div class="limit-note">You're at your limit (±${lim}).</div>` : ''}
    ${p ? `<div class="mine-row"><span>${p.qty === 0 ? 'Flat' : `${p.qty > 0 ? 'Long' : 'Short'} <b>${Math.abs(p.qty)}</b> @ ${fp(m, Math.round(p.avg))}`}</span><span class="num">${signed(pnlOf(p))}</span></div>` : `<div class="muted" style="font-size:13px">No position.</div>`}
    ${os.length ? `<h3 style="margin-top:14px">Open orders <button class="link-btn" data-cancelall="${m.id}">Cancel all</button></h3>
      ${os.map(o => `<div class="mine-row"><span><span class="${o.side === 'BUY' ? 'side-b' : 'side-s'}">${o.side === 'BUY' ? 'Buy' : 'Sell'}</span> ${o.remaining}${o.remaining !== o.qty ? `/${o.qty}` : ''} @ ${fp(m, o.price)}
        ${o.auctionOnly ? '<span class="pill">auction</span>' : ''}${o.expires ? ` <span class="muted">until ${clock(o.expires)}</span>` : ''}</span>
        <button class="link-btn" data-cancel="${o.id}">Cancel</button></div>`).join('')}` : ''}`);
}

// Everyone's net position in this market and its P&L at the current mark.
function renderHolders(m, hs) {
  const mk = mark(m);
  setHTML($('#mk-hold'), `<h3>Top holders</h3>${hs.length ? `<table class="holders"><tr><th>Trader</th><th class="r">Net</th><th class="r">P&amp;L</th></tr>${hs.slice(0, 15).map(h =>
    `<tr class="${h.name === S.me?.name ? 'my' : ''}"><td class="who">${who(h.name)}</td><td class="r ${h.qty > 0 ? 'pos' : h.qty < 0 ? 'neg' : 'muted'}">${h.qty > 0 ? '+' : ''}${h.qty || 'flat'}</td><td class="r">${signed(m.masked ? NaN : h.cash + h.qty * mk)}</td></tr>`).join('')}</table>`
    : `<div class="muted" style="font-size:13px">No trades yet.</div>`}`);
}

// Live tally of the lecture's count (questions / slides) that anyone can bump.
function renderCounter(m) {
  const el = $('#mk-count'), c = counterOf(m);
  el.hidden = !c;
  if (!c) return setHTML(el, '');
  const n = c.count, v = n * 100;
  const now = m === c ? '' : m.kind === 'BINARY' ? `So far: <b>${v > m.over ? 'YES' : 'NO'}</b>${v > m.over ? '' : ` · YES at ${m.over / 100 + 1}`}`
    : m.kind === 'CALL' ? `Pays <b>${fp(m, Math.max(0, v * (m.mult || 1) - m.strike))}</b> so far` : m.kind === 'PUT' ? `Would pay <b>${fp(m, Math.max(0, m.strike - v * (m.mult || 1)))}</b> now` : '';
  const log = (c.countLog || []).map(h => `${who(h.name)} <span class="${h.delta > 0 ? 'pos' : 'neg'}">${h.delta > 0 ? '+1' : '−1'}</span> <span class="muted">${clock(h.time)}</span>`).join(' · ');
  setHTML(el, `<h3>Live count <span class="muted">· anyone can update</span></h3>
    <div class="counter"><button class="btn cbtn" data-count="-1" data-mid="${c.id}">−</button><div class="cnum">${n}</div><button class="btn btn-dark cbtn" data-count="1" data-mid="${c.id}">+</button>
    <div class="cinfo">${m === c ? esc(c.question) : `<a class="qlink" href="#/m/${c.id}">${esc(c.question)}</a>`}${now ? `<div>${now}</div>` : ''}</div></div>
    ${log ? `<div class="muted res-note">Recent: ${log}</div>` : ''}<div class="muted res-note">Tap + when it happens. Check the recent list before tapping so it isn't counted twice. The count doesn't settle the market; that still goes to a vote.</div>`);
}

// Anyone can propose a result; it settles at VOTES affirms (proposer included) or is thrown out at VOTES disputes.
const VOTES = 5;
const resText = (m, v) => hid(v) ? masked(m) : m.kind === 'BINARY' ? (v ? 'YES' : 'NO') : isOpt(m) ? `result ${fp(m, v)}` : fp(m, v);
const voters = ns => ns.length ? ns.map(who).join(', ') : '<span class="muted">nobody yet</span>';
function renderResolution(m) {
  const el = $('#mk-res'), rs = m.resolutions || [], live = rs.at(-1)?.status === 'VOTING' ? rs.at(-1) : null;
  const unsettled = ['OPEN', 'CLOSED', 'AUCTION', 'PENDING'].includes(m.status), base = S.byId[m.of];
  const canPropose = !live && unsettled && !base;
  const deps = S.markets.filter(d => d.of === m.id && d.status !== 'REJECTED' && d.status !== 'PROPOSED');
  el.hidden = !rs.length && !canPropose && !(base && unsettled);
  if (el.hidden) return setHTML(el, '');
  let h = `<h3>Resolution</h3>`;
  if (base && unsettled) h += `<div class="muted res-note">Settles automatically when <a class="qlink" href="#/m/${base.id}">${esc(base.question)}</a> resolves.</div>`;
  if (deps.length && unsettled) h += `<div class="muted res-note">Resolving this also settles ${deps.map(d => `<a class="qlink" href="#/m/${d.id}">${esc(d.question)}</a>`).join(', ')}.</div>`;
  if (live) {
    const me = S.me?.name, mineA = live.affirm.includes(me), mineD = live.dispute.includes(me);
    h += `<div class="res-live"><div>Proposed result <b>${resText(m, live.value)}</b> <span class="muted">by ${who(live.proposer)}</span></div>
      <div class="res-votes"><div><b class="pos">${live.affirm.length}/${VOTES}</b> affirm · ${voters(live.affirm)}</div>
      <div><b class="neg">${live.dispute.length}/${VOTES}</b> dispute · ${voters(live.dispute)}</div></div>
      ${S.me ? `<div class="btns"><button class="btn btn-sm ${mineA ? 'btn-green' : ''}" data-vote="1">${mineA ? 'Affirmed ✓' : 'Affirm'}</button>
        <button class="btn btn-sm ${mineD ? 'btn-red' : ''}" data-vote="0">${mineD ? 'Disputed ✓' : 'Dispute'}</button></div>`
        : `<button class="btn btn-dark btn-sm" data-login>Log in to vote</button>`}
      ${S.me?.admin ? `<div class="btns"><button class="btn btn-sm btn-dark" data-mact="accept">Force accept</button><button class="btn btn-sm" data-mact="deny">Force reject</button></div>` : ''}
      <div class="muted res-note">Settles at ${VOTES} affirms; thrown out at ${VOTES} disputes. Click your vote again to take it back.</div></div>`;
  } else if (canPropose) {
    h += !S.me ? `<div class="muted res-note">Know the result? <button class="link-btn" data-login>Log in</button> to propose it.</div>`
      : `<div class="muted res-note">Know the result? Propose it — it settles once ${VOTES} people affirm it.</div><div class="btns">${m.kind === 'BINARY'
        ? `<button class="btn btn-sm btn-green" data-resolve="100">Propose YES</button><button class="btn btn-sm btn-red" data-resolve="0">Propose NO</button>`
        : `<span class="inline"><input id="r-val" inputmode="${keypad(m)}" placeholder="${isOpt(m) ? 'result, e.g. 42' : 'value'}"><button class="btn btn-sm btn-dark" data-resolve="">Propose</button></span>`}</div>`;
  }
  if (S.me?.settler && unsettled && !base) {
    h += `<div class="muted res-note">You can settle this now, without a vote. It's final: orders are cancelled and everyone is paid out.</div><div class="btns">${m.kind === 'BINARY'
      ? `<button class="btn btn-sm btn-green" data-settle="100">Settle YES</button><button class="btn btn-sm btn-red" data-settle="0">Settle NO</button>`
      : `<span class="inline"><input id="s-val" inputmode="${keypad(m)}" placeholder="${isOpt(m) ? 'result, e.g. 42' : 'value'}"><button class="btn btn-sm btn-dark" data-settle="">Settle now</button></span>`}</div>`;
  }
  if ((S.me?.settler || S.me?.admin) && unsettled && m.kind !== 'BINARY') {
    h += `<div class="muted res-note">Multiplier: each 1 in the price is worth <b>$${m.mult || 1}</b> per share. Changing it rescales everyone's orders, trades and P&amp;L here.</div>
      <div class="btns"><span class="inline"><input id="x-val" inputmode="numeric" placeholder="1–100"><button class="btn btn-sm btn-dark" data-setmult>Change multiplier</button></span></div>`;
  }
  const past = rs.filter(r => r !== live).reverse();
  if (past.length) h += `<details class="res-past"${live || canPropose ? '' : ' open'}><summary class="muted">Past proposals (${past.length})</summary>${past.map(r =>
    `<div class="mine-row"><span><b>${resText(m, r.value)}</b> by ${who(r.proposer)} · <span class="${r.status === 'AFFIRMED' ? 'pos' : r.status === 'DISPUTED' ? 'neg' : 'muted'}">${{ AFFIRMED: 'affirmed', DISPUTED: 'disputed', VOID: 'superseded' }[r.status]}</span>
      <br><span class="muted">Affirm: ${voters(r.affirm)} · Dispute: ${voters(r.dispute)}</span></span></div>`).join('')}</details>`;
  setHTML(el, h);
}

function renderLegs(m) {
  const el = $('#mk-legs');
  el.hidden = !m.legs;
  setHTML(el, !m.legs ? '' : `<h3>Fair value</h3>${m.legs.map(l => { const u = S.byId[l.marketId]; return `<a class="sib" href="#/m/${l.marketId}"><span><b>${esc(l.name)}</b>${u ? ' · ' + esc(u.question) : ''}</span><b>${fp(m, legFair(m, l))}</b></a>`; }).join('')}
    <div class="sib"><span><b>${spreadName(m)}</b></span><b>${fp(m, spreadFair(m))}</b></div>
    <div class="muted res-note">Fairs are the mid of each market, or its last trade if one side is empty.</div>
    <div class="muted res-note">Implied orders in the book come from those two markets. Trade one and you get a position in each of them, not here: buying the spread buys ${esc(m.legs[0].name)} and sells ${esc(m.legs[1].name)}.</div>`);
}
function renderSiblings(m) {
  const el = $('#mk-sib'), sib = S.markets.filter(x => x.seriesId === m.seriesId && x.id !== m.id && x.status !== 'REJECTED' && x.status !== 'PROPOSED');
  el.hidden = !m.seriesId || !sib.length;
  setHTML(el, el.hidden ? '' : `<h3>More in ${esc(seriesName(m.seriesId))}</h3>${sib.sort((a, b) => a.id - b.id).map(x =>
    `<a class="sib" href="#/m/${x.id}"><span>${esc(x.question)}</span><b>${valText(x)}</b></a>`).join('')}`);
}

// ---------------------------------------------------------------- admin (market)
function renderMarketAdmin(m) {
  const el = $('#mk-admin');
  el.hidden = !S.me?.admin;
  if (!S.me?.admin) return;
  const key = m.id + m.status + S.series.length + !!m.masked;
  if (el._k === key) return;
  el._k = key;
  const st = m.status, b = (a, label, cls = '') => `<button class="btn btn-sm ${cls}" data-mact="${a}">${label}</button>`;
  let h = `<h3>Admin</h3><div class="btns">`;
  if (st === 'PROPOSED') h += b('approve', 'Approve', 'btn-dark') + b('reject', 'Reject');
  if (st === 'PENDING' || st === 'CLOSED') h += b('open', 'Open', 'btn-dark');
  if (st === 'AUCTION') h += b('open', 'Uncross & open', 'btn-dark') + b('close', 'Close');
  if (st === 'OPEN') h += b('close', 'Close');
  if (st !== 'PROPOSED' && st !== 'REJECTED') h += b('void', 'Force reject (void)', 'btn-red');
  if (st === 'SETTLED' || st === 'REJECTED') h += m.masked ? b('unmask', 'Show values') : b('mask', 'Mask values (***)');
  h += `</div>`;
  if (st !== 'PROPOSED' && st !== 'REJECTED') {
    h += `<div class="btns">${m.kind === 'BINARY' ? b('settle-yes', 'Settle YES', 'btn-green') + b('settle-no', 'Settle NO', 'btn-red')
      : `<span class="inline"><input id="a-settle" inputmode="${keypad(m)}" placeholder="${isOpt(m) ? 'result, e.g. 42' : 'value'}">${b('settle', st === 'SETTLED' ? 'Re-settle' : 'Settle', 'btn-dark')}</span>`}</div>`;
  }
  h += `<details><summary class="muted" style="cursor:pointer;font-size:13px">Edit question, resolution criteria, category</summary><div style="margin-top:10px">
    <label>Question<input id="a-q"></label><label>Resolution criteria<textarea id="a-d" rows="5"></textarea></label>
    <label>Category<select id="a-s">${seriesOptions()}</select></label>${m.kind === 'BINARY' ? '' : `<label>Tick ($, max 100)<input id="a-t" type="number" step="0.01" min="0.01" max="100"></label>`}<button class="btn btn-sm" data-mact="edit">Save</button></div></details>`;
  el.innerHTML = h;
  $('#a-q').value = m.question; $('#a-d').value = m.description; $('#a-s').value = m.seriesId;
  if ($('#a-t')) $('#a-t').value = num(m.tick / per(m));
}
const seriesOptions = () => `<option value="0">Other (no category)</option>` + S.series.map(s => `<option value="${s.id}">${esc(s.name)}</option>`).join('');
async function marketAction(m, a) {
  if (a === 'edit') return act('market.edit', { marketId: m.id, question: $('#a-q').value, description: $('#a-d').value, seriesId: +$('#a-s').value, tick: $('#a-t') ? Math.round(+$('#a-t').value * per(m)) : 0 }, 'Saved');
  let value = 0, action = a;
  if (a === 'void') { if (!confirm(`Void "${m.question}"? Open orders are cancelled, every position on it counts as $0 and it's hidden from everyone but admins.`)) return; action = 'reject'; }
  if (a === 'accept' && !confirm(`Settle "${m.question}" at the proposed result now?`)) return;
  if (a === 'settle-yes') { action = 'settle'; value = 100; }
  if (a === 'settle-no') { action = 'settle'; value = 0; }
  if (a === 'settle') { value = parsePrice(m, $('#a-settle').value); if (value == null) return toast('Enter the settlement value.', true); }
  if (action === 'settle' && !confirm(`Settle "${m.question}" ${isOpt(m) ? 'with result' : 'at'} ${m.kind === 'BINARY' ? (value ? 'YES' : 'NO') : fp(m, value)}?`)) return;
  await act('market.action', { marketId: m.id, action, value }, 'Done');
}

// ---------------------------------------------------------------- RFQ
// Ask one trader for a two-sided price on a market (or your own question), or
// send them your price; at your size and tick, open as long as you choose.
// They get a push notification; the other side can trade on the price. RFQ
// trades have their own positions, and their P&L is private, shown per person.
const rfqById = id => (S.me?.rfqs || []).find(q => q.id === id);
const rfqLabel = q => q.marketId ? (S.byId[q.marketId] ? esc(S.byId[q.marketId].question) : 'a market') : esc(q.question);
const rfqLink = q => { const id = q.tradeMarket || q.marketId; return id && S.byId[id] ? `<a class="qlink" href="#/m/${id}">${rfqLabel(q)}</a>` : rfqLabel(q); };
const RFQ_ST = { OPEN: 'Waiting for a price', QUOTED: 'Priced', DONE: 'Traded', EXPIRED: 'Expired', CANCELED: 'Cancelled', DECLINED: 'Passed' };
const quoterOf = q => q.offer ? q.from : q.to, takerOf = q => q.offer ? q.to : q.from;
function renderRFQ() {
  const v = $('#view');
  if (!S.me) return setHTML(v, `<div class="empty">Log in to request quotes.<br><br><button class="btn btn-dark" data-login>Log in</button></div>`);
  if (v._h !== 'rfq') {
    v._h = 'rfq';
    v.innerHTML = `<div class="page-h"><h1>RFQ</h1><span class="muted">Ask one trader for a price, or send them yours · separate, private P&amp;L</span></div>
      <div id="push-bar"></div>
      <div class="panel"><div class="tabs" style="margin:0 0 12px"><button class="tab" data-rfqmode="ask">Request a price</button><button class="tab" data-rfqmode="offer">Send a price</button></div>
        <form id="rfq-form" autocomplete="off">
        <div class="row2"><label><span id="q-to-l">Ask</span><span class="pick-wrap"><input id="q-to" placeholder="Search traders…" autocomplete="off"><div class="pick-list" hidden></div></span></label><label>Market<select id="q-mk"></select></label></div>
        <div class="row2" id="q-custom"><label>Your question<input id="q-q" maxlength="200" placeholder="e.g. Goals in the final"></label>
          <label>Type<select id="q-kind"><option value="NUMERIC">Number</option><option value="BINARY">Yes / No</option></select></label></div>
        <div class="row3"><label>Size<input id="q-qty" type="number" min="1" max="15" step="1" value="1"></label><label><span id="q-tick-l">Tick</span><input id="q-tick" inputmode="decimal"></label>
          <label>Open for<select id="q-mins"><option value="2">2 minutes</option><option value="5">5 minutes</option><option value="15">15 minutes</option><option value="60">1 hour</option><option value="240">4 hours</option><option value="1440">1 day</option></select></label></div>
        <div class="row2" id="q-prices"><label>Your bid<input id="q-bid" inputmode="decimal"></label><label>Your ask<input id="q-ask" inputmode="decimal"></label></div>
        <label>Message <span class="muted">(optional)</span><input id="q-msg" maxlength="200" placeholder="e.g. need a price before the lecture"></label>
        <button class="btn btn-dark" type="submit" id="q-send">Send request</button></form></div>
      <div class="panel"><h3>Incoming</h3><div id="rfq-in"></div></div>
      <div class="panel"><h3>Sent</h3><div id="rfq-out"></div></div><div id="flips"></div>`;
    syncRFQForm(true);
  }
  setHTML($('#push-bar'), pushBar());
  const offer = S.rfqMode === 'offer';
  document.querySelectorAll('[data-rfqmode]').forEach(b => b.classList.toggle('on', b.dataset.rfqmode === (offer ? 'offer' : 'ask')));
  $('#q-prices').hidden = !offer; $('#q-to-l').textContent = offer ? 'Send to' : 'Ask';
  $('#q-send').textContent = offer ? 'Send price' : 'Send request';
  const open = S.markets.filter(m => m.status === 'OPEN'), mk = $('#q-mk'), mkk = open.map(m => m.id).join();
  if (mk._k !== mkk) {
    const cur = S.rfqMid != null ? String(S.rfqMid) : mk.value;
    mk.innerHTML = `<option value="0">Your own question…</option>` + open.map(m => `<option value="${m.id}">${esc((seriesName(m.seriesId) ? seriesName(m.seriesId) + ' · ' : '') + m.question)}</option>`).join('');
    mk.value = open.some(m => String(m.id) === cur) ? cur : '0'; mk._k = mkk;
    if (S.rfqMid != null) { S.rfqMid = null; syncRFQForm(true); }
  }
  const qs = S.me.rfqs || [];
  keepInputs('#rfq-in', () => setHTML($('#rfq-in'), rfqList(qs.filter(q => q.to === S.me.id), true)));
  keepInputs('#rfq-out', () => setHTML($('#rfq-out'), rfqList(qs.filter(q => q.from === S.me.id), false)));
  renderFlips();
}
function syncRFQForm(reset) {
  const m = S.byId[+$('#q-mk').value], kind = m ? m.kind : $('#q-kind').value, u = kind === 'BINARY' ? ' (¢)' : '';
  $('#q-custom').hidden = !!m;
  $('#q-tick-l').textContent = kind === 'BINARY' ? 'Tick (¢)' : 'Tick ($)';
  $('#q-bid').placeholder = 'bid' + u; $('#q-ask').placeholder = 'ask' + u;
  $('#q-bid').inputMode = $('#q-ask').inputMode = keypad(m);
  if (reset || !$('#q-tick').value) $('#q-tick').value = m ? num(m.tick / per(m)) : 1;
}
// Rebuilding a list would wipe half-typed prices; carry them over.
function keepInputs(sel, fn) {
  const vals = {}; document.querySelectorAll(sel + ' input[id]').forEach(i => { vals[i.id] = i.value; });
  const f = document.activeElement?.id; fn();
  for (const [id, val] of Object.entries(vals)) { const i = document.getElementById(id); if (i) i.value = val; }
  if (f && document.getElementById(f) && document.activeElement?.id !== f) document.getElementById(f).focus();
}
// The controls to answer a live request: price it, trade on it, or drop it.
// pfx keeps input ids apart when the RFQ page and the pop-up both show one.
function rfqAnswer(q, pfx) {
  const me = S.me.id, unit = q.kind === 'BINARY' ? ' ¢' : '';
  const drop = q.to === me ? `<button class="btn btn-sm" data-rfqpass="${q.id}">Pass</button>` : `<button class="btn btn-sm" data-rfqcancel="${q.id}">Cancel</button>`;
  if (quoterOf(q) === me) return `<div class="inline rfq-quote"><input id="${pfx}rb-${q.id}" data-rb inputmode="${keypad(S.byId[q.marketId])}" autocomplete="off" placeholder="bid${unit}"><input id="${pfx}ra-${q.id}" data-ra inputmode="${keypad(S.byId[q.marketId])}" autocomplete="off" placeholder="ask${unit}">
    <button class="btn btn-sm btn-dark" data-rfqquote="${q.id}">${q.status === 'QUOTED' ? 'Update price' : 'Send price'}</button>${drop}</div>
    ${q.status === 'QUOTED' ? `<div class="muted">Your price: ${fp(q, q.bid)} / ${fp(q, q.ask)}. They can trade on it until it expires.</div>` : ''}`;
  if (q.status === 'QUOTED') return `<div class="inline"><button class="btn btn-sm btn-red" data-rfqtrade="${q.id}" data-px="${q.bid}" data-side="SELL">Sell ${q.qty} @ ${fp(q, q.bid)}</button>
    <button class="btn btn-sm btn-green" data-rfqtrade="${q.id}" data-px="${q.ask}" data-side="BUY">Buy ${q.qty} @ ${fp(q, q.ask)}</button>${drop}</div>`;
  return `<div class="inline"><span class="muted">Waiting for ${esc(q.toName)}…</span>${drop}</div>`;
}
// A pop-up in the middle of the screen for any RFQ waiting on you (a request to
// price, or a price to trade on), answered right there. "Later" hides it until
// the price changes; it stays on the RFQ page.
// Built here, not in index.html: a cached older page would lack it.
document.body.insertAdjacentHTML('beforeend', `<dialog id="dlg-rfq" class="dlg" tabindex="-1"><div id="rfq-pop"></div><div class="muted" id="rfq-pop-mkt"></div>
  <p class="err" id="rfq-pop-err"></p><div class="dlg-btns"><span class="muted" id="rfq-pop-more"></span><button type="button" class="btn btn-sm" data-rfqlater>Later</button></div></dialog>`);
$('#dlg-rfq').addEventListener('cancel', () => hideRFQPop()); // Esc
const rfqKey = q => q.id + q.status + (q.bid ?? '') + '/' + (q.ask ?? '');
const rfqMyTurn = q => (q.status === 'OPEN' && quoterOf(q) === S.me.id) || (q.status === 'QUOTED' && takerOf(q) === S.me.id);
function hideRFQPop() {
  const q = S.me && rfqById(+$('#dlg-rfq').dataset.id);
  if (q) (S.rfqHid || (S.rfqHid = {}))[q.id] = rfqKey(q);
}
function renderRFQPop() {
  const d = $('#dlg-rfq'), hid = S.rfqHid || {};
  const qs = S.me ? (S.me.rfqs || []).filter(q => rfqMyTurn(q) && hid[q.id] !== rfqKey(q)) : [];
  // Stay on the one being answered; otherwise the first to expire.
  const q = (d.open && qs.find(q => q.id === +d.dataset.id)) || qs.sort((a, b) => new Date(a.expires) - new Date(b.expires))[0];
  if (!q) { if (d.open) d.close(); return; }
  if (!d.open && (pressing || document.querySelector('dialog[open]'))) return;
  const el = $('#rfq-pop'), old = el._h, price = q.status === 'QUOTED', other = esc(q.from === S.me.id ? q.toName : q.fromName), m = S.byId[q.marketId];
  keepInputs('#rfq-pop', () => setHTML(el, `<h2>${price ? `💬 ${other} ${q.offer ? 'sent you a price' : 'quotes you'}` : `📨 ${other} wants a price`}</h2>
    <div class="rfq-pop-q">${rfqLabel(q)}</div>
    <div class="muted">Size <b>${q.qty}</b> · tick ${fp(q, q.tick)} · ⏱ <span data-ends="${q.expires}"></span></div>
    ${q.text ? `<div class="rfq-msg">“${esc(q.text)}”</div>` : ''}${rfqAnswer(q, 'pop-')}`));
  const ends = $('#rfq-pop [data-ends]'); if (ends) ends.textContent = left(ends.dataset.ends);
  // New content: ignore trade clicks for a moment, in case one was aimed at what was there before.
  if (el._h !== old || !d.open) { S.rfqPopAt = Date.now(); $('#rfq-pop-err').textContent = ''; }
  d.dataset.id = q.id;
  setHTML($('#rfq-pop-mkt'), m ? `Market now: ${m.bid != null ? fp(m, m.bid) : '—'} / ${m.ask != null ? fp(m, m.ask) : '—'}${m.last != null ? ` · last ${fp(m, m.last)}` : ''}` : '');
  $('#rfq-pop-more').textContent = qs.length > 1 ? `${qs.length - 1} more waiting` : '';
  if (!d.open) {
    d.showModal();
    // Never leave a Buy/Sell button focused: a stray Enter would trade.
    (!price && !phone() && $('#rfq-pop [data-rb]') || d).focus();
  }
}
function rfqList(qs, incoming) {
  if (!qs.length) return `<div class="muted">${incoming ? 'Nothing yet.' : 'You haven\'t sent anything.'}</div>`;
  const me = S.me.id;
  return qs.map(q => {
    const live = q.status === 'OPEN' || q.status === 'QUOTED';
    const other = incoming ? esc(q.fromName) : esc(q.toName);
    const what = q.offer ? (incoming ? `<b>${other}</b> sent you a price` : `You sent <b>${other}</b> a price`) : (incoming ? `<b>${other}</b> asks you for a price` : `You asked <b>${other}</b>`);
    const head = `<div>${what} · ${rfqLink(q)} · size <b>${q.qty}</b> · tick ${fp(q, q.tick)}
      ${live ? ` · <span class="muted">⏱ <span data-ends="${q.expires}"></span></span>` : ` · <span class="muted">${RFQ_ST[q.status]}</span>`}</div>
      ${q.text ? `<div class="rfq-msg">“${esc(q.text)}”</div>` : ''}`;
    let body = '';
    if (live) body = rfqAnswer(q, '');
    else if (q.status === 'DONE') {
      const iTook = takerOf(q) === me, iBought = (q.side === 'BUY') === iTook;
      body = `<div>${iBought ? 'You bought' : 'You sold'} ${q.qty} @ <b>${fp(q, q.price)}</b></div>`;
    }
    return `<div class="rfq ${live ? 'live' : ''}">${head}${body}</div>`;
  }).join('');
}
// In-page alerts while PEX is open (push covers when it's closed). An RFQ
// waiting on you gets the pop-up above; other news about one gets a toast.
function checkRFQs() {
  if (!S.me) return;
  const seen = S.rfqSeen || (S.rfqSeen = {}), first = !S.rfqInit, me = S.me.id; S.rfqInit = true;
  for (const q of S.me.rfqs || []) {
    const key = rfqKey(q);
    if (seen[q.id] === key) continue;
    seen[q.id] = key;
    if (first && !(q.to === me && (q.status === 'OPEN' || q.status === 'QUOTED'))) continue;
    const other = q.from === me ? q.toName : q.fromName, what = q.marketId ? S.byId[q.marketId]?.question || 'a market' : q.question;
    let msg = '';
    if (q.to === me && q.status === 'OPEN') msg = `📨 ${q.fromName} wants a price: ${what} (size ${q.qty})`;
    else if (takerOf(q) === me && q.status === 'QUOTED') msg = `💬 ${other} ${q.offer ? 'sent you a price' : 'quotes'} ${fp(q, q.bid)} / ${fp(q, q.ask)} on ${what}`;
    else if (q.from === me && q.status === 'DECLINED') msg = `${q.toName} passed on ${what}`;
    else if (quoterOf(q) === me && q.status === 'DONE') msg = `✅ ${other} ${q.side === 'BUY' ? 'bought' : 'sold'} ${q.qty} @ ${fp(q, q.price)} on your price`;
    if (!msg) continue;
    if (!rfqMyTurn(q)) {
      const t = document.createElement('div');
      t.className = 'toast ping'; t.textContent = msg;
      t.onclick = () => { location.hash = '#/rfq'; t.remove(); };
      $('#toasts').append(t); setTimeout(() => t.remove(), 10000);
    }
    if (!S.pushOn && document.hidden && window.Notification?.permission === 'granted') {
      const n = new Notification('PEX', { body: msg, tag: 'rfq' + q.id });
      n.onclick = () => { window.focus(); location.hash = '#/rfq'; n.close(); };
    }
  }
}
// Web Push: the service worker shows RFQ notifications even when PEX is closed.
// On iPhone it only works from the home-screen app (Share → Add to Home Screen).
const pushOK = () => 'serviceWorker' in navigator && 'PushManager' in window && window.Notification;
const ios = /iPhone|iPad|iPod/.test(navigator.userAgent), standalone = matchMedia('(display-mode: standalone)').matches || navigator.standalone;
function pushBar() {
  if (S.pushOn) return '';
  if (!pushOK()) return ios && !standalone ? `<div class="mock-bar">📲 <b>Get RFQ notifications on iPhone:</b> tap Share → <b>Add to Home Screen</b>, open PEX from there, then turn notifications on here.</div>`
    : `<div class="mock-bar">This browser can't show notifications; keep PEX open to see RFQs.</div>`;
  if (Notification.permission === 'denied') return `<div class="mock-bar">Notifications are blocked for this site. Allow them in your browser's site settings to get RFQs when PEX is closed.</div>`;
  return `<div class="login-bar">🔔 Turn on notifications so you hear about new markets and RFQs even when PEX is closed.<button class="btn btn-dark btn-sm" data-pushon>Turn on</button></div>`;
}
// Once logged in, explain notifications and offer to turn them on (again 12h after "Not now").
function maybeAskPush() {
  if (!S.me || S.me.admin || S.pushOn || S.pushAsked || document.querySelector('dialog[open]')) return;
  const iosTip = ios && !standalone;
  if (!iosTip && (!pushOK() || Notification.permission !== 'default')) return;
  if (Date.now() - (+localStorage.pushLater || 0) < 12 * 3600e3) return;
  S.pushAsked = true;
  $('#push-ios').hidden = !iosTip; $('#push-yes').textContent = iosTip ? 'OK' : 'Turn on';
  $('#dlg-push').showModal();
}
async function enablePush(ask) {
  if (!S.me || !pushOK() || S.pushBusy) return;
  if (!ask && Notification.permission !== 'granted') return;
  S.pushBusy = true;
  try {
    if (ask && (await Notification.requestPermission()) !== 'granted') throw new Error('Notifications weren\'t allowed.');
    const reg = await navigator.serviceWorker.register('sw.js');
    await navigator.serviceWorker.ready;
    let sub = await reg.pushManager.getSubscription();
    if (!sub) {
      const r = await fetch(API + '/api/push/key').then(r => r.json());
      if (!r.ok) throw new Error(r.error);
      const raw = atob(r.data.replace(/-/g, '+').replace(/_/g, '/')), key = Uint8Array.from(raw, c => c.charCodeAt(0));
      sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
    }
    const j = sub.toJSON();
    await cmd('push.sub', { sub: { endpoint: j.endpoint, p256dh: j.keys.p256dh, auth: j.keys.auth } });
    S.pushOn = true;
    if (ask) toast('Notifications on');
  } catch (e) { if (ask) toast(e.message || 'Could not turn on notifications.', true); }
  S.pushBusy = false; render();
}
// Your RFQ P&L against each person you've traded with (private: only you see it).
function rfqPeople() {
  const by = {};
  for (const t of S.me?.rfqTrades || []) {
    const m = S.byId[t.marketId], r = by[t.with] || (by[t.with] = { name: t.with, n: 0, pnl: 0, ts: [] });
    const pnl = !m || m.masked || m.status === 'REJECTED' ? 0 : t.qty * (t.side === 'BUY' ? mark(m) - t.price : t.price - mark(m));
    r.n++; r.pnl += pnl; r.ts.push({ ...t, m, pnl });
  }
  return Object.values(by).sort((a, b) => b.pnl - a.pnl);
}
function rfqPanel() {
  const ps = rfqPeople();
  if (!ps.length) return '';
  const total = ps.reduce((a, p) => a + p.pnl, 0);
  return `<div class="panel"><h3>RFQ P&amp;L by person <span class="muted" style="font-size:13px;font-weight:480">private · ${signed(total)} total · not in your main P&amp;L</span></h3>
    ${ps.map(p => `<details class="rfq-person"><summary><span>${who(p.name)} <span class="muted">· ${p.n} trade${p.n === 1 ? '' : 's'}</span></span><b>${signed(p.pnl)}</b></summary>
      <table class="trades">${p.ts.map(t => `<tr><td class="muted">${clock(t.time)}</td><td>${t.m ? `<a class="qlink" href="#/m/${t.m.id}">${tapeLabel(t.m)}</a>` : '?'}</td>
        <td class="${t.side === 'BUY' ? 'side-b' : 'side-s'}">${t.side === 'BUY' ? 'Bought' : 'Sold'}</td><td class="r">${t.m ? fp(t.m, t.price) : t.price}</td><td class="r">${t.qty}</td><td class="r">${signed(t.pnl)}</td></tr>`).join('')}</table></details>`).join('')}</div>`;
}

// ---------------------------------------------------------------- portfolio & leaderboard
function renderPortfolio() {
  const v = $('#view');
  if (!S.me) return setHTML(v, `<div class="empty">Log in to see your portfolio.<br><br><button class="btn btn-dark" data-login>Log in</button></div>`);
  const ps = S.me.positions, total = myTotal();
  const open = ps.filter(p => p.qty !== 0);
  const rank = S.lb.find(r => r.name === S.me.name);
  setHTML(v, `<div class="page-h"><h1>Portfolio</h1></div>
    <div class="kpis"><div class="kpi"><div class="k">Total P&amp;L</div><div class="v">${signed(total)}</div></div>
      <div class="kpi" title="Settled markets only, each scaled so its winners share $100"><div class="k">Equal-weighted</div><div class="v">${rank ? signed(rank.equal || 0) : '—'}</div></div>
      <div class="kpi"><div class="k">Open positions</div><div class="v">${open.length}</div></div>
      <div class="kpi"><div class="k">Open orders</div><div class="v">${S.me.orders.length}</div></div>
      <div class="kpi"><div class="k">Rank</div><div class="v">${rank ? '#' + rank.rank : '—'}</div></div></div>
    ${S.me.admin ? '' : `<div class="panel"><h3>Privacy</h3><label style="display:inline-flex;gap:8px;align-items:center;cursor:pointer"><input type="checkbox" data-anon ${S.me.anon ? 'checked' : ''}> <b>Anonymous</b></label>
      <div class="muted" style="margin-top:6px">${S.me.anon ? `Others see you as <b>${esc(S.me.name)}</b> in trades, holders and chat. You're on the leaderboard under that alias, and your portfolio page is hidden. Untick to show your name again.`
        : `Hide your name everywhere (trades, holders, chat) behind a random alias. The leaderboard shows the alias too. You can switch back any time.`}</div></div>`}
    <div class="panel"><h3>Positions</h3>${ps.length ? positionsTable(ps) : `<div class="muted">No trades yet. <a class="qlink" href="#/">Find a market</a></div>`}</div>
    ${rfqPanel()}
    ${flipPanel()}
    ${payoffs()}
    <div class="panel"><h3>Open orders ${S.me.orders.length ? `<button class="link-btn" data-cancelall="0">Cancel all</button>` : ''}</h3>${S.me.orders.length ? `<table><tr><th>Market</th><th>Side</th><th class="r">Price</th><th class="r">Left</th><th>Expires</th><th></th></tr>
      ${S.me.orders.map(o => { const m = S.byId[o.marketId]; if (!m) return ''; return `<tr><td><a class="qlink" href="#/m/${m.id}">${esc(m.question)}</a></td>
        <td class="${o.side === 'BUY' ? 'side-b' : 'side-s'}">${o.side === 'BUY' ? 'Buy' : 'Sell'}${o.auctionOnly ? ' <span class="pill">auction</span>' : ''}</td><td class="r">${fp(m, o.price)}</td>
        <td class="r">${o.remaining}/${o.qty}</td><td class="muted">${o.expires ? clock(o.expires) : 'GTC'}</td><td class="r"><button class="link-btn" data-cancel="${o.id}">Cancel</button></td></tr>`; }).join('')}</table>`
      : `<div class="muted">None.</div>`}</div>
    ${S.me.admin ? '' : tradesPanel(S.me.id)}`);
}
function positionsTable(ps) {
  return `<table><tr><th>Market</th><th>Status</th><th class="r">Qty</th><th class="r">Avg</th><th class="r">Mark</th><th class="r">P&amp;L</th></tr>
      ${ps.map(p => { const m = S.byId[p.marketId]; if (!m) return ''; return `<tr><td><a class="qlink" href="#/m/${m.id}">${tapeLabel(m)}</a></td><td>${pill(m)}</td>
        <td class="r">${p.qty}</td><td class="r">${p.qty ? fp(m, Math.round(p.avg)) : '—'}</td><td class="r">${fp(m, Math.round(mark(m)))}</td><td class="r">${signed(pnlOf(p))}</td></tr>`; }).join('')}</table>`;
}
// A trader's fills come from GET /api/trader/:id, refetched whenever their
// trade count on the leaderboard changes.
async function loadTrader(id) {
  const c = S.tr[id] || (S.tr[id] = {});
  const n = S.lb.find(r => r.id === id)?.trades;
  if (c.busy || (c.d && c.n === n)) return c.d;
  c.busy = true;
  try {
    const r = await fetch(API + '/api/trader/' + id, { headers: tok ? { Authorization: 'Bearer ' + tok } : {} });
    const j = await r.json();
    c.d = j.ok ? j.data : null; c.err = j.ok ? '' : j.error; c.n = n;
  } catch { c.err = 'Could not load.'; c.n = n; }
  c.busy = false; render();
  return c.d;
}
function tradesPanel(id) {
  loadTrader(id);
  const c = S.tr[id] || {}, ts = c.d?.trades;
  const tm = !phone();
  return `<div class="panel"><h3>Trades${ts?.length ? ` <span class="muted" style="font-size:13px;font-weight:480">${ts.length}</span>` : ''}</h3>${!ts ? `<div class="muted">${c.err ? esc(c.err) : 'Loading…'}</div>` : ts.length ? `<table class="trades">
      <tr>${tm ? '<th>Time</th>' : ''}<th>Market</th><th>Side</th><th class="r">Price</th><th class="r">Qty</th><th>With</th></tr>
      ${ts.map(t => { const m = S.byId[t.marketId]; if (!m) return ''; return `<tr>${tm ? `<td class="muted">${clock(t.time)}</td>` : ''}<td><a class="qlink" href="#/m/${m.id}">${tapeLabel(m)}</a></td>
        <td class="${t.side === 'BUY' ? 'side-b' : 'side-s'}">${t.side === 'BUY' ? 'Bought' : 'Sold'}</td><td class="r">${fp(m, t.price)}</td><td class="r">${t.qty}</td>
        <td class="who">${who(t.with)}${t.rfq ? ' <span class="pill">RFQ</span>' : t.taker ? '' : ' <span class="muted" title="Their order was resting; the other side crossed">· passive</span>'}</td></tr>`; }).join('')}</table>`
      : `<div class="muted">No trades yet.</div>`}</div>`;
}
function renderTrader(id) {
  const v = $('#view');
  if (S.me && id === S.me.id) { location.hash = '#/portfolio'; return; }
  const row = S.lb.find(r => r.id === id), d = (loadTrader(id), S.tr[id]?.d);
  if (!row && !d) return setHTML(v, `<div class="empty">${S.tr[id]?.err ? esc(S.tr[id].err) : 'Loading…'}</div>`);
  const name = row?.name || d.name, ps = (d?.positions || []).filter(p => S.byId[p.marketId]);
  setHTML(v, `<div class="page-h"><h1>${esc(name)}</h1><a class="muted" href="#/leaderboard">← Leaderboard</a></div>
    <div class="kpis"><div class="kpi"><div class="k">Total P&amp;L</div><div class="v">${signed(row ? row.pnl : ps.reduce((a, p) => a + (pnlOf(p) || 0), 0))}</div></div>
      <div class="kpi" title="Settled markets only, each scaled so its winners share $100"><div class="k">Equal-weighted</div><div class="v">${row ? signed(row.equal || 0) : '—'}</div></div>
      <div class="kpi"><div class="k">Rank</div><div class="v">${row ? '#' + row.rank : '—'}</div></div>
      <div class="kpi"><div class="k">Trades</div><div class="v">${row ? row.trades : '—'}</div></div>
      <div class="kpi"><div class="k">Volume</div><div class="v">${row ? row.volume || 0 : '—'}</div></div></div>
    <div class="panel"><h3>Positions</h3>${!d ? '<div class="muted">Loading…</div>' : ps.length ? positionsTable(ps) : '<div class="muted">None.</div>'}</div>
    ${tradesPanel(id)}`);
}
// Payoff diagrams: for each unsettled count market (e.g. Number of questions), your
// P&L at settlement as a function of the count, summed over it and every market
// linked to it (over/under, call, put). Positions only, not open orders.
function payoffAt(m, v) {
  if (m.kind === 'BINARY') return v > (m.over || 0) ? 100 : 0;
  v *= m.mult || 1; // into this market's price units
  if (m.kind === 'CALL') return Math.max(v - m.strike, 0);
  if (m.kind === 'PUT') return Math.max(m.strike - v, 0);
  if (m.kind === 'STRADDLE') return Math.abs(v - m.strike);
  return v;
}
function payoffs() {
  const ps = S.me.positions, out = [];
  for (const b of S.markets) {
    if (b.kind !== 'NUMERIC' || b.settle != null || b.status === 'PROPOSED' || b.status === 'REJECTED') continue;
    const ms = [b, ...S.markets.filter(d => d.of === b.id)], ids = new Set(ms.map(m => m.id));
    const mine = ps.filter(p => ids.has(p.marketId) && (p.qty || p.cash));
    if (!mine.some(p => p.qty)) continue;
    out.push(payoffChart(b, ms, mine));
  }
  return out.join('');
}
function payoffChart(b, ms, mine) {
  const by = Object.fromEntries(ms.map(m => [m.id, m])), unit = 100; // a count of n settles at n·100
  const pnl = n => mine.reduce((a, p) => a + p.cash + p.qty * payoffAt(by[p.marketId], n * unit), 0);
  const marks = ms.flatMap(m => [m.strike, m.kind === 'BINARY' ? m.over : 0].map(v => v / (m.mult || 1))).filter(Boolean).map(v => v / unit);
  const nMax = Math.max(20, Math.ceil(Math.max(...marks, mark(b) / per(b), 0) * 1.5 / 10) * 10);
  const ns = Array.from({ length: nMax + 1 }, (_, i) => i), vs = ns.map(pnl);
  let lo = Math.min(0, ...vs), hi = Math.max(0, ...vs);
  const pad = (hi - lo || 100) * 0.1; lo -= pad; hi += pad;
  const W = phone() ? 400 : 760, H = phone() ? 220 : 240, P = { l: 8, r: 58, t: 10, b: 22 };
  const x = n => P.l + n / nMax * (W - P.l - P.r), y = v => P.t + (1 - (v - lo) / (hi - lo)) * (H - P.t - P.b);
  // Steps: the count is a whole number, so P&L only changes at each integer.
  let d = '';
  ns.forEach((n, i) => { d += i ? `H${x(n).toFixed(1)}V${y(vs[i]).toFixed(1)}` : `M${x(n).toFixed(1)},${y(vs[i]).toFixed(1)}`; });
  d += `H${x(nMax).toFixed(1)}`;
  const y0 = y(0).toFixed(1), area = `${d}V${y0}H${x(0).toFixed(1)}Z`, id = 'pf' + b.id;
  const fmt = v => (Math.round(v) > 0 ? "+" : "") + money(Math.round(v));
  const grid = [lo + pad, 0, hi - pad].filter((v, i, a) => a.findIndex(w => Math.abs(w - v) < (hi - lo) * 0.08) === i).map(v =>
    `<line x1="${P.l}" x2="${W - P.r}" y1="${y(v).toFixed(1)}" y2="${y(v).toFixed(1)}" stroke="${v === 0 ? '#c4c9d0' : '#eef0f3'}"/><text x="${W - P.r + 6}" y="${(y(v) + 4).toFixed(1)}" font-size="11" fill="#9aa3af">${fmt(v)}</text>`).join('');
  const step = nMax <= 40 ? 5 : Math.ceil(nMax / 200) * 10;
  const xt = ns.filter(n => n % step === 0).map(n => `<text x="${x(n).toFixed(1)}" y="${H - 5}" font-size="11" fill="#9aa3af" text-anchor="middle">${n}</text>`).join('');
  const now = mark(b) / per(b), nowL = b.bid != null || b.last != null
    ? `<line x1="${x(now).toFixed(1)}" x2="${x(now).toFixed(1)}" y1="${P.t}" y2="${H - P.b}" stroke="#9aa3af" stroke-dasharray="3 3"/><text x="${(x(now) + 4).toFixed(1)}" y="${P.t + 10}" font-size="11" fill="#6b7280">market ${num(now)}</text>` : '';
  const hits = ns.map((n, i) => `<rect x="${(x(n) - (W - P.l - P.r) / nMax / 2).toFixed(1)}" y="${P.t}" width="${((W - P.l - P.r) / nMax).toFixed(1)}" height="${H - P.t - P.b}" fill="transparent"><title>${n}: ${fmt(vs[i])}</title></rect>`).join('');
  const lead = esc(b.question.replace(/^Number of /i, '')).toLowerCase();
  return `<div class="panel"><h3>Payoff · ${esc(seriesName(b.seriesId) || b.question)} <span class="muted" style="font-size:13px;font-weight:480">P&amp;L at settlement by ${lead} count</span></h3>
    <svg class="chart" viewBox="0 0 ${W} ${H}"><defs><clipPath id="${id}u"><rect x="0" y="0" width="${W}" height="${y0}"/></clipPath><clipPath id="${id}d"><rect x="0" y="${y0}" width="${W}" height="${H}"/></clipPath></defs>
    ${grid}<path d="${area}" fill="var(--green)" fill-opacity=".1" clip-path="url(#${id}u)"/><path d="${area}" fill="var(--red)" fill-opacity=".1" clip-path="url(#${id}d)"/>
    <path d="${d}" fill="none" stroke="var(--blue)" stroke-width="2" stroke-linejoin="round"/>${nowL}${xt}${hits}</svg>
    <div class="muted" style="font-size:12px;margin-top:4px">Counts ${ms.map(m => `<a class="qlink" href="#/m/${m.id}">${esc(m.question)}</a>`).join(', ')}. Your positions only, not open orders. Hover for exact values.</div></div>`;
}
// Global tape: every market's recent trades merged, newest first.
function tapeLabel(m) {
  const ser = seriesName(m.seriesId);
  return (ser ? `<span class="muted">${esc(ser)} · </span>` : '') + (m.word ? `Says “${esc(m.word)}”` : esc(m.question));
}
// Tape stats come from each market's chart data (its last 500 trades), so
// they stay right even when one market has more trades than the tape keeps.
function tapeStats() {
  const t = now(), win = ms => {
    let vol = 0, n = 0, val = 0; const by = {};
    for (const d of Object.values(S.details)) if (S.byId[d.id] && !S.byId[d.id].masked) for (const [at, p, q] of d.chart || []) if (at > t - ms) { vol += q; n++; val += p * q; by[d.id] = (by[d.id] || 0) + q; }
    const top = Object.entries(by).sort((a, b) => b[1] - a[1])[0];
    return { vol, n, val, top: top && S.byId[top[0]] };
  };
  const m10 = win(10 * 60e3), h1 = win(60 * 60e3);
  const ppl = new Set(Object.values(S.details).flatMap(d => (d.trades || []).filter(x => new Date(x.time) > t - 60 * 60e3).flatMap(x => [x.buyer, x.seller])));
  const total = S.markets.reduce((a, m) => a + (m.status === 'REJECTED' ? 0 : m.volume), 0);
  const st = (k, v) => `<div class="stat"><div class="k">${k}</div><div class="v">${v}</div></div>`;
  return `<div class="stats">${st('Volume · 10 min', `${m10.vol} <small class="muted">${m10.n} trade${m10.n === 1 ? '' : 's'}</small>`)}
    ${st('Volume · 1 hour', `${h1.vol} <small class="muted">${h1.n} trade${h1.n === 1 ? '' : 's'}</small>`)}
    ${st('Value · 1 hour', money(h1.val))}${st('Traders · 1 hour', ppl.size)}${st('Volume · all time', kfmt(total))}
    ${st('Most active · 1 hour', h1.top ? `<a class="qlink" href="#/m/${h1.top.id}">${h1.top.word ? `“${esc(h1.top.word)}”` : esc(h1.top.question)}</a>` : '—')}</div>`;
}
// ---------------------------------------------------------------- desk
// Desk: every live order book of one category side by side, each with a small
// ticket (click a level to copy its price) and 1-lot hit/lift buttons.
function deskBook(m, d) {
  const asks = bookSide(d, 'asks', 6), bids = bookSide(d, 'bids', 6);
  if (!asks.length && !bids.length) return `<div class="book-empty">No orders yet.</div>`;
  const maxQ = Math.max(1, ...asks.map(l => l.qty), ...bids.map(l => l.qty));
  const mine = (side, price) => S.me ? S.me.orders.filter(o => o.marketId === m.id && o.side === side && o.price === price).reduce((a, o) => a + o.remaining, 0) : 0;
  const row = (l, cls) => { const side = cls === 'bid' ? 'BUY' : 'SELL', q = l.imp ? 0 : mine(side, l.price);
    return `<tr class="${cls}${q ? ' my' : ''}${l.imp ? ' imp' : ''}" data-dprice="${l.price}" data-mid="${m.id}"><td class="p">${fp(m, l.price)}${l.imp ? impTag : ''}</td><td class="r">${l.qty}<span class="bar" style="width:${l.qty / maxQ * 100}%"></span></td>
      <td class="r you">${q ? `${q} <button class="x-btn" title="Cancel yours at ${fp(m, l.price)}" data-dcx="${l.price}" data-dcxside="${side}" data-mid="${m.id}">✕</button>` : ''}</td></tr>`; };
  const spread = bids.length && asks.length ? `Spread ${fp(m, asks[0].price - bids[0].price)}` : '&nbsp;';
  return `<table class="book"><tr><th>Price</th><th class="r">Qty</th><th class="r">You</th></tr>${asks.slice().reverse().map(l => row(l, 'ask')).join('')}
    <tr class="mid"><td colspan="3">${spread}</td></tr>${bids.map(l => row(l, 'bid')).join('')}</table>`;
}
function renderDesk(sid) {
  const v = $('#view'), live = m => m.status === 'OPEN' && !m.word;
  const ser = S.series.filter(s => S.markets.some(m => m.seriesId === s.id && live(m)));
  if (!ser.some(s => s.id === sid)) sid = ser.some(s => s.id === S.deskSid) ? S.deskSid : ser[0]?.id;
  S.deskSid = sid;
  const ms = S.markets.filter(m => m.seriesId === sid && live(m)).sort((a, b) => (b.counted ? 1 : 0) - (a.counted ? 1 : 0) || a.id - b.id);
  const key = 'desk' + sid + ':' + ms.map(m => m.id).join();
  if (v._h !== key) {
    v._h = key;
    v.innerHTML = `<div class="page-h"><h1>Multiview</h1><div class="tabs" style="margin:0" id="desk-tabs"></div></div><div id="desk-login"></div>
      <div class="desk">${ms.map(m => `<div class="panel desk-col"><div id="dh-${m.id}"></div><div class="quick" id="dk-${m.id}"></div><div id="db-${m.id}"></div>
        <form class="desk-t" data-dform="${m.id}" autocomplete="off"><input id="dp-${m.id}" inputmode="${keypad(m)}" placeholder="Price${m.kind === 'BINARY' ? ' (¢)' : ''}"><input id="dq-${m.id}" type="number" min="1" max="15" value="1" title="Quantity">
          <button class="btn btn-red btn-sm" value="SELL">Sell</button><button class="btn btn-green btn-sm" value="BUY">Buy</button></form>
        <div class="desk-foot" id="df-${m.id}"></div></div>`).join('') || `<div class="empty">No live markets right now.</div>`}</div>
      ${ms.length ? `<div class="panel"><h3>Recent trades</h3><div id="desk-tape"></div></div>` : ''}`;
  }
  setHTML($('#desk-tabs'), ser.map(s => `<button class="tab ${s.id === sid ? 'on' : ''}" data-desk="${s.id}">${esc(s.name)}</button>`).join(''));
  setHTML($('#desk-login'), S.me ? '' : `<div class="login-bar">Log in to trade.<button class="btn btn-dark btn-sm" data-login>Log in</button></div>`);
  for (const m of ms) {
    const d = S.details[m.id] || {}, cnt = counterOf(m), p = S.me?.positions.find(x => x.marketId === m.id);
    const sub = [cnt ? `<span class="live-count">● ${cnt.count} so far</span>` : '', kindOrFair(m), `${kfmt(m.volume)} traded`, m.last != null ? `last ${fp(m, m.last)}` : ''].filter(Boolean).join(' · ');
    setHTML($('#dh-' + m.id), `<a class="qlink desk-q" href="#/m/${m.id}">${esc(m.question)}</a><div class="sub">${sub}</div>
      ${S.me ? `<div class="desk-pos">${p?.qty ? `${p.qty > 0 ? 'Long' : 'Short'} <b>${Math.abs(p.qty)}</b> @ ${fp(m, Math.round(p.avg))}` : 'Flat'}${p ? ` · P&amp;L ${signed(pnlOf(p))}` : ''}</div>` : ''}`);
    setHTML($('#dk-' + m.id), `<button class="qbtn sell" data-dquick="SELL" data-mid="${m.id}" ${m.bid == null ? 'disabled' : ''}>Sell 1<b>${fp(m, m.bid)}</b></button>
      <button class="qbtn buy" data-dquick="BUY" data-mid="${m.id}" ${m.ask == null ? 'disabled' : ''}>Buy 1<b>${fp(m, m.ask)}</b></button>`);
    setHTML($('#db-' + m.id), deskBook(m, d));
    const n = S.me ? S.me.orders.filter(o => o.marketId === m.id).length : 0;
    setHTML($('#df-' + m.id), n ? `<button class="link-btn" data-cancelall="${m.id}">Cancel my ${n} order${n === 1 ? '' : 's'}</button>` : '');
  }
  const tr = ms.flatMap(m => mergeFills((S.details[m.id]?.trades || []).map(t => ({ ...t, m })))).sort((a, b) => new Date(b.time) - new Date(a.time)).slice(0, 20);
  setHTML($('#desk-tape'), tr.length ? `<table class="trades tape"><tr><th>Time</th><th>Market</th><th class="r">Price</th><th class="r">Qty</th><th>Buyer</th><th>Seller</th></tr>
    ${tr.map(t => `<tr class="${S.me && (t.buyer === S.me.name || t.seller === S.me.name) ? 'my' : ''}"><td class="muted">${clock(t.time)}</td><td><a class="qlink" href="#/m/${t.m.id}">${esc(t.m.question)}</a></td>
      <td class="r ${t.aggressor === 'BUY' ? 'pos' : t.aggressor === 'SELL' ? 'neg' : ''}">${fp(t.m, t.price)}</td><td class="r">${t.qty}</td><td class="who">${who(t.buyer)}</td><td class="who">${who(t.seller)}</td></tr>`).join('')}</table>`
    : `<div class="muted">No trades yet.</div>`);
}
function renderTape() {
  const mine = !!S.tapeMine && !!S.me;
  const all = Object.values(S.details).flatMap(d => S.byId[d.id] ? mergeFills(d.trades.map(t => ({ ...t, m: S.byId[d.id] }))) : [])
    .filter(t => !mine || t.buyer === S.me.name || t.seller === S.me.name)
    .sort((a, b) => new Date(b.time) - new Date(a.time)).slice(0, 200);
  const tm = !phone();
  setHTML($('#view'), `<div class="page-h"><h1>Trades</h1><div class="tabs" style="margin:0"><button class="tab ${mine ? '' : 'on'}" data-tape="all">All markets</button>${S.me ? `<button class="tab ${mine ? 'on' : ''}" data-tape="mine">Mine</button>` : ''}</div></div>
    <div class="panel tape-stats">${tapeStats()}</div><div class="panel">${all.length ? `<table class="trades tape"><colgroup>${tm ? '<col class="c-t">' : ''}<col><col class="c-p"><col class="c-q"><col class="c-n"><col class="c-n"></colgroup>
      <tr>${tm ? '<th>Time</th>' : ''}<th>Market</th><th class="r">Price</th><th class="r">Qty</th><th>Buyer</th><th>Seller</th></tr>
      ${all.map(t => `<tr class="${S.me && (t.buyer === S.me.name || t.seller === S.me.name) ? 'my' : ''}">${tm ? `<td class="muted">${clock(t.time)}</td>` : ''}<td class="mk"><a class="qlink" href="#/m/${t.m.id}">${tapeLabel(t.m)}</a></td>
        <td class="r ${t.aggressor === 'BUY' ? 'pos' : t.aggressor === 'SELL' ? 'neg' : ''}">${fp(t.m, t.price)}</td><td class="r">${t.qty}</td><td class="who">${who(t.buyer)}</td><td class="who">${who(t.seller)}</td></tr>`).join('')}</table>`
      : `<div class="muted">No trades yet.</div>`}</div>`);
}
function renderLeaderboard() {
  setHTML($('#view'), `<div class="page-h"><h1>Leaderboard</h1><span class="muted">Ranked by equal-weighted P&amp;L: each settled market is scaled so its winners share $100, whatever its multiplier or volume. Open markets count once they settle. Coin flips count in P&amp;L only</span></div>
    ${S.me ? '' : `<div class="login-bar">Log in to trade and get on the board.<button class="btn btn-dark btn-sm" data-login>Log in</button></div>`}
    <div class="panel">${S.lb.length ? `<table class="lb"><tr><th>#</th><th>Name</th><th class="r">Trades</th><th class="r">Volume</th><th class="r">Realized</th><th class="r">Unrealized</th><th class="r">P&amp;L</th><th class="r">Equal-weighted</th></tr>
      ${S.lb.map(r => `<tr class="${r.name === S.me?.name ? 'me' : ''}"><td>${r.rank}</td><td>${r.anon ? `<span class="muted" title="Anonymous">${esc(r.name)}</span>` : `<a class="qlink" href="#/u/${r.id}">${esc(r.name)}</a>`}</td><td class="r">${r.trades}</td><td class="r">${r.volume || 0}</td><td class="r">${signed(r.realized || 0)}</td><td class="r">${signed(r.unrealized || 0)}</td><td class="r">${signed(r.pnl)}</td><td class="r"><b>${signed(r.equal || 0)}</b></td></tr>`).join('')}</table>`
      : `<div class="muted">Nobody has signed up yet.</div>`}</div>`);
}

// ---------------------------------------------------------------- bots page
function renderBots() {
  const base = esc(API || location.origin);
  setHTML($('#view'), `<div class="page-h"><h1>Bots</h1><span class="muted">Trade from code with the same account</span></div>
    <div class="panel bots"><h3>Connect</h3>
      <p>Log in: <code>POST ${base}/api/login</code> with <code>{"name","pin"}</code>. Send the returned <code>data.token</code> as <code>Authorization: Bearer …</code>.</p>
      <p>Stream (Server-Sent Events): <code>GET ${base}/api/stream?bot=1&amp;t=TOKEN</code>. You get a <code>snapshot</code>, then <code>book</code>, <code>trades</code>, <code>fills</code> (yours), <code>me</code> (your orders and positions) and <code>markets</code>.</p>
      <p>Missed fills after a reconnect: <code>GET /api/fills?since=SEQ</code>, where SEQ is the last <code>seq</code> you saw.</p></div>
    <div class="panel bots"><h3>Commands</h3><p><code>POST /api/cmd</code> with JSON. Prices are integers: cents for Yes/No, value × 100 otherwise (value × 100 × <code>mult</code> on markets that have a <code>mult</code>: with 100, 4.92 is 49200).</p>
    <p>Spread markets (those with <code>legs</code>) also have <code>impliedBids</code> and <code>impliedAsks</code> in their book. An order that trades on one fills in the two leg markets, not in the spread: you get one fill per leg, with your order's id.</p>
      <pre>{"op":"order","marketId":1,"side":"BUY","price":42,"qty":1,
 "clientId":"a1","tif":"IOC","postOnly":false}
{"op":"replace","orderId":9,"price":43,"qty":1}
{"op":"quote","marketId":1,"theo":45,"spread":4,"qty":1}
{"op":"cancel","orderId":9}
{"op":"cancelAll","marketId":1}</pre>
      <p class="muted">Replacing an order at the same price with a smaller size keeps its queue spot. If a replace is refused, the old order stays.</p></div>
    <div class="panel bots"><h3>Limits</h3><ul>
      <li>60 new orders a minute (cancels and same-price size cuts are free)</li>
      <li>15 requests a second, bursts of 30</li>
      <li>±15 position per market, counting open orders; 200 open orders</li></ul>
      <p class="muted">Be nice: no spamming the book or off-market orders.</p></div>`);
}

// ---------------------------------------------------------------- viewers page (admin)
async function loadViews() {
  if (S.vwBusy) return;
  S.vwBusy = true;
  try {
    const r = await fetch(API + '/api/admin/views', { headers: { Authorization: 'Bearer ' + tok } }), j = await r.json();
    if (j.ok) S.vw = j.data;
    S.vwErr = j.ok ? '' : j.error;
  } catch { S.vwErr = 'Could not load.'; }
  S.vwBusy = false; S.vwAt = Date.now();
  if (route().page === 'viewers') render();
}
const dur = s => s < 60 ? '<1 min' : s < 3600 ? `${Math.round(s / 60)} min` : `${Math.floor(s / 3600)} h ${Math.floor(s % 3600 / 60)} min`;
// Bars, one per time slot. The line above says the peak, or the bar under the pointer.
function viewBars(bars, label, tick, unit) {
  const top = bars.reduce((a, b) => b.n > a.n ? b : a), max = Math.max(1, top.n), n = bars.length;
  const val = b => `${num(b.n)} ${unit}${b.n === 1 ? '' : 's'}`;
  const peak = top.n ? `Peak: ${val(top)}, ${label(top.at)}` : 'No viewers yet';
  return `<div class="vchart"><div class="vread" data-peak="${esc(peak)}">${esc(peak)}</div>
    <div class="vbars" role="img" aria-label="${esc(peak)}">${bars.map(b => `<div class="vbar" data-tip="${esc(`${val(b)}, ${label(b.at)}`)}"><i style="height:${b.n / max * 100}%"></i></div>`).join('')}</div>
    <div class="vaxis">${[0, 1, 2, 3].map(i => `<span>${tick(bars[Math.floor(i * n / 4)].at)}</span>`).join('')}</div></div>`;
}
function renderViewers() {
  const v = $('#view');
  if (!S.me?.admin) return renderAdmin();
  if (!S.vwAt || Date.now() - S.vwAt > 15e3) loadViews();
  const d = S.vw;
  if (!d) return setHTML(v, `<div class="empty">${S.vwErr ? esc(S.vwErr) : 'Loading…'}</div>`);
  const hm = { hour: 'numeric', minute: '2-digit' }, day = { weekday: 'short', day: 'numeric', month: 'short' }, today = d.days[0];
  const kpi = (k, x, sub) => `<div class="kpi"><div class="k">${k}</div><div class="v">${x}</div><div class="muted">${sub}</div></div>`;
  const hour = h => `${h % 12 || 12} ${h < 12 ? 'am' : 'pm'}`, wk = !!S.vwWeek;
  setHTML(v, `<div class="page-h"><h1>Viewers</h1><a class="muted" href="#/admin">← Admin</a></div>
    ${S.vwErr ? `<div class="banner done">${esc(S.vwErr)} Showing the last numbers.</div>` : ''}
    <div class="kpis">${kpi('Looking now', d.now, `${d.nowIn} logged in`)}${kpi('Open in the background', d.background, 'connected, not on screen')}
      ${kpi('Visitors today', today?.visitors || 0, `${today?.loggedIn || 0} traders`)}${kpi('Visits today', today?.visits || 0, `${dur(today?.secs || 0)} in total`)}</div>
    <div class="panel"><div class="page-h" style="margin-bottom:8px"><h3 style="margin:0">Viewers over time</h3><div class="tabs" style="margin:0"><button class="tab ${wk ? '' : 'on'}" data-vweek="0">24 hours</button><button class="tab ${wk ? 'on' : ''}" data-vweek="1">7 days</button></div></div>
      ${wk ? viewBars(d.week, t => `${sydney(t, { ...day, ...hm })} to ${sydney(t + 2 * 36e5, hm)}`, t => sydney(t, day), 'viewer')
        : viewBars(d.day, t => `${sydney(t, { weekday: 'short', ...hm })} to ${sydney(t + 9e5, hm)}`, t => sydney(t, { weekday: 'short', ...hm }), 'viewer')}</div>
    <div class="panel"><h3>Busiest hours <span class="muted" style="font-size:13px;font-weight:480">average viewers in each hour, last 30 days, Sydney time</span></h3>
      ${viewBars(d.hours, h => `${hour(h)} to ${hour((h + 1) % 24)}`, hour, 'viewer')}</div>
    <div class="panel"><h3>By day</h3>${d.days.length ? `<table><tr><th>Day</th><th class="r">Visitors</th><th class="r">Traders</th><th class="r">Visits</th><th class="r">Time on screen</th></tr>
      ${d.days.map(x => `<tr><td>${sydney(x.at, day)}</td><td class="r">${x.visitors}</td><td class="r">${x.loggedIn}</td><td class="r">${x.visits}</td><td class="r">${dur(x.secs)}</td></tr>`).join('')}</table>` : '<div class="muted">No visits yet.</div>'}</div>
    <div class="panel"><h3>Recent visits</h3>${d.recent.length ? `<table><tr><th>Started</th><th>Who</th><th class="r">Length</th></tr>
      ${d.recent.map(x => `<tr><td class="muted">${sydney(x.start, { ...day, ...hm })}</td><td>${x.name ? esc(x.name) + (x.anon ? ' <span class="muted" title="Anonymous to other traders">🕶</span>' : '') : '<span class="muted">Not logged in</span>'}</td>
        <td class="r">${x.live ? '<span class="live-count">● now</span> · ' : ''}${dur(x.secs)}</td></tr>`).join('')}</table>` : '<div class="muted">No visits yet.</div>'}</div>
    <div class="muted">${d.since ? `Counting since ${sydney(d.since, { ...day, ...hm })}. ` : ''}A visit is time with the page on screen; over 5 minutes away starts a new one. A trader counts once however many devices they use; someone who never logs in counts once per browser. Bots and logged-in admins aren't counted.</div>`);
}
const viewTip = e => {
  const c = e.target.closest?.('.vchart'), b = e.target.closest?.('.vbar');
  document.querySelectorAll('.vread').forEach(r => { r.textContent = b && c?.contains(r) ? b.dataset.tip : r.dataset.peak; });
};
document.addEventListener('pointerover', viewTip);

// ---------------------------------------------------------------- admin page
function renderAdmin() {
  const v = $('#view');
  if (!S.me?.admin) return setHTML(v, `<div class="empty">Admins only. Log in as <b>admin</b>.<br><br>${S.me ? '' : `<button class="btn btn-dark btn-sm" data-login>Log in</button>`}</div>`);
  if (v._h !== 'admin') {
    v._h = 'admin';
    v.innerHTML = `<div class="page-h"><h1>Admin</h1><span><a class="btn btn-sm btn-dark" href="#/viewers">Viewers</a> <a class="btn btn-sm" href="${esc(withTok('/api/admin/trades.csv'))}">Trades CSV</a> <a class="btn btn-sm" href="${esc(withTok('/api/admin/positions.csv'))}">Positions CSV</a></span></div>
      <div class="panel"><h3>Categories</h3><form id="series-form" class="inline" style="margin-bottom:12px"><input id="series-name" placeholder="e.g. Exotics" style="width:200px"><button class="btn btn-sm btn-dark">Create category</button></form><div id="ad-series"></div></div>
      ${NEWS_FORM}
      <div class="panel"><h3>Message a trader</h3><form id="notice-form" autocomplete="off"><div class="row2"><label>Trader<span class="pick-wrap"><input id="n-to" placeholder="firstname_lastname" autocomplete="off"><div class="pick-list" hidden></div></span></label><span></span></div>
        <label>Message <span class="muted">(pops up on their screen until they acknowledge it; pushed too if they have notifications on)</span><textarea id="n-text" rows="3" maxlength="1000"></textarea></label><button class="btn btn-sm btn-dark">Send</button></form></div>
      <div class="panel"><h3>Proposals</h3><div id="ad-props"></div></div>
      <div class="panel"><h3>All markets</h3><div id="ad-markets"></div></div>`;
  }
  const by = sid => S.markets.filter(m => m.seriesId === sid);
  syncNewsForm();
  setHTML($('#ad-series'), S.series.length ? `<table><tr><th>Category (home order)</th><th>Markets</th><th>Actions</th></tr>${S.series.map((s, i) => {
    const ms = by(s.id), c = st => ms.filter(m => m.status === st).length;
    return `<tr><td><button class="btn btn-sm" data-smove="-1" data-sid="${s.id}" ${i ? '' : 'disabled'} title="Move up">↑</button> <button class="btn btn-sm" data-smove="1" data-sid="${s.id}" ${i < S.series.length - 1 ? '' : 'disabled'} title="Move down">↓</button> <b>${esc(s.name)}</b></td><td class="muted">${ms.length} · ${c('OPEN')} live</td>
      <td><button class="btn btn-sm" data-sact="open" data-sid="${s.id}">Open all</button> <button class="btn btn-sm" data-sact="close" data-sid="${s.id}">Close all</button> <button class="btn btn-sm" data-srename="${s.id}">Rename</button> <button class="btn btn-sm" data-sdel="${s.id}">Delete</button></td></tr>`; }).join('')}</table>
    <div class="muted" style="margin-top:8px">Move a market to another category from its page (admin → Edit). Only empty categories can be deleted.</div>`
    : `<div class="muted">No categories yet.</div>`);
  const props = S.markets.filter(m => m.status === 'PROPOSED');
  setHTML($('#ad-props'), props.length ? `<table><tr><th>Question</th><th>By</th><th>Category</th><th>Type</th><th></th></tr>${props.map(m => `<tr><td><a class="qlink" href="#/m/${m.id}">${esc(m.question)}</a></td>
    <td>${esc(m.proposer || 'admin')}</td><td>${esc(seriesName(m.seriesId) || 'Other')}</td><td class="muted">${kindShort(m)}</td>
    <td class="r"><button class="btn btn-sm btn-dark" data-qact="approve" data-mid="${m.id}">Approve</button> <button class="btn btn-sm" data-qact="reject" data-mid="${m.id}">Reject</button></td></tr>`).join('')}</table>` : `<div class="muted">Nothing waiting.</div>`);
  setHTML($('#ad-markets'), S.markets.length ? `<table><tr><th>Question</th><th>Category</th><th>Status</th><th class="r">Volume</th></tr>${S.markets.map(m => `<tr><td><a class="qlink" href="#/m/${m.id}">${esc(m.question)}</a></td>
    <td>${esc(seriesName(m.seriesId) || 'Other')}</td><td>${pill(m)}</td><td class="r">${m.volume}</td></tr>`).join('')}</table>` : `<div class="muted">No markets yet.</div>`);
}

// ---------------------------------------------------------------- dialogs
function syncLogin() {
  const admin = $('#login-name').value.trim().toLowerCase() === 'admin';
  $('#login-pw-row').hidden = !admin; $('#login-pin-row').hidden = admin; $('#login-pin').required = !admin;
}
function openLogin() {
  $('#login-err').textContent = ''; $('#login-pw').value = ''; $('#login-pin').value = '';
  syncLogin();
  $('#dlg-login').showModal(); $('#login-name').focus();
}
const HINT = { BINARY: 'Trades 0–100¢; a YES share pays $1.', NUMERIC: 'Pays the result. No price bounds.',
  CALL: 'Pays max(result − strike, 0). No price bounds.', PUT: 'Pays max(strike − result, 0). No price bounds.' };
function syncPropose() {
  const k = $('#p-kind').value;
  $('#p-num').hidden = k === 'BINARY';
  $('#p-strike-row').hidden = k !== 'CALL' && k !== 'PUT';
  $('#p-mult').disabled = k === 'BINARY';
  const mult = +$('#p-mult').value || 1, tick = +$('#p-tick').value;
  $('#p-hint').textContent = HINT[k] + (k !== 'BINARY' && mult > 1 ? ` Then × $${mult}: each 1 in the price is worth $${mult} per share${tick > 0 ? `, so a ${num(tick)} tick is ${money(tick * mult * 100)}` : ''}.` : '');
}
function openPropose() {
  if (!S.me) return openLogin();
  $('#propose-title').textContent = S.me.admin ? 'New market' : 'Propose a market';
  $('#p-series').innerHTML = seriesOptions();
  const cur = S.series.find(s => String(s.id) === S.cat) || S.series.find(s => /exotic/i.test(s.name)); // default: Exotics
  if (cur) $('#p-series').value = cur.id;
  $('#propose-err').textContent = '';
  syncPropose();
  $('#dlg-propose').showModal(); $('#p-q').focus();
}

// Trader name search (a datalist doesn't show on most phone browsers).
const pickNames = { 'fl-to': () => S.me ? S.lb.filter(r => !r.anon && r.id !== S.me.id).map(r => r.name) : [], 'q-to': () => S.lb.filter(r => !r.anon && r.id !== S.me?.id).map(r => r.name), 'n-to': () => S.lb.map(r => r.name) };
function showPick(inp) {
  const box = inp.nextElementSibling, q = inp.value.trim().toLowerCase();
  const hits = pickNames[inp.id]().filter(n => n.toLowerCase().includes(q) && n.toLowerCase() !== q).slice(0, 8);
  box.innerHTML = hits.map(n => `<button type="button" data-pickname="${esc(n)}">${esc(n)}</button>`).join('');
  box.hidden = !hits.length;
}
document.addEventListener('focusin', e => { if (pickNames[e.target.id]) showPick(e.target); });

// ---------------------------------------------------------------- events
document.addEventListener('close', () => render(), true); // show whatever was waiting behind a dialog
document.addEventListener('keydown', e => {
  if (e.key === 'Enter' && e.target.matches?.('.rfq-quote input')) { e.preventDefault(); e.target.closest('.rfq-quote').querySelector('[data-rfqquote]').click(); }
  // Enter would press the form's first button, whichever side that is.
  if (e.key === 'Enter' && e.target.matches?.('.desk-t input')) { e.preventDefault(); toast('Press Sell or Buy to place the order.', true); }
});
document.addEventListener('click', async e => {
  const pn = e.target.closest('[data-pickname]');
  if (pn) { const inp = pn.parentElement.previousElementSibling; inp.value = pn.dataset.pickname; pn.parentElement.hidden = true; if (inp.id === 'fl-to') { S.flipForm.to = inp.value; renderFlips(); } return; }
  if (!e.target.closest('.pick-wrap')) document.querySelectorAll('.pick-list').forEach(b => b.hidden = true);
  if (S.rpick && !e.target.closest('.react-pick, [data-rpick]')) { S.rpick = null; if ($('#mk-chat')) renderChat(); }
  if (e.target.matches('[data-anon]')) {
    const on = e.target.checked;
    if (await act('anon', { affirm: on }, on ? 'You are now anonymous' : 'Your name is shown again') === undefined && S.me?.anon !== on) e.target.checked = !on;
    return;
  }
  const t = e.target.closest('button, a, tr[data-price], tr[data-dprice]');
  if (!t) return;
  const ds = t.dataset;
  if (t.id === 'btn-login' || 'login' in ds) { e.preventDefault(); return openLogin(); }
  if (t.id === 'btn-logout') { await post('/api/logout').catch(() => {}); setTok(''); S.me = null; connect(); return; }
  if (t.id === 'btn-propose' || 'propose' in ds) { e.preventDefault(); return openPropose(); }
  if (ds.word) {
    if (!S.me) return openLogin();
    const d = $('#dlg-word'); d.dataset.sid = ds.word;
    $('#word-title').textContent = `Propose a word · ${seriesName(+ds.word)}`;
    $('#word-err').textContent = ''; $('#w-word').value = '';
    d.showModal(); return $('#w-word').focus();
  }
  if (ds.rpick) { if (!S.me) return openLogin(); S.rpick = S.rpick === +ds.rpick ? null : +ds.rpick; return renderChat(); }
  if (ds.react) {
    if (!S.me) return openLogin();
    S.rpick = null;
    renderChat();
    return act('react', { chatId: +ds.cid, emoji: ds.react });
  }
  if (ds.fcall) { S.flipForm.call = ds.fcall; return renderFlips(); }
  if (ds.fstake) { S.flipForm.stake = $('#fl-stake').value = ds.fstake; return renderFlips(); }
  if (ds.fliptake) { if (t.closest('#dlg-flip') && Date.now() - S.flipPopAt < 700) return; t.disabled = true; await act('flip.take', { flipId: +ds.fliptake }); t.disabled = false; return; }
  if (ds.flipno) return act('flip.decline', { flipId: +ds.flipno }, 'Declined');
  if (ds.flipcancel) return act('flip.cancel', { flipId: +ds.flipcancel }, t.textContent === 'Dismiss' ? '' : 'Cancelled');
  if (ds.rfqmode) { S.rfqMode = ds.rfqmode; return render(); }
  if ('pushon' in ds) return enablePush(true);
  if (ds.rfqmk) { S.rfqMid = +ds.rfqmk; location.hash = '#/rfq'; return; }
  if (ds.rfqquote) {
    const q = rfqById(+ds.rfqquote), box = t.closest('.rfq-quote'), bid = parsePrice(q, box.querySelector('[data-rb]').value), ask = parsePrice(q, box.querySelector('[data-ra]').value);
    if (bid == null || ask == null) return toast('Enter a bid and an ask.', true);
    return act('rfq.quote', { rfqId: q.id, marketId: q.marketId, mult: q.mult || 1, bid, ask }, 'Quote sent');
  }
  if ('rfqlater' in ds) { hideRFQPop(); $('#dlg-rfq').close(); return; }
  if (ds.rfqpass) return act('rfq.pass', { rfqId: +ds.rfqpass }, 'Passed');
  if (ds.rfqcancel) return act('rfq.cancel', { rfqId: +ds.rfqcancel }, 'Cancelled');
  if (ds.rfqtrade) {
    if (t.closest('#dlg-rfq') && Date.now() - S.rfqPopAt < 700) return;
    const q = rfqById(+ds.rfqtrade), buy = ds.side === 'BUY';
    if (+ds.px !== (buy ? q.ask : q.bid)) return toast('The price just changed. Check it and try again.', true);
    return act('rfq.trade', { rfqId: q.id, marketId: q.marketId, mult: q.mult || 1, side: ds.side }, `${buy ? 'Bought' : 'Sold'} ${q.qty} @ ${fp(q, buy ? q.ask : q.bid)}`);
  }
  if ('toticket' in ds) return $('#mk-ticket').scrollIntoView({ behavior: 'smooth', block: 'start' });
  if ('close' in ds) return t.closest('dialog').close();
  if (ds.cat) { S.cat = ds.cat; return render(); }
  if (ds.newsdel) return act('news.del', { value: +ds.newsdel }, 'Deleted');
  if (ds.desk) { location.hash = '#/desk/' + ds.desk; return; }
  if (ds.dcx) return act('cancelAll', { marketId: +ds.mid, side: ds.dcxside, level: +ds.dcx }, n => `Cancelled ${n}`);
  if (ds.dprice) { const m = S.byId[+ds.mid], inp = $('#dp-' + m.id); inp.value = m.kind === 'BINARY' ? ds.dprice : num(+ds.dprice / per(m)); inp.focus(); return; }
  if (ds.dquick) {
    const m = S.byId[+ds.mid], price = ds.dquick === 'BUY' ? m.ask : m.bid;
    if (price == null) return;
    const r = await act('order', { marketId: m.id, side: ds.dquick, price, qty: 1 });
    if (r) toast(r.filled ? `${ds.dquick === 'BUY' ? 'Bought' : 'Sold'} 1 @ ${fp(m, price)}` : `Price moved: order resting @ ${fp(m, price)}`);
    return;
  }
  if (ds.trade) {
    e.preventDefault();
    const m = S.byId[+ds.trade];
    Object.assign(S.ticket, { mid: m.id, side: ds.side, price: '' });
    const p = ds.side === 'BUY' ? m.ask : m.bid;
    if (p != null && m.status === 'OPEN') S.ticket.price = m.kind === 'BINARY' ? String(p) : num(p / per(m));
    location.hash = `#/m/${m.id}`;
    return;
  }
  if (ds.price && t.matches('tr')) {
    const m = S.byId[route().id];
    S.ticket.price = m.kind === 'BINARY' ? ds.price : num(+ds.price / per(m));
    // Copies the price only: never flip a Buy or Sell the trader picked.
    if (S.ticket.side === 'QUOTE') S.ticket.side = ds.side;
    if ($('#t-price')) $('#t-price').value = S.ticket.price;
    if (phone()) $('#mk-ticket').scrollIntoView({ behavior: 'smooth', block: 'start' });
    return updateTicket(m);
  }
  if (ds.quick) {
    const m = S.byId[S.ticket.mid], price = ds.quick === 'BUY' ? m.ask : m.bid;
    if (price == null) return;
    const r = await act('order', { marketId: m.id, side: ds.quick, price, qty: 1 });
    if (r) toast(r.filled ? `${ds.quick === 'BUY' ? 'Bought' : 'Sold'} 1 @ ${fp(m, price)}${impliedNote(m, r)}` : `Price moved: order resting @ ${fp(m, price)}`);
    return;
  }
  if (ds.tside) { S.ticket.side = ds.tside; return updateTicket(S.byId[S.ticket.mid]); }
  if (ds.step) {
    const m = S.byId[S.ticket.mid];
    let p = parsePrice(m, S.ticket.price);
    if (p == null) p = headline(m) ?? (m.kind === 'BINARY' ? 50 : 0);
    else p += +ds.step * m.tick;
    if (m.max > m.min) p = Math.min(m.max, Math.max(m.min, p));
    S.ticket.price = m.kind === 'BINARY' ? String(p) : num(p / per(m));
    $('#t-price').value = S.ticket.price;
    return updateTicket(m);
  }
  if (ds.cancel) return act('cancel', { orderId: +ds.cancel }, 'Cancelled');
  if ('resolve' in ds) {
    const m = S.byId[route().id];
    const value = ds.resolve !== '' ? +ds.resolve : parsePrice(m, $('#r-val').value);
    if (value == null) return toast('Enter the result.', true);
    if (!confirm(`Propose that "${m.question}" resolves ${resText(m, value)}?`)) return;
    return act('resolve', { marketId: m.id, value }, 'Proposed — now it needs votes');
  }
  if ('settle' in ds) {
    const m = S.byId[route().id];
    const value = ds.settle !== '' ? +ds.settle : parsePrice(m, $('#s-val').value);
    if (value == null) return toast('Enter the result.', true);
    if (!confirm(`Settle "${m.question}" at ${resText(m, value)} now? This is final.`)) return;
    return act('settle', { marketId: m.id, value }, 'Settled');
  }
  if (ds.vweek) { S.vwWeek = ds.vweek === '1'; return render(); }
  if (ds.tape) { S.tapeMine = ds.tape === 'mine'; return render(); }
  if (ds.notif) { askNotify(); enablePush(true); return render(); }
  if ('setmult' in ds) {
    const m = S.byId[route().id], v = +$('#x-val').value, was = m.mult || 1;
    if (!Number.isInteger(v) || v < 1 || v > 100) return toast('Enter a whole number from 1 to 100.', true);
    if (v === was) return toast(`It's already × $${v}.`, true);
    if (!confirm(`Change "${m.question}" from × $${was} to × $${v}?\n\nPrices stay the same, but everyone's open orders, past trades and P&L here are rescaled.`)) return;
    return act('mult', { marketId: m.id, mult: was, value: v }, `Multiplier is now × $${v}`);
  }
  if (ds.count) { if (!S.me) return openLogin(); return act('count', { marketId: +ds.mid, value: +ds.count }); }
  if (ds.vote) return act('vote', { marketId: route().id, affirm: ds.vote === '1' });
  if (ds.cxprice) return act('cancelAll', { marketId: S.byId[route().id].id, side: ds.cxside, level: +ds.cxprice }, n => `Cancelled ${n}`);
  if (ds.cancelall !== undefined) return act('cancelAll', { marketId: +ds.cancelall }, n => `Cancelled ${n}`);
  if (ds.mact) return marketAction(S.byId[route().id], ds.mact);
  if (ds.qact) return act('market.action', { marketId: +ds.mid, action: ds.qact }, ds.qact === 'approve' ? 'Approved' : 'Rejected');
  if (ds.smove) return act('series.move', { seriesId: +ds.sid, value: +ds.smove });
  if (ds.srename) {
    const n = prompt('New name', seriesName(+ds.srename));
    return n && act('series.rename', { seriesId: +ds.srename, name: n }, 'Renamed');
  }
  if (ds.sdel) return confirm(`Delete "${seriesName(+ds.sdel)}"?`) && act('series.delete', { seriesId: +ds.sdel }, 'Deleted');
  if (ds.sact) {
    return act('series.action', { seriesId: +ds.sid, action: ds.sact }, n => `${n} market${n === 1 ? '' : 's'} updated`);
  }
});
document.addEventListener('input', e => {
  if (e.target.id === 'chat-in') { sug.i = 0; suggest(); }
  if (pickNames[e.target.id]) showPick(e.target);
  const T = S.ticket, id = e.target.id;
  if (id === 'search') { S.q = e.target.value; if (route().page !== 'home') location.hash = '#/'; return render(); }
  if (id === 'login-name') syncLogin();
  if (id === 'fl-to') { S.flipForm.to = e.target.value; return renderFlips(); }
  if (id === 'fl-stake') { S.flipForm.stake = e.target.value; return renderFlips(); }
  if (id === 'p-kind' || id === 'p-mult' || id === 'p-tick') syncPropose();
  if (id === 'q-mk' || id === 'q-kind') syncRFQForm(id === 'q-mk');
  const map = { 't-theo': 'theo', 't-spread': 'spread', 't-price': 'price', 't-qty': 'qty', 't-exp': 'exp', 't-custom': 'custom' };
  if (map[id]) { T[map[id]] = e.target.value; updateTicket(S.byId[T.mid]); }
  if (id === 't-ao') T.ao = e.target.checked;
});
document.addEventListener('change', e => { if (['t-exp', 't-ao', 'p-kind', 'q-mk', 'q-kind'].includes(e.target.id)) e.target.dispatchEvent(new Event('input', { bubbles: true })); });
document.addEventListener('submit', async e => {
  const id = e.target.id;
  if (id === 'flip-form') {
    e.preventDefault();
    if (!S.me) return openLogin();
    const F = S.flipForm, name = F.to.trim().toLowerCase(), whom = S.lb.find(r => !r.anon && r.name === name && r.id !== S.me.id);
    if (name && !whom) return toast(`No trader called ${name}.`, true);
    return act('flip', { value: +F.stake, call: F.call, opponent: whom?.id || 0 }, whom ? `Asked ${whom.name}` : 'Flip requested');
  }
  if (id === 'ticket-form') { e.preventDefault(); return submitTicket(); }
  if (e.target.dataset.dform) {
    e.preventDefault();
    const m = S.byId[+e.target.dataset.dform], side = e.submitter?.value || 'BUY';
    const price = parsePrice(m, $('#dp-' + m.id).value), qty = Math.floor(+$('#dq-' + m.id).value);
    if (price == null) return toast('Enter a price.', true);
    const r = await act('order', { marketId: m.id, side, price, qty });
    if (r) toast(r.filled ? `${side === 'BUY' ? 'Bought' : 'Sold'} ${r.filled} @ ${fp(m, price)}${r.remaining ? `, ${r.remaining} resting` : ''}` : `${side === 'BUY' ? 'Bid' : 'Offer'} ${qty} @ ${fp(m, price)} resting`);
    return;
  }
  if (id === 'chat-form') {
    e.preventDefault();
    const inp = $('#chat-in'), text = inp.value.trim();
    if (!text) return;
    askNotify();
    try { await cmd('chat', { marketId: route().id, text }); inp.value = ''; const el = $('#mk-chat'); el._seen = false; }
    catch (err) { if (S.me) toast(err.message, true); }
    return;
  }
  if (id === 'news-form') {
    e.preventDefault();
    if (await act('news', { text: $('#nw-text').value, marketId: +$('#nw-mk').value }, 'News posted') !== undefined) { $('#nw-text').value = ''; $('#nw-mk').value = '0'; }
    return;
  }
  if (id === 'notice-form') {
    e.preventDefault();
    if (await act('admin.notice', { name: $('#n-to').value, text: $('#n-text').value }, 'Sent')) { $('#n-text').value = ''; }
    return;
  }
  if (id === 'form-push') {
    e.preventDefault(); $('#dlg-push').close();
    if (e.submitter?.value === 'yes' && pushOK()) return enablePush(true);
    localStorage.pushLater = Date.now(); return;
  }
  if (id === 'form-notice') {
    e.preventDefault();
    const dn = $('#dlg-notice'); dn.close(); S.acked[+dn.dataset.id] = true;
    if (e.submitter?.id === 'notice-view' && dn.dataset.mid) location.hash = '#/m/' + dn.dataset.mid;
    return act('notice.ack', { value: +dn.dataset.id });
  }
  if (id === 'rfq-form') {
    e.preventDefault();
    const mid = +$('#q-mk').value, m = S.byId[mid], kind = mid ? m.kind : $('#q-kind').value, pk = { kind, mult: m?.mult };
    const tick = Math.round(+$('#q-tick').value * per(pk));
    const name = $('#q-to').value.trim().toLowerCase(), whom = S.lb.find(r => !r.anon && r.name === name && r.id !== S.me.id);
    if (!whom) return toast(name ? `No trader called ${name}.` : 'Pick a trader.', true);
    const rfq = { to: whom.id, marketId: mid, question: $('#q-q').value, kind, tick, qty: Math.floor(+$('#q-qty').value), text: $('#q-msg').value, mins: +$('#q-mins').value };
    if (S.rfqMode === 'offer') {
      rfq.offer = true; rfq.bid = parsePrice(pk, $('#q-bid').value); rfq.ask = parsePrice(pk, $('#q-ask').value);
      if (rfq.bid == null || rfq.ask == null) return toast('Enter your bid and ask.', true);
    }
    if (await act('rfq', { rfq }, rfq.offer ? 'Price sent' : 'Request sent')) { $('#q-msg').value = ''; $('#q-bid').value = ''; $('#q-ask').value = ''; }
    return;
  }
  if (id === 'series-form') { e.preventDefault(); const n = $('#series-name'); if (await act('series.create', { name: n.value }, 'Category created')) n.value = ''; return; }
  if (id === 'form-login') {
    e.preventDefault();
    try { const d = await post('/api/login', { name: $('#login-name').value, password: $('#login-pw').value, pin: $('#login-pin').value });
      setTok(d.token); $('#dlg-login').close(); connect(); askNotify();
      if (d.created) $('#dlg-warn').showModal(); }
    catch (err) { $('#login-err').textContent = err.message; }
    return;
  }
  if (id === 'form-word') {
    e.preventDefault();
    try {
      await cmd('proposeWord', { seriesId: +$('#dlg-word').dataset.sid, word: $('#w-word').value });
      $('#dlg-word').close(); toast('Word added and open');
    } catch (err) { $('#word-err').textContent = err.message; }
    return;
  }
  if (id === 'form-propose') {
    e.preventDefault();
    const kind = $('#p-kind').value, c = v => Math.round(+v * 100);
    const spec = { question: $('#p-q').value, description: $('#p-d').value, seriesId: +$('#p-series').value, kind };
    if (kind !== 'BINARY') { spec.mult = +$('#p-mult').value || 1; spec.tick = c($('#p-tick').value) * spec.mult; }
    if (kind === 'CALL' || kind === 'PUT') spec.strike = c($('#p-strike').value) * spec.mult;
    try {
      const mid = await cmd('propose', { spec });
      $('#dlg-propose').close(); $('#form-propose').reset(); syncPropose();
      toast('Market created and open');
      location.hash = `#/m/${mid}`;
    } catch (err) { $('#propose-err').textContent = err.message; }
  }
});
window.addEventListener('hashchange', render);
setInterval(() => { if (route().page === 'trades') render(); }, 15e3);
setInterval(() => { if (route().page === 'viewers' && S.me?.admin && !document.hidden) loadViews(); }, 15e3);
setInterval(() => document.querySelectorAll('[data-ends]').forEach(el => { el.textContent = left(el.dataset.ends); }), 1000);
connect();
