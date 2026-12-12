'use strict';
/* Talaria's web app. Everything shown that came from outside (mail, calendars, the model, the web) is put
   on the page as text, never as markup, so nothing a stranger writes can run or restyle anything. */

const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];

// ---------- small helpers ----------
function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v == null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'text') el.textContent = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  add(el, kids);
  return el;
}
function add(el, kids) {
  for (const k of kids.flat(Infinity)) {
    if (k == null || k === false) continue;
    el.append(k instanceof Node ? k : document.createTextNode(String(k)));
  }
}
// Rebuilding a page must not move the reader: run fn, then put the scroll back where it was.
function keepScroll(body, fn) {
  const sc = body.closest('.scroll');
  const top = sc ? sc.scrollTop : 0;
  fn();
  if (sc) sc.scrollTop = top;
}
const ICONS = {
  mic: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5 11a7 7 0 0 0 14 0M12 18v3"/></svg>',
  check: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>',
  x: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18"/></svg>',
  spin: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" aria-hidden="true"><path d="M12 3a9 9 0 1 0 9 9"/></svg>',
  shield: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3l7 3v5c0 4.5-3 8-7 10-4-2-7-5.5-7-10V6z"/><path d="M9 12l2 2 4-4"/></svg>',
  info: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 8v5M12 16.5v.01"/></svg>',
  eye: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z"/><circle cx="12" cy="12" r="2.8"/></svg>',
  cpu: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="6" y="6" width="12" height="12" rx="3"/><path d="M9 2v3M15 2v3M9 19v3M15 19v3M2 9h3M2 15h3M19 9h3M19 15h3"/><rect x="10" y="10" width="4" height="4" rx="1"/></svg>',
  lock: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="5" y="11" width="14" height="9" rx="3"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/></svg>',
  link: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1"/><path d="M14 10a4 4 0 0 0-5.7 0l-3 3A4 4 0 0 0 11 18.7l1-1"/></svg>',
  bell: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 9a6 6 0 0 1 12 0c0 6 2 7 2 7H4s2-1 2-7z"/><path d="M10 20a2 2 0 0 0 4 0"/></svg>',
  user: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="8" r="3.5"/><path d="M5 20a7 7 0 0 1 14 0"/></svg>',
  back: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M19 12H5M11 6l-6 6 6 6"/></svg>',
  refresh: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 12a8 8 0 1 1-2.6-5.9"/><path d="M20 4v5h-5"/></svg>',
  left: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M15 6l-6 6 6 6"/></svg>',
  right: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 6l6 6-6 6"/></svg>',
  plus: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>',
  minus: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12h14"/></svg>',
  up: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 19V5M6 11l6-6 6 6"/></svg>',
  down: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 5v14M6 13l6 6 6-6"/></svg>',
  del: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 6H9l-6 6 6 6h12zM13 10l4 4M17 10l-4 4"/></svg>',
  zoom: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="11" cy="11" r="6.5"/><path d="M16 16l4.5 4.5M11 8.5v5M8.5 11h5"/></svg>',
  speaker: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 9.5v5h3.5L12 18.5v-13L7.5 9.5z"/><path d="M15.5 9a4 4 0 0 1 0 6M18 6.5a8 8 0 0 1 0 11"/></svg>',
  stop: '<svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><rect x="6.5" y="6.5" width="11" height="11" rx="2"/></svg>',
  chev: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" width="20" height="20"><path d="M9 6l6 6-6 6"/></svg>',
};
function icon(name) {
  const t = document.createElement('template');
  t.innerHTML = ICONS[name]; // fixed strings above, never anything from outside
  return t.content.firstChild;
}
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const standalone = () => window.matchMedia('(display-mode: standalone)').matches || navigator.standalone === true;
const isIOS = () => /iphone|ipad|ipod/i.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);

class AuthError extends Error {}
async function api(path, opts = {}) {
  const init = { method: opts.method || 'GET', headers: {}, credentials: 'same-origin' };
  if (init.method !== 'GET') {
    init.headers['X-Talaria'] = '1';
    if (opts.raw) init.body = opts.body; // FormData goes through untouched
    else { init.headers['Content-Type'] = 'application/json'; init.body = JSON.stringify(opts.body || {}); }
  }
  let r;
  try { r = await fetch(path, init); } catch { throw new Error('You appear to be offline.'); }
  if (r.status === 401 && path !== '/api/login') { showLogin(); throw new AuthError(); }
  if (!r.ok) {
    let msg = 'Something went wrong.';
    try { msg = (await r.json()).error || msg; } catch { /* keep the generic message */ }
    throw new Error(msg);
  }
  return r.status === 204 ? null : r.json();
}

let toastTimer;
function toast(text) {
  let t = $('#toast');
  if (!t) { t = h('div', { id: 'toast', class: 'toast', role: 'status' }); document.body.append(t); }
  t.textContent = text; t.classList.add('show');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.classList.remove('show'), Math.min(12000, Math.max(3500, text.length * 60))); // a long message stays long enough to read
}

// ---------- state ----------
const S = {
  msgs: new Map(), order: [], epoch: 0, seq: 0, es: null, connected: false, running: false,
  model: '', paused: false, zone: undefined, version: '', tab: 'chat', sub: '', telegram: false, tgOn: false,
  today: null, blocks: new Map(), retry: 1000, installEvent: null,
  pinned: true, ownTop: 0, smoothUntil: 0, lastUserScroll: 0, dirty: false, flushTimer: 0,
  agents: [], agentsAt: 0, profile: {},
};

const fmtTime = (d) => new Intl.DateTimeFormat([], { hour: '2-digit', minute: '2-digit', hourCycle: 'h23', timeZone: S.zone }).format(d);
const dayKey = (d) => new Intl.DateTimeFormat('en-CA', { timeZone: S.zone }).format(d);
const fmtDay = (d) => new Intl.DateTimeFormat([], { weekday: 'short', day: 'numeric', month: 'short', timeZone: S.zone }).format(d);
function fmtWhen(d) { return dayKey(d) === dayKey(new Date()) ? fmtTime(d) : fmtDay(d); }

// ---------- sign in ----------
function showLogin() {
  S.es && S.es.close(); S.es = null;
  $('#app').hidden = true; $('#login').hidden = false;
  setTimeout(() => $('#password').focus(), 50);
}
$('#login-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const err = $('#login-error'); err.hidden = true;
  const btn = e.submitter || $('#login-form button'); btn.disabled = true;
  try {
    await api('/api/login', { method: 'POST', body: { password: $('#password').value } });
    $('#password').value = '';
    await renderInstall();
start();
  } catch (x) { err.textContent = x.message; err.hidden = false; }
  btn.disabled = false;
});

// ---------- markdown (small, and safe: it only ever builds elements and text) ----------
// A link written as [label](https://address) is shown as its label with the address it really goes to beside it, so a
// label can never hide where a tap leads. Only http and https are links; a bare address is shown as itself.
// Also: *italic* or _italic_ (not inside a word, so 2*3*4 and snake_case stay as written), ~~struck~~, and a <br> a
// table cell uses for a line break, which is the only tag ever taken from the text.
const INLINE = /(`[^`\n]+`|\*\*(?:[^*\n]|\*(?!\*))+?\*\*|~~[^~\n]+~~|(?<![\w*])\*(?![\s*])[^*\n]*?[^\s*]\*(?![\w*])|(?<![\w_])_(?![\s_])[^_\n]*?[^\s_]_(?![\w_])|<br\s*\/?>|\[[^\]\n]+\]\(https?:\/\/[^\s)]+\)|https?:\/\/[^\s<>]+[^\s<>.,;:!?')\]]|\/api\/files\/[0-9a-fA-F]+)/g;
function hostOf(url) { try { return new URL(url).hostname.replace(/^www\./, ''); } catch { return ''; } }
function inline(text) {
  const out = []; let last = 0, m;
  const re = new RegExp(INLINE); // its own position: inline calls itself for what is inside bold or italics
  while ((m = re.exec(text))) {
    if (m.index > last) out.push(text.slice(last, m.index));
    const t = m[0];
    let link;
    if (t.startsWith('`')) out.push(h('code', { text: t.slice(1, -1) }));
    else if (t.startsWith('**')) out.push(h('b', null, ...inline(t.slice(2, -2)))); // code or a link inside bold still renders
    else if (t.startsWith('~~')) out.push(h('s', null, ...inline(t.slice(2, -2))));
    else if (/^<br/i.test(t)) out.push(document.createElement('br'));
    else if ((t[0] === '*' || t[0] === '_') && t.length > 2) out.push(h('i', null, ...inline(t.slice(1, -1))));
    else if (t.startsWith('/api/files/')) out.push(fileChip(t)); // a kept file, served by this server
    else if (t.startsWith('[') && (link = /^\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)$/.exec(t))) {
      const host = hostOf(link[2]);
      out.push(h('a', { href: link[2], target: '_blank', rel: 'noopener noreferrer', title: link[2], text: link[1] }));
      if (host && !link[1].includes(host)) out.push(h('span', { class: 'host', text: ' ' + host })); // where it really goes
    }
    else out.push(h('a', { href: t, target: '_blank', rel: 'noopener noreferrer', text: t })); // shows the address it goes to
    last = m.index + t.length;
  }
  if (last < text.length) out.push(text.slice(last));
  return out;
}
function isTableSep(line) { return /^\s*\|?[\s:|-]+\|[\s:|-]*$/.test(line) && line.includes('-'); }
// A cell may hold a pipe written as \| , and one inside `code`; neither ends the cell.
function tableRow(line) {
  const s = line.trim().replace(/^\|/, '').replace(/(?<!\\)\|$/, '');
  const cells = []; let cur = '', code = false;
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (c === '\\' && s[i + 1] === '|') { cur += '|'; i++; continue; }
    if (c === '`') code = !code;
    if (c === '|' && !code) { cells.push(cur.trim()); cur = ''; continue; }
    cur += c;
  }
  cells.push(cur.trim());
  return cells;
}
function prose(text, frag) {
  let para = [], list = null, quote = [], table = null;
  const flushPara = () => { if (para.length) { frag.append(h('p', null, ...para.flatMap((l, i) => i ? [document.createElement('br'), ...inline(l)] : inline(l)))); para = []; } };
  const flushList = () => { if (list) { frag.append(list); list = null; } };
  const flushQuote = () => { if (quote.length) { frag.append(h('blockquote', null, ...quote.flatMap((l, i) => i ? [document.createElement('br'), ...inline(l)] : inline(l)))); quote = []; } };
  const flushTable = () => {
    if (!table) return;
    const t = h('table');
    const cols = table[0].length;
    const fit = (row) => { const r = row.slice(0, cols); while (r.length < cols) r.push(''); return r; }; // every row as wide as the head
    t.append(h('thead', null, h('tr', null, ...table[0].map((c) => h('th', null, ...inline(c))))));
    t.append(h('tbody', null, ...table.slice(1).map((row) => h('tr', null, ...fit(row).map((c) => h('td', null, ...inline(c)))))));
    const wrap = h('div', { class: 'tablewrap' }, t);
    frag.append(wrap); table = null;
  };
  const lines = text.split('\n');
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    let m;
    if (line.includes('|') && i + 1 < lines.length && isTableSep(lines[i + 1])) {
      flushPara(); flushList(); flushQuote(); flushTable();
      table = [tableRow(line)]; i++;
      continue;
    }
    if (table) {
      if (line.includes('|') && line.trim()) { table.push(tableRow(line)); continue; }
      flushTable();
    }
    if ((m = /^>\s?(.*)/.exec(line))) { flushPara(); flushList(); quote.push(m[1]); continue; }
    flushQuote();
    if ((m = /^\s*[-*•]\s+(.*)/.exec(line)) || (m = /^\s*\d+[.)]\s+(.*)/.exec(line))) {
      flushPara();
      const ordered = /^\s*\d/.test(line);
      if (!list || (list.tagName === 'OL') !== ordered) { flushList(); list = h(ordered ? 'ol' : 'ul'); }
      list.append(h('li', null, ...inline(m[1])));
    } else if ((m = /^#{1,4}\s+(.*)/.exec(line))) {
      flushPara(); flushList(); frag.append(h('h4', null, ...inline(m[1])));
    } else if (!line.trim()) { flushPara(); flushList(); }
    else { flushList(); para.push(line); }
  }
  flushPara(); flushList(); flushQuote(); flushTable();
}
function markdown(text) {
  const frag = document.createDocumentFragment();
  text.split('```').forEach((part, i) => {
    if (i % 2 === 1) {
      const nl = part.indexOf('\n');
      frag.append(h('pre', null, h('code', { text: (nl >= 0 ? part.slice(nl + 1) : part).replace(/\n$/, '') })));
    } else prose(part, frag);
  });
  return frag;
}

// ---------- the conversation ----------
function upsert(m) {
  if (!S.msgs.has(m.id)) S.order.push(m.id);
  S.msgs.set(m.id, m);
  if (S.order.length > 500) S.msgs.delete(S.order.shift());
}
function pendingHandoffs() { return S.order.map((id) => S.msgs.get(id)).filter((m) => m.role === 'handoff' && m.state === 'pending'); }
function pendingAsks() { return S.order.map((id) => S.msgs.get(id)).filter((m) => m.role === 'approval' && m.state === 'pending'); }
function toolRunning() { return S.order.some((id) => { const m = S.msgs.get(id); return m.role === 'tool' && m.state === 'running'; }); }
function working() { return S.running; }

function groupBlocks() {
  const out = [];
  for (const id of S.order) {
    const m = S.msgs.get(id);
    if (m.role === 'tool') {
      const last = out[out.length - 1];
      if (last && last.kind === 'tools') { last.items.push(m); continue; }
      out.push({ kind: 'tools', key: 't' + m.id, items: [m] });
    } else out.push({ kind: m.role, key: 'm' + m.id, m });
  }
  return out;
}

function parseAsk(text) {
  const first = text.split('\n')[0];
  const fence = /```[^\n]*\n([\s\S]*?)\n```/.exec(text);
  const before = fence ? text.slice(first.length, fence.index).trim() : '';
  const after = fence ? text.slice(fence.index + fence[0].length).trim() : '';
  const code = fence ? fence[1] : text.slice(first.length).trim();
  return { title: first, code, why: before, note: after };
}

function askCard(m, opts = {}) {
  const { title, code, why, note } = parseAsk(m.text);
  const pending = m.state === 'pending';
  const card = h('div', { class: 'ask' + (pending ? '' : ' done') });
  card.append(h('div', { class: 'ask-head' },
    h('span', { class: 'ask-icon' }, icon('shield')),
    h('span', { class: 'ask-title', text: title }),
    pending && h('span', { class: 'pill brass', text: 'WAITING' })));
  if (why) card.append(h('div', { class: 'ask-why', text: why }));
  if (code) card.append(h('div', { class: 'code', text: code }));
  if (pending) {
    if (note) card.append(h('div', { class: 'note', text: note }));
    const answer = async (choice, btns) => {
      btns.forEach((b) => (b.disabled = true));
      try { await api('/api/approve', { method: 'POST', body: { token: m.token, choice } }); }
      catch (e) { if (!(e instanceof AuthError)) toast(e.message); btns.forEach((b) => (b.disabled = false)); }
    };
    const btns = [];
    const mk = (label, cls, choice) => { const b = h('button', { class: 'btn ' + cls, type: 'button', text: label, onclick: () => answer(choice, btns) }); btns.push(b); return b; };
    card.append(h('div', { class: 'btn-row' }, mk('Deny', '', 'deny'), m.always && mk('Always', '', 'always'), mk('Allow', 'primary', 'allow')));
  } else {
    const v = { allowed: ['ok', 'Allowed'], always: ['ok', 'Allowed, and always allowed'], denied: ['bad', 'Denied'], expired: ['quiet', 'No longer waiting'] }[m.state] || ['quiet', m.state];
    card.append(h('div', { class: 'verdict ' + v[0] }, icon(v[0] === 'bad' ? 'x' : v[0] === 'ok' ? 'check' : 'info'), v[1]));
  }
  return card;
}

// A kept file is offered two ways: View opens it inside the app, Download saves it.
function fileChip(path) {
  const id = path.slice('/api/files/'.length);
  return h('span', { class: 'filechip' },
    h('button', { type: 'button', class: 'linkbtn', text: 'View', onclick: () => openDoc(id) }),
    h('a', { href: path, text: 'Download', download: '', rel: 'noopener' }));
}
function fileLinks(text) {
  const parts = String(text || '').split(/(\/api\/files\/[0-9a-fA-F]+)/g);
  return parts.map((p, i) => (i % 2 === 1 ? fileChip(p) : p));
}
// A presented question becomes tappable buttons: tapping sends the option's
// label as the reply, and the agent records the pick. Anything that does not
// parse stays plain text.
function choiceCard(text) {
  const head = /^question ([0-9a-f]{32}):\n(.+) \((pick one|compare), \d+ options[^\n]*\n/.exec(text || '');
  if (!head) return null;
  const lines = text.slice(head[0].length).split('\n');
  const options = [];
  let cur = null;
  for (const line of lines) {
    let m;
    if ((m = /^(\d+)\.\s+(.+)$/.exec(line))) {
      cur = { label: m[2].replace(/\s+★$/, ''), details: [], sources: [] };
      options.push(cur);
    } else if (cur && (m = /^\s+-\s+(.+)$/.exec(line))) {
      if (/^https?:\/\//.test(m[1]) || /^.+?:\s*https?:\/\//.test(m[1])) cur.sources.push(m[1]);
      else cur.details.push(m[1]);
    }
  }
  if (!options.length || options.length > 12) return null;
  const card = h('div', { class: 'choice' }, h('div', { class: 'choice-title', text: head[2] }));
  for (const o of options) {
    const btn = h('button', { type: 'button', class: 'choice-opt', text: o.label, onclick: () => sendText(o.label) });
    card.append(btn);
    for (const d of o.details.slice(0, 2)) card.append(h('div', { class: 'choice-sub', text: d }));
  }
  return card;
}
const TOOL_LABELS = [
  [/^email_/, 'Mail'], [/^calendar_/, 'Calendar'], [/^browser_/, 'Browser'], [/^finance_/, 'Finance'],
  [/^files_|^pdf_/, 'Files'], [/^goal_/, 'Goal'], [/^watch_/, 'Watch'], [/^cron_|^task_/, 'Task'], [/^web_/, 'Web'],
];
function toolLabel(name) { for (const [re, label] of TOOL_LABELS) if (re.test(name)) return label; return 'Tool'; }
function toolCard(t) {
  const card = h('div', { class: 'toolcard' });
  const head = h('button', { class: 'toolhead', type: 'button', 'aria-expanded': 'false' },
    icon(t.state === 'ok' ? 'check' : t.state === 'error' ? 'x' : 'spin'),
    h('span', { class: 'tag', text: toolLabel(t.tool) }),
    h('span', { class: 'grow', text: t.tool }),
    t.ms ? h('em', { text: (t.ms / 1000).toFixed(1) + 's' }) : null,
    h('span', { class: 'chev' }, icon('right')));
  const body = h('div', { class: 'toolresult', hidden: '' }, markdown(t.result || ''));
  head.addEventListener('click', () => {
    const open = body.hidden;
    body.hidden = !open;
    head.setAttribute('aria-expanded', String(open)); // the arrow turns with it, in the stylesheet
  });
  // Mail, pages, documents, plans and spending are shown as what they are, in
  // the thread; the raw result stays one tap away under the heading.
  const rich = t.state === 'ok' ? richResult(t) : null;
  card.append(...[head, rich, body].filter(Boolean)); // a tool with no card of its own leaves it out; a bare null would be written as the word
  return card;
}
function buildBlock(b, isLast) {
  if (b.kind === 'user') return h('div', { class: 'msg-user' }, fileLinks(b.m.text), S.profile.avatar ? h('span', { class: 'me', 'aria-hidden': 'true', text: S.profile.avatar }) : null);
  if (b.kind === 'tools') {
    if (b.items.some((t) => t.result)) return h('div', { class: 'toolcards' }, b.items.map((t) => t.result ? toolCard(t)
      : h('div', { class: 'chips' }, h('span', { class: 'chip ' + t.state }, icon(t.state === 'ok' ? 'check' : t.state === 'error' ? 'x' : 'spin'), t.tool, t.ms ? h('em', { text: (t.ms / 1000).toFixed(1) + 's' }) : null))));
    return h('div', { class: 'chips' }, b.items.map((t) => h('span', { class: 'chip ' + t.state },
      icon(t.state === 'ok' ? 'check' : t.state === 'error' ? 'x' : 'spin'), t.tool,
      t.ms ? h('em', { text: (t.ms / 1000).toFixed(1) + 's' }) : null)));
  }
  if (b.kind === 'approval') return askCard(b.m);
  if (b.kind === 'handoff') return handoffCard(b.m);
  const streaming = isLast && working();
  const body = h('div', { class: 'msg-bot' + (streaming ? ' cursor' : '') });
  if (!streaming) {
    const card = choiceCard(b.m.text || '');
    if (card) { body.append(card); return body; }
  }
  body.append(markdown(b.m.text || ''));
  if (!streaming && b.m.profile) body.append(replyMeta(b.m, isLast));
  if (S.channel && S.channel.agent_id) return h('div', { class: 'msg-agent' }, agentFace(S.channel.agent_id, S.channel.agent, 30), body); // a reply from one of your agents shows its face
  return body;
}

// Under each reply: which model wrote it and why it was chosen, thumbs, and (on the latest) a way to ask again on a stronger one.
function replyMeta(m, isLast) {
  const name = m.model ? (m.profile && m.profile !== m.model ? m.model + ' · ' + m.profile : m.model) : m.profile;
  const row = h('div', { class: 'reply-meta' },
    h('span', { class: 'who', title: m.why || '', text: 'Answered by ' + name }),
    m.why ? h('span', { class: 'why', text: m.why }) : null);
  const thumb = (v, label, sym) => h('button', {
    class: 'thumb' + (m.vote === v ? ' on' : ''), type: 'button', 'aria-label': label, 'aria-pressed': m.vote === v ? 'true' : 'false', text: sym,
    onclick: async () => {
      try { await api('/api/feedback', { method: 'POST', body: { id: m.id, vote: m.vote === v ? '' : v } }); }
      catch (e) { if (!(e instanceof AuthError)) toast(e.message); }
    },
  });
  row.append(readButton(m));
  row.append(h('span', { class: 'thumbs' }, thumb('up', 'Good answer', '👍'), thumb('down', 'Poor answer', '👎')));
  const many = !S.settings || !S.settings.profiles || S.settings.profiles.length > 1;
  if (isLast && many) {
    row.append(h('button', {
      class: 'thumb retry', type: 'button', text: '↻ Try a stronger model', onclick: async (e) => {
        e.currentTarget.disabled = true;
        try { const d = await api('/api/retry', { method: 'POST', body: { id: m.id } }); toast('Trying again on ' + d.profile + '…'); }
        catch (err) { if (!(err instanceof AuthError)) toast(err.message); e.currentTarget.disabled = false; }
      },
    }));
  }
  return row;
}
function signature(b, isLast) {
  if (b.kind === 'tools') return b.items.map((t) => t.state + t.ms).join();
  if (b.kind === 'assistant') return b.m.text + (S.channel && S.channel.agent_id || '') + (isLast && working() ? '|' : '') + '|' + (b.m.model || '') + (b.m.profile || '') + (b.m.vote || '') + (isLast ? 'L' : '') + (S.speak && S.speak.available ? 'S' : '');
  return b.m.text + '|' + b.m.state;
}

// ---------- keeping the reader's place ----------
// The thread follows the newest message only while the reader is "pinned" to the bottom. Pinned changes
// only when the reader scrolls, and never because something above or below changed size, so:
//  - an update can never take a reader who scrolled up back down, however small the scroll was;
//  - a reader at the bottom stays there while an answer streams in, a tool chip appears, or the keyboard opens;
//  - a reader higher up keeps looking at the same message while the thread changes around it;
//  - while a finger or wheel is moving the thread, updates wait until it stops, so they cannot interrupt it.
const threadEl = () => $('#thread');
const gapBelow = (t) => t.scrollHeight - t.scrollTop - t.clientHeight;
// Every scroll the page does itself goes through here, which records exactly where it left the thread. A scroll event
// that finds the thread anywhere else is the reader's; one that finds it where the page put it is not.
function setTop(v) {
  const t = threadEl();
  t.scrollTop = v;
  S.ownTop = t.scrollTop; // the position actually reached, after the browser has limited it
}
function toBottom() { setTop(threadEl().scrollHeight); }
// The reader may have scrolled in the same frame as an update, before the page has heard about it. Whenever the thread is
// not where the page last put it, that is the reader's doing, and it settles whether they are still at the bottom.
function noticeReader() {
  const t = threadEl();
  if (performance.now() >= S.smoothUntil && Math.abs(t.scrollTop - S.ownTop) >= 2) {
    S.lastUserScroll = performance.now();
    S.pinned = gapBelow(t) < 24;
  }
}
const interacting = () => performance.now() - S.lastUserScroll < 140;
function flushLater() {
  clearTimeout(S.flushTimer);
  S.flushTimer = setTimeout(() => { if (interacting()) flushLater(); else if (S.dirty) renderChat(); }, 160);
}
function updateJump() { const t = threadEl(); $('#jump').hidden = S.pinned || gapBelow(t) < 200; }

let renderQueued = false;
function renderChat() {
  if (renderQueued) return;
  renderQueued = true;
  requestAnimationFrame(() => {
    renderQueued = false;
    if (interacting()) { S.dirty = true; flushLater(); return; } // the reader is mid-scroll: do it when they stop
    S.dirty = false;
    doRenderChat();
  });
}
// Stay at the bottom, but only if the reader is still there: used by everything that moves the thread by itself.
function followBottom() {
  noticeReader();
  if (S.pinned) toBottom();
}
function doRenderChat() {
  const thread = threadEl();
  noticeReader();

  // If the reader is not at the bottom, remember which message is at the top of their view, and where.
  let anchorKey = null, anchorGap = 0;
  if (!S.pinned) {
    for (const el of thread.children) {
      if (el.dataset.key && el.offsetTop + el.offsetHeight > thread.scrollTop + thread.offsetTop) {
        anchorKey = el.dataset.key; anchorGap = el.offsetTop - thread.scrollTop; break;
      }
    }
  }

  const blocks = groupBlocks();
  const keep = new Set();
  let prev = null;
  blocks.forEach((b, i) => {
    const last = i === blocks.length - 1;
    const sig = signature(b, last);
    let rec = S.blocks.get(b.key);
    if (!rec || rec.sig !== sig) {
      const el = buildBlock(b, last);
      el.dataset.key = b.key;
      if (rec) rec.el.replaceWith(el);
      rec = { el, sig };
      S.blocks.set(b.key, rec);
    }
    keep.add(b.key);
    if (prev) { if (prev.nextSibling !== rec.el) prev.after(rec.el); }
    else if (thread.firstChild !== rec.el) thread.prepend(rec.el);
    prev = rec.el;
  });
  for (const [k, rec] of S.blocks) if (!keep.has(k)) { rec.el.remove(); S.blocks.delete(k); }

  // while it works and nothing is streaming yet, show that it is thinking
  let dots = $('#thinking');
  const lastBlock = blocks[blocks.length - 1];
  const need = working() && (!lastBlock || lastBlock.kind !== 'assistant' || !lastBlock.m.text);
  if (need && !dots) thread.append(h('div', { id: 'thinking', class: 'typing', 'aria-label': 'Working' }, h('i'), h('i'), h('i')));
  else if (!need && dots) dots.remove();
  else if (need && dots) thread.append(dots);

  if (S.pinned) toBottom();
  else if (anchorKey) {
    const el = S.blocks.get(anchorKey)?.el;
    if (el && el.isConnected) {
      const want = el.offsetTop - anchorGap;
      if (Math.abs(thread.scrollTop - want) > 1) setTop(want);
    }
  }
  updateJump();
  renderChrome();
}
// What the reader does with the thread, and nothing else, decides whether it follows the newest message.
$('#thread').addEventListener('scroll', () => {
  const t = threadEl();
  noticeReader();
  if (S.dirty) flushLater();
  updateJump();
}, { passive: true });
for (const type of ['touchmove', 'wheel']) {
  $('#thread').addEventListener(type, () => { S.lastUserScroll = performance.now(); }, { passive: true });
}
$('#jump').addEventListener('click', () => {
  const t = threadEl();
  S.pinned = true;
  S.smoothUntil = performance.now() + 900; // the smooth scroll passes through places that must not unpin
  t.scrollTo({ top: t.scrollHeight, behavior: 'smooth' });
  setTimeout(() => { if (S.pinned) toBottom(); updateJump(); }, 900);
  updateJump();
});
// A change in the thread's own size (the agents strip appearing, the keyboard opening, the window turning) must not
// move a reader who is at the bottom; and text that settles into its real font afterwards must not either.
if ('ResizeObserver' in window) new ResizeObserver(() => { if (!$('#screen-chat').hidden) followBottom(); }).observe($('#thread'));
document.fonts?.addEventListener?.('loadingdone', () => { if (!$('#screen-chat').hidden) followBottom(); });

// header, badge, composer buttons
function renderChrome() {
  const run = working();
  const busy = run || S.agents.length > 0; // the agent, or something it started that is still going
  $('#logo').classList.toggle('work', busy);
  const dot = $('#dot');
  dot.className = 'dot ' + (!S.connected ? 'off' : busy ? 'work' : 'on');
  const count = S.agents.length;
  // The status names the current work, not just that something is working.
  const current = count === 1 ? 'Working · ' + doingText(S.agents[0]) : count > 1 ? `${count} agents working` : busy ? 'Working…' : null;
  $('#status-text').textContent = !S.connected ? 'Reconnecting…' : S.paused ? 'Paused · chat still works'
    : current || (S.channel ? (S.channel.agent ? 'Agent · ' + S.channel.agent + (S.channel.read_only ? ' · looks only' : '') : 'Channel · ' + S.channel.title) : (S.side ? 'Side chat · ' : 'Online') + (S.side ? S.side : S.model ? ' · ' + S.model : ''));
  const n = pendingAsks().length + pendingHandoffs().length;
  const ab = $('#agent-badge');
  ab.hidden = n === 0 && S.agents.length === 0; ab.textContent = String(n || S.agents.length); ab.classList.toggle('work', n === 0);
  const hasText = $('#input').value.trim().length > 0;
  $('#send').hidden = run && !hasText;
  $('#stop').hidden = !(run && !hasText);
  $('#send').disabled = !hasText;
  $('#quick').hidden = run || hasText;
  if (typeof renderWelcome === 'function') { renderWelcome(); renderGreet(); renderSuggest(); } // more.js may not have loaded yet on the first paint
  document.title = n ? `(${n}) Talaria` : 'Talaria';
  if (S.tab === 'agents') { const sig = n + '|' + S.agents.length; if (sig !== S.agentsSig) { S.agentsSig = sig; renderAgentsPage(); } }
}

// ---------- who is working ----------
const KINDS = { main: 'MAIN', sub: 'HELPER', task: 'TASK', goal: 'GOAL', watch: 'WATCH', job: 'JOB' };
function setAgents(list) {
  const before = S.agents.length;
  const was = S._prevAgents || [];
  S.agents = Array.isArray(list) ? list : [];
  if (S.agents.length < before && S.tab === 'agents') loadAgentsPage(); // something ended: it is now in the finished list
  // Background completions surface where the reader is: finished helpers,
  // tasks, goals, watches and jobs toast once, and the Agents badge links to
  // the saved result. The main reply never toasts; it is already on screen.
  const ended = was.filter((w) => w.kind !== 'main' && !S.agents.some((n) => n.id === w.id));
  S._prevAgents = S.agents.slice();
  if (ended.length && S.tab !== 'agents') toast(ended.length === 1 ? 'Finished — see Agents for the result.' : `${ended.length} finished — see Agents for the results.`);
  S.agentsAt = Date.now();
  renderAgents(); renderChrome(); updateNow();
}
const elapsed = (w) => {
  const s = Math.max(0, Math.round(((w.ageMs || 0) + (Date.now() - S.agentsAt)) / 1000));
  return s < 60 ? s + 's' : Math.floor(s / 60) + 'm ' + String(s % 60).padStart(2, '0') + 's';
};
const doingText = (w) => !w.doing ? 'thinking…' : /^waiting/.test(w.doing) ? w.doing : 'using ' + w.doing;
function renderAgents() {
  const box = $('#agents');
  box.hidden = S.agents.length === 0;
  box.replaceChildren(...S.agents.map((w) => h('div', { class: 'agent', 'data-id': w.id },
    h('span', { class: 'pulse', 'aria-hidden': 'true' }),
    h('span', { class: 'k ' + w.kind, text: KINDS[w.kind] || w.kind.toUpperCase() }),
    h('span', { class: 'l', text: w.label }),
    w.kind !== 'main' && w.model ? h('span', { class: 'm', text: w.model }) : null,
    h('span', { class: 'd', text: doingText(w) }),
    h('span', { class: 'tick', text: elapsed(w) }))));
}
// Times tick on the page, without asking the server.
setInterval(() => {
  if (!S.agents.length || document.hidden) return;
  for (const w of S.agents) for (const t of $$(`[data-id="${w.id}"] .tick`)) t.textContent = elapsed(w);
}, 1000);

const who = (w) => (w.kind === 'main' ? 'Main agent' : 'Agent #' + w.id);
function nowCard() {
  const card = h('div', { class: 'card', id: 'now' }, h('h2', null, 'Working now', h('small', { text: S.agents.length ? S.agents.length + ' running' : '' })));
  if (!S.agents.length) { card.append(h('div', { class: 'empty', text: 'Nothing is working right now.' })); return card; }
  const rows = h('div', { class: 'rows' });
  for (const w of S.agents) {
    rows.append(h('div', { class: 'row', 'data-id': w.id }, h('span', { class: 'k ' + w.kind, text: KINDS[w.kind] || w.kind.toUpperCase() }),
      h('span', { class: 'grow' }, h('span', { class: 't', text: w.label }),
        h('span', { class: 's mono', text: [who(w), w.model].filter(Boolean).join(' · ') }),
        h('span', { class: 's mono', text: doingText(w) })),
      h('span', { class: 'when tick', text: elapsed(w) })));
  }
  card.append(rows);
  return card;
}
function updateNow() { const el = $('#now'); if (el && S.tab === 'agents') keepScroll(el, () => el.replaceWith(nowCard())); }

// The Agents screen: what waits for you, who is working, what is set up to run on its own, what has finished, and
// the switch that stops it all.
let recentAgents = [], standing = [], doneTasks = [], ctl = null;
async function loadAgentsPage() {
  const body = $('#agents-body');
  if (!body.children.length) body.replaceChildren(h('div', { class: 'skeleton' }));
  try {
    loadSuggestions(); loadRecipes().then(() => { if (S.tab === 'agents' && S.tasksView === 'next') renderAgentsPage(); });
    const [d, c] = await Promise.all([api('/api/agents'), api('/api/control'), loadRuns(), loadRoutines(), loadPersonas(), (useBoard(''), api('/api/board')).then((b) => { if (!BOARD.project) boardTake(b); }).catch((e) => { if (e instanceof AuthError) throw e; })]);
    recentAgents = d.recent || []; standing = d.jobs || []; doneTasks = d.tasks || []; ctl = c; S.paused = c.paused;
  } catch (e) { if (e instanceof AuthError) return; toast(e.message); }
  renderAgentsPage();
}
function ago(iso) {
  const s = Math.max(0, Math.round((Date.now() - new Date(iso)) / 1000));
  return s < 60 ? 'just now' : s < 3600 ? Math.floor(s / 60) + ' min ago' : s < 86400 ? Math.floor(s / 3600) + ' h ago' : fmtDay(new Date(iso));
}
function duration(sec) { return sec < 60 ? sec + 's' : Math.floor(sec / 60) + 'm ' + (sec % 60) + 's'; }
function fmtSize(n) { n = Number(n) || 0; if (n < 1024) return n + ' B'; if (n < 1048576) return (n / 1024).toFixed(n < 10240 ? 1 : 0) + ' KB'; return (n / 1048576).toFixed(1) + ' MB'; }
const ASK_POLICY = {
  deletes_and_posts: 'Talaria asks before deleting anything or posting on social media. Everything else it just does.',
  strict: 'Talaria asks before running commands, changing files or sending anything out.',
};
function historyCard() {
  const done = S.order.map((id) => S.msgs.get(id)).filter((m) => m.role === 'approval' && m.state !== 'pending').reverse().slice(0, 40);
  if (!done.length) return null;
  const rows = h('div', { class: 'rows' });
  for (const m of done) {
    const bad = m.state === 'denied', expired = m.state === 'expired';
    const mark = h('span', { class: 'mark ' + (bad ? 'bad' : expired ? 'quiet' : 'ok') }, icon(bad ? 'x' : expired ? 'info' : 'check'));
    rows.append(h('div', { class: 'row' }, mark,
      h('span', { class: 'grow' }, h('span', { class: 't', text: parseAsk(m.text).title }), h('span', { class: 's', text: { allowed: 'You allowed it', always: 'You always allow it', denied: 'You denied it', expired: 'It ran out of time' }[m.state] })),
      h('span', { class: 'when', text: fmtWhen(new Date(m.at)) })));
  }
  const d = h('details', { class: 'card fold' }, h('summary', null, h('span', { class: 'display', text: 'Answered lately' }), h('small', { text: String(done.length) })), rows);
  if (S.historyOpen) d.setAttribute('open', '');
  d.addEventListener('toggle', () => { S.historyOpen = d.open; });
  return d;
}
function activityCard() {
  if (!ctl || !ctl.activity) return null;
  const max = Math.max(1, ...ctl.activity), total = ctl.activity.reduce((a, b) => a + b, 0);
  const bars = h('div', { class: 'bars', role: 'img', 'aria-label': `Activity over the last 24 hours: ${total} actions` });
  ctl.activity.forEach((v, i) => { const b = h('i', { class: i === ctl.activity.length - 1 ? 'now' : '' }); b.style.height = Math.max(5, (v / max) * 100) + '%'; bars.append(b); });
  return h('div', { class: 'card' }, h('h2', null, 'Activity', h('small', { text: total + ' actions in 24 h' })), bars, h('div', { class: 'chart-f' }, h('span', { text: '24 h ago' }), h('span', { text: 'now' })));
}
function renderAgentsPage() {
  if (S.tab !== 'agents') return;
  renderPause();
  const view = S.tasksView || 'active';
  const out = [tasksSeg()];
  if (view === 'active') {
    out.push(needsInputCard(), nowCard(), readyCard(), computerCard());
  } else if (view === 'board') {
    out.push(...boardPage());
  } else if (view === 'next') {
    const sug = suggestionsCard(); if (sug) out.push(sug);
    const rec = recipesEntryCard(); if (rec) out.push(rec);
    const rou = routinesCard(); if (rou) out.push(rou);
    const ag = agentsCard(); if (ag) out.push(ag);
    out.push(standing.length ? jobsCard(standing, 'Set up to run on their own')
      : h('div', { class: 'card' }, h('h2', null, 'Set up to run on their own'), h('div', { class: 'empty', text: 'Nothing yet. Ask for a reminder, a watch on your mail, or a goal to work on, and it will show here.' })));
  } else {
    const fin = h('div', { class: 'card' }, h('h2', null, 'Finished lately'));
    if (!recentAgents.length) fin.append(h('div', { class: 'empty', text: 'Helpers and background work that finish will be listed here.' }));
    else {
      const rows = h('div', { class: 'rows' });
      for (const f of recentAgents.slice(0, 15)) {
        rows.append(h('div', { class: 'row' }, h('span', { class: 'k ' + f.kind, text: KINDS[f.kind] || f.kind.toUpperCase() }),
          h('span', { class: 'grow' }, h('span', { class: 't', text: f.label }), h('span', { class: 's', text: (f.stopped ? 'Stopped after ' : 'Took ') + duration(f.seconds) + (f.model ? ' · ' + f.model : '') })),
          h('span', { class: 'when', text: ago(f.at) })));
      }
      fin.append(rows);
    }
    out.push(fin);
    const res = resolvedCard(); if (res) out.push(res);
    const hist = historyCard(); if (hist) out.push(hist);
    const act = activityCard(); if (act) out.push(act);
  }
  const agentsBody = $('#agents-body');
  keepScroll(agentsBody, () => agentsBody.replaceChildren(...out));
  if (view === 'board') drawLanes();
}
let pauseArmed = false, pauseTimer;
function renderPause() {
  const b = $('#pause-btn');
  if (!ctl) { b.hidden = true; return; }
  b.hidden = false;
  b.className = 'pause' + (S.paused ? ' on' : pauseArmed ? ' armed' : '');
  b.textContent = S.paused ? 'Resume' : pauseArmed ? 'Tap again to pause' : 'Pause all';
  $('#agents-sub').textContent = S.paused ? 'Paused: goals, watches and reminders are held until you resume. Chat still works.' : 'What needs you, what is being worked on, and what is ready to look at.';
}
$('#pause-btn').addEventListener('click', async () => {
  if (!S.paused && !pauseArmed) { pauseArmed = true; clearTimeout(pauseTimer); pauseTimer = setTimeout(() => { pauseArmed = false; renderPause(); }, 4000); renderPause(); return; }
  pauseArmed = false; $('#pause-btn').disabled = true;
  try { const r = await api('/api/pause', { method: 'POST', body: { paused: !S.paused } }); S.paused = r.paused; }
  catch (e) { if (!(e instanceof AuthError)) toast(e.message); }
  $('#pause-btn').disabled = false;
  loadAgentsPage(); renderChrome();
});

// ---------- composer ----------
const input = $('#input');
function autosize() { input.style.height = 'auto'; input.style.height = Math.min(input.scrollHeight, 140) + 'px'; }
// The draft lives in the page, never on the phone: switching conversations or
// reconnecting never clears what was typed (this is a single page, and nothing
// here resets the box), and stopping the agent leaves it alone too. It clears
// only once the message is sent.
input.addEventListener('input', () => { autosize(); renderChrome(); mentionHints(); });
input.addEventListener('keydown', (e) => {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && !matchMedia('(pointer: coarse)').matches) { e.preventDefault(); $('#composer').requestSubmit(); }
});
// Messages written while unreachable wait here, in memory only — the page
// keeps nothing on the phone — and go out in order once the server answers.
let outbox = []; // {text, telegram} or {file: {name, blob}}: files wait the same way words do
let flushing = false, flushAgain = false;
// The follow-up queue is visible: while messages wait, a bar above the
// composer names the count and offers to send now. Stopping the agent never
// drops the queue; it stays until the server answers.
function renderQueue() {
  const bar = $('#queuebar');
  if (!bar) return;
  if (!outbox.length) { bar.hidden = true; bar.replaceChildren(); return; }
  bar.hidden = false;
  bar.replaceChildren(
    h('span', { class: 'grow', text: outbox.length === 1 ? '1 thing waiting — sends when you are back online.' : `${outbox.length} things waiting — send in order when you are back online.` }),
    h('button', { type: 'button', text: 'Send now', onclick: () => flushOutbox() }));
}
async function flushOutbox() {
  if (flushing) { flushAgain = true; return; } // a trigger mid-flush buys one more pass, so nothing waits on a lost wakeup
  if (!outbox.length || !navigator.onLine) { renderQueue(); return; }
  flushing = true;
  do {
    flushAgain = false;
    let sent = 0;
    while (outbox.length) {
      try {
        const first = outbox[0];
        if (first.file) {
          const fd = new FormData(); fd.append('file', first.file.blob, first.file.name);
          await api('/api/files', { method: 'POST', raw: true, body: fd });
        } else {
          await api('/api/send', { method: 'POST', body: first });
        }
      }
      catch { break; } // still unreachable (a 401 also shows the sign-in); the rest waits
      outbox.shift(); sent++;
    }
    renderQueue();
    if (sent) toast(sent === 1 ? 'Sent 1 queued message.' : `Sent ${sent} queued messages.`);
  } while (flushAgain && outbox.length && navigator.onLine);
  flushing = false;
}

async function sendText(text, telegram = false) {
  text = text.trim();
  if (!text) return;
  try { await api('/api/send', { method: 'POST', body: { text, telegram: telegram || undefined } }); }
  catch (e) {
    if (e instanceof AuthError) return false;
    if (!navigator.onLine || e.message === 'You appear to be offline.') {
      outbox.push({ text, telegram: telegram || undefined });
      renderQueue();
      toast(outbox.length === 1 ? 'It will send when you are back online.' : `${outbox.length} things will send when you are back online.`);
      return true; // queued, so the composer does not put it back
    }
    toast(e.message); return false;
  }
  flushOutbox();
  return true;
}
$('#composer').addEventListener('submit', async (e) => {
  e.preventDefault();
  const text = input.value;
  if (!text.trim()) return;
  const viaTelegram = S.tgOn;
  input.value = ''; autosize(); renderChrome();
  if (await sendText(text, viaTelegram)) { S.tgOn = false; renderTg(); }
  else { input.value = text; autosize(); renderChrome(); }
});
// "Also send the result to Telegram": for the next message only, where the agent can reach Telegram.
const tg = $('#tg');
function renderTg() {
  tg.hidden = !S.telegram;
  tg.setAttribute('aria-pressed', String(S.tgOn)); tg.classList.toggle('on', S.tgOn);
  input.placeholder = S.tgOn ? 'Also to Telegram…' : 'Message Talaria';
}
tg.addEventListener('click', () => { S.tgOn = !S.tgOn; renderTg(); input.focus(); });
$('#stop').addEventListener('click', () => sendText('/stop'));
// Attach a PDF or image: the server keeps it, purges it with the rest, and
// tells the conversation, so the agent sees it like anything else sent.
const fileInput = $('#file');
$('#attach').addEventListener('click', () => fileInput.click());
fileInput.addEventListener('change', async () => {
  const f = fileInput.files[0]; fileInput.value = '';
  if (!f) return;
  if (!navigator.onLine) {
    outbox.push({ file: { name: f.name, blob: f } });
    renderQueue();
    toast('No connection — the file waits with the rest.');
    return;
  }
  const fd = new FormData(); fd.append('file', f);
  toast('Uploading ' + f.name + '…');
  try {
    const d = await api('/api/files', { method: 'POST', raw: true, body: fd });
    toast('Kept ' + d.name + '. Expires with the rest.');
    flushOutbox();
  } catch (e) {
    if (e instanceof AuthError) return;
    if (!navigator.onLine || e.message === 'You appear to be offline.') {
      outbox.push({ file: { name: f.name, blob: f } });
      renderQueue();
      toast('No connection — the file waits with the rest.');
    } else toast(e.message);
  }
});
// The conversations sheet: the main conversation first, side chats named after
// what they were opened beside, and each one renamed, archived or brought back.
let sheetArchived = false;
async function openSheet() {
  const body = $('#sheet-body');
  $('#sheet').hidden = false;
  if (!body.children.length) body.replaceChildren(h('div', { class: 'card empty', text: 'Loading…' }));
  try {
    const d = await api('/api/chats' + (sheetArchived ? '?archived=1' : ''));
    body.replaceChildren(...[sheetArchived ? null : rosterCard(), conversationsCard(d.chats || [], sheetArchived)].filter(Boolean));
  } catch (e) { if (!(e instanceof AuthError)) body.replaceChildren(h('div', { class: 'card empty', text: e.message })); }
}
function closeSheet() { $('#sheet').hidden = true; sheetArchived = false; }
// A new chat never loses anything: what was open is kept first, and the new one starts blank.
async function newConversation() {
  closeSheet();
  try { await api('/api/chats', { method: 'POST', body: { new: true } }); }
  catch (e) { if (!(e instanceof AuthError)) toast(e.message); return; }
  await loadState();
  S.pinned = true; toBottom(); // the blank page starts at its bottom
}
async function openConversation(id) {
  closeSheet();
  try { await api('/api/chats', { method: 'POST', body: { open: id } }); }
  catch (e) { if (!(e instanceof AuthError)) toast(e.message); return; }
  await loadState();
  S.pinned = true; toBottom(); // an old conversation opens where it left off: with its latest
}
$('#chats').addEventListener('click', openSheet);
$('#new-chat').addEventListener('click', newConversation);
$('#sheet').addEventListener('click', (e) => { if (e.target.closest('.scrim')) closeSheet(); });
for (const q of ['Give me my morning brief', 'What needs me?', "What's on today?", 'What are you watching for me?']) {
  $('#quick').append(h('button', { type: 'button', text: q, onclick: () => sendText(q) }));
}
// the microphone button: voice notes when a speech service is set up, the browser's own dictation otherwise
// (see initMic, with the rest of the voice code)

// ---------- connection to the server ----------
async function loadState() {
  const d = await api('/api/state');
  S.msgs.clear(); S.order = [];
  for (const m of d.messages) upsert(m);
  setAgents(d.agents);
  S.epoch = d.epoch; S.seq = d.seq; S.running = d.running; S.model = d.model; S.paused = d.paused; S.version = d.version;
  S.telegram = !!d.telegram; renderTg();
  S.zone = d.zone || S.zone; S.profile = d.profile || {}; S.side = d.side || ''; S.channel = d.channel || null; S.suggestion = d.suggestion || null; applyTheme(S.profile.theme);
  if (!S.order.length) S.pinned = true; // a conversation that starts again starts at its bottom
  // Nothing is torn down: messages that are unchanged keep their elements, so the reader's place survives a reconnect.
  renderChat(); renderQueue();
}
function connect() {
  if (S.es) S.es.close();
  const es = new EventSource(`/api/events?epoch=${S.epoch}&after=${S.seq}`);
  S.es = es;
  es.onopen = () => { S.connected = true; S.retry = 1000; renderChrome(); flushOutbox(); };
  es.onmessage = (e) => {
    const ev = JSON.parse(e.data);
    if (ev.seq > S.seq) S.seq = ev.seq;
    if (ev.type === 'msg') { upsert(ev.msg); renderChat(); }
    else if (ev.type === 'run') { S.running = !!ev.on; if (ev.model) S.model = ev.model; renderChat(); }
    else if (ev.type === 'agents') { setAgents(ev.agents); }
    else if (ev.type === 'reset') { loadState().then(connect).catch(() => {}); }
  };
  es.onerror = () => { es.close(); if (S.es === es) S.es = null; S.connected = false; renderChrome(); reconnect(); };
}
let reconnecting = false;
async function reconnect() {
  if (reconnecting) return;
  reconnecting = true;
  try {
    for (;;) {
      await wait(S.retry); S.retry = Math.min(S.retry * 2, 15000);
      try { await loadState(); connect(); return; } catch (e) { if (e instanceof AuthError) return; }
    }
  } finally { reconnecting = false; }
}

// ---------- tabs ----------
const TABS = ['chat', 'today', 'make', 'agents', 'projects', 'settings'];
function route() {
  let [tab, sub = ''] = location.hash.slice(1).split('/');
  if (tab === 'needs' || tab === 'control') tab = 'agents'; // those screens live there now
  if (!TABS.includes(tab)) tab = 'chat';
  S.tab = tab;
  S.sub = tab === 'settings' && SETTINGS_PAGES.some((p) => p.id === sub) ? sub : tab === 'projects' ? decodeURIComponent(sub) : '';
  for (const t of TABS) $('#screen-' + t).hidden = t !== tab;
  $$('#tabs a').forEach((a) => (a.getAttribute('data-tab') === tab ? a.setAttribute('aria-current', 'page') : a.removeAttribute('aria-current')));
  if (tab === 'today') loadToday();
  if (tab === 'make') loadMake();
  if (tab === 'chat') loadSuggestions();
  if (tab === 'agents') loadAgentsPage();
  if (tab === 'projects') loadProjects();
  if (tab === 'settings') { if (S.settings) renderSettings(); loadSettings(); }
  if (tab === 'chat') { S.pinned = true; toBottom(); }
  if (typeof renderWelcome === 'function') { renderWelcome(); renderGreet(); } // they show only on Chat, so coming back must redraw them
}
window.addEventListener('hashchange', route);

// ---------- today ----------
// Each agent has a face of its own, made from its id: a colour, a head, eyes, a mouth and what sits on top, picked
// by a hash so the same agent looks the same everywhere (the Android app makes it the same way, in Avatar.kt) and
// nothing is stored or fetched. It is built element by element from numbers, never from the agent's words.
function faceHash(seed) {
  let x = 0x811c9dc5;
  for (let i = 0; i < seed.length; i++) { x ^= seed.charCodeAt(i); x = Math.imul(x, 0x01000193) >>> 0; }
  return x >>> 0;
}
function faceSvg(seed) {
  const x = faceHash(String(seed || '?')), bg = 'hsl(' + ((x >>> 24) % 24) * 15 + ',58%,66%)', ink = '#2B2620', head = '#FFF8EC';
  const shape = (x >>> 4) % 3, eyes = (x >>> 8) % 5, mouth = (x >>> 12) % 5, top = (x >>> 16) % 4, cheeks = (x >>> 20) & 1;
  const NS = 'http://www.w3.org/2000/svg', svg = document.createElementNS(NS, 'svg');
  svg.setAttribute('viewBox', '0 0 40 40'); svg.setAttribute('aria-hidden', 'true');
  const add = (tag, a) => { const e = document.createElementNS(NS, tag); for (const k in a) e.setAttribute(k, a[k]); svg.append(e); };
  const line = (d) => add('path', { d, fill: 'none', stroke: ink, 'stroke-width': 1.6, 'stroke-linecap': 'round' });
  const box = (x0, y0, w, hh, r, fill, edge) => add('rect', Object.assign({ x: x0, y: y0, width: w, height: hh, rx: r, fill }, edge ? { stroke: ink, 'stroke-width': 1.2 } : {}));
  add('circle', { cx: 20, cy: 20, r: 20, fill: bg });
  if (top === 1 || top === 3) { line('M20 12V7.5'); add('circle', { cx: 20, cy: 6.5, r: 2, fill: head, stroke: ink, 'stroke-width': 1.2 }); }
  if (top === 2 || top === 3) { box(7, 17.5, 4, 7, 1.5, head, true); box(29, 17.5, 4, 7, 1.5, head, true); }
  box(10, 12, 20, 18, [4.5, 9, 2.5][shape], head, true);
  if (eyes === 0) { add('circle', { cx: 16, cy: 20, r: 1.8, fill: ink }); add('circle', { cx: 24, cy: 20, r: 1.8, fill: ink }); }
  else if (eyes === 1) { add('ellipse', { cx: 16, cy: 20, rx: 1.5, ry: 2.5, fill: ink }); add('ellipse', { cx: 24, cy: 20, rx: 1.5, ry: 2.5, fill: ink }); }
  else if (eyes === 2) line('M14.5 21q1.5-2.2 3 0M22.5 21q1.5-2.2 3 0');
  else if (eyes === 3) { box(14.6, 18.6, 2.8, 2.8, 0.6, ink); box(22.6, 18.6, 2.8, 2.8, 0.6, ink); }
  else { box(13, 18, 14, 4, 2, ink); add('circle', { cx: 16.5, cy: 20, r: 1, fill: bg }); add('circle', { cx: 23.5, cy: 20, r: 1, fill: bg }); }
  if (mouth === 0) line('M17 25q3 2.6 6 0');
  else if (mouth === 1) line('M17.5 25.6h5');
  else if (mouth === 2) add('circle', { cx: 20, cy: 25.6, r: 1.5, fill: ink });
  else if (mouth === 3) { box(16.5, 24, 7, 3.2, 1.2, ink); add('path', { d: 'M16.8 25.6h6.4', stroke: head, 'stroke-width': 0.8 }); }
  else line('M18.5 25.2q1.5 1.6 3 0');
  if (cheeks) { add('circle', { cx: 13.6, cy: 24.2, r: 1.4, fill: bg, opacity: 0.75 }); add('circle', { cx: 26.4, cy: 24.2, r: 1.4, fill: bg, opacity: 0.75 }); }
  return svg;
}
// agentFace is an agent's face as an element, size pixels across, named for whoever reads the page aloud.
function agentFace(seed, name, size) {
  const el = h('span', { class: 'face', role: 'img', 'aria-label': name || 'Agent', title: name || '' });
  el.append(faceSvg(seed));
  if (size) { el.style.width = size + 'px'; el.style.height = size + 'px'; }
  return el;
}
const TINTS = [['var(--info-tint)', 'var(--info)'], ['var(--brass-tint)', 'var(--brass-text)'], ['var(--ok-tint)', 'var(--ok)'], ['var(--bad-tint)', 'var(--bad)']];
const BARS = ['var(--brass)', 'var(--info)', 'var(--ok)', 'var(--coral)'];
async function loadToday(fresh) {
  const body = $('#today-body');
  if (!S.today) body.replaceChildren(h('div', { class: 'skeleton' }), h('div', { class: 'skeleton' }));
  try { S.today = await api('/api/today' + (fresh ? '?fresh=1' : '')); S.zone = S.today.zone || S.zone; }
  catch (e) { if (e instanceof AuthError) return; if (!S.today) { body.replaceChildren(h('div', { class: 'card empty', text: e.message })); return; } toast(e.message); }
  renderToday();
}
$('#today-refresh').addEventListener('click', () => loadToday(true));
$('#make-refresh').addEventListener('click', () => loadMake());

function setup(text, hint) {
  return h('div', { class: 'card' }, h('div', { class: 'row' }, h('span', { class: 'tag' }, icon('info')), h('span', { class: 'grow' }, h('span', { class: 't', text }), h('span', { class: 's setup-hint', text: hint }))));
}
function renderToday() {
  const d = S.today; if (!d || S.tab !== 'today') return;
  const now = new Date();
  const hr = Number(new Intl.DateTimeFormat('en-GB', { hour: '2-digit', hourCycle: 'h23', timeZone: S.zone }).format(now));
  $('#today-greeting').textContent = (hr < 12 ? 'Good morning' : hr < 18 ? 'Good afternoon' : 'Good evening') + (S.profile.name ? ', ' + S.profile.name : '') + '.';
  $('#today-date').textContent = new Intl.DateTimeFormat([], { weekday: 'long', day: 'numeric', month: 'long', timeZone: S.zone }).format(now);
  const out = [];
  const n = pendingAsks().length + pendingHandoffs().length;
  if (n) out.push(h('a', { class: 'alert-card', href: '#agents' }, h('span', { class: 'ask-icon' }, icon('shield')),
    h('span', { class: 'grow' }, h('b', { text: n === 1 ? '1 thing needs your OK' : n + ' things need your OK' })), icon('chev')));

  // calendar
  if (!d.agendaOn) out.push(setup('Your calendar is not connected', 'Add TALARIA_CALENDARS in your server settings, then restart.'));
  else if (d.agendaError) out.push(setup('Your calendar could not be read', d.agendaError));
  else {
    const ev = (d.agenda || []).map((e) => ({ ...e, s: new Date(e.start), e: new Date(e.end) })).sort((a, b) => a.s - b.s);
    const timed = ev.filter((e) => !e.allDay), allDay = ev.filter((e) => e.allDay);
    out.push(hero(timed, now));
    const card = h('div', { class: 'card' }, h('h2', null, 'Calendar', h('small', { text: `${ev.length} event${ev.length === 1 ? '' : 's'} · read-only` })));
    if (allDay.length) card.append(h('div', { class: 'allday' }, allDay.map((e) => h('span', { class: 'pill brass', text: e.title }))));
    let marked = false;
    const nowRow = () => h('div', { class: 'nowline' }, h('span', { text: fmtTime(now) }), h('i'), h('b', { text: 'NOW' }));
    timed.forEach((e, i) => {
      if (!marked && e.e > now) { if (e.s > now) card.append(nowRow()); marked = true; }
      card.append(h('div', { class: 'ev' + (e.e <= now ? ' past' : '') },
        h('span', { class: 'tm', text: fmtTime(e.s) }), h('span', { class: 'bar-c' }),
        h('span', { class: 'grow' }, h('span', { class: 't', text: e.title }), h('span', { class: 's', text: [fmtTime(e.s) + '–' + fmtTime(e.e), e.where].filter(Boolean).join(' · ') }))));
      card.lastChild.querySelector('.bar-c').style.background = BARS[i % BARS.length];
    });
    if (!marked && timed.length) card.append(nowRow());
    if (!ev.length) card.append(h('div', { class: 'empty', text: 'Nothing on your calendar today.' }));
    out.push(card);
  }

  // mail
  if (!d.mailOn) out.push(setup('Your email is not connected', 'Add TALARIA_EMAIL and TALARIA_EMAIL_PASSWORD (an app password), then restart.'));
  else if (d.mailError) out.push(setup('Your email could not be read', d.mailError));
  else {
    const mail = d.mail || { unread: 0, items: [] };
    const card = h('div', { class: 'card' }, h('h2', null, 'Inbox', h('small', { class: 'state-info', text: mail.unread ? mail.unread + ' unread' : 'All read' })));
    const rows = h('div', { class: 'rows' });
    mail.items.slice(0, 6).forEach((m, i) => {
      const name = m.from.replace(/\s*<.*>$/, '') || m.from;
      const av = h('span', { class: 'avatar', text: (name.trim()[0] || '?').toUpperCase() });
      av.style.background = TINTS[i % 4][0]; av.style.color = TINTS[i % 4][1];
      rows.append(h('div', { class: 'row' }, av,
        h('span', { class: 'grow' }, h('span', { class: 't', text: name }), h('span', { class: 's', text: m.needs && m.why ? (m.subject || '(no subject)') + ' — ' + m.why : m.subject || '(no subject)' })),
        m.needs ? h('span', { class: 'pill brass', text: 'NEEDS YOU' }) : null,
        h('span', { class: 'when' + (m.unread ? ' state-info' : ''), text: fmtWhen(new Date(m.at)) })));
    });
    card.append(mail.items.length ? rows : h('div', { class: 'empty', text: 'Nothing new in the last few days.' }));
    out.push(card);
  }

  out.push(filesCard(d.files || [], d.files_retention_hours || 12, d.files_quota_mb || 100));

  if (d.jobs && d.jobs.length) out.push(jobsCard(d.jobs));

  const todayBody = $('#today-body');
  keepScroll(todayBody, () => todayBody.replaceChildren(...out));
}

// Downloads live where the user looks: every kept file with its link, and
// the hours left before the server deletes it.
function filesCard(list, hours, quotaMB) {
  const used = list.reduce((n, f) => n + (Number(f.size) || 0), 0);
  const left = (at) => {
    const ms = new Date(at).getTime() + hours * 3600000 - Date.now();
    if (!(ms > 0)) return 'expired';
    const m = Math.floor(ms / 60000);
    if (m < 60) return 'expires in ' + Math.max(m, 1) + 'm';
    if (m < 2880) return 'expires in ' + Math.floor(m / 60) + 'h';
    return 'expires in ' + Math.floor(m / 1440) + 'd';
  };
  const card = h('div', { class: 'card' }, h('h2', null, 'Downloads', h('small', { text: fmtSize(used) + ' of ' + quotaMB + ' MB · auto-deletes after ' + hours + 'h' })));
  if (!list.length) {
    card.append(h('div', { class: 'empty', text: 'Nothing kept right now. Attach a PDF or image in chat, or ask for one.' }));
    return card;
  }
  const rows = h('div', { class: 'rows' });
  list.slice(0, 8).forEach((f) => {
    rows.append(h('div', { class: 'row' },
      h('span', { class: 'grow' }, h('span', { class: 't', text: f.name }), h('span', { class: 's', text: (f.mime || 'file') + ' · ' + fmtSize(f.size) + ' · ' + left(f.created) })),
      h('span', { class: 'acts' }, h('button', { class: 'btn small', type: 'button', text: 'View', onclick: () => openDoc(f.id, f) }),
        h('a', { class: 'btn small', href: '/api/files/' + f.id, text: 'Get', download: '' }))));
  });
  card.append(rows);
  if (list.length > 8) card.append(h('div', { class: 'field-note', text: '+' + (list.length - 8) + ' more — ask in chat for the full list.' }));
  return card;
}

function hero(timed, now) {
  const cur = timed.find((e) => e.s <= now && now < e.e), next = timed.find((e) => e.s > now);
  const C = 2 * Math.PI * 44;
  const gauge = (frac, big, small) => {
    const ns = 'http://www.w3.org/2000/svg';
    const svg = document.createElementNS(ns, 'svg'); svg.setAttribute('viewBox', '0 0 104 104'); svg.setAttribute('fill', 'none'); svg.setAttribute('aria-hidden', 'true');
    const mk = (cls) => { const c = document.createElementNS(ns, 'circle'); c.setAttribute('cx', 52); c.setAttribute('cy', 52); c.setAttribute('r', 44); c.setAttribute('stroke-width', 7); c.setAttribute('class', cls); return c; };
    const arc = mk('arc'); arc.setAttribute('stroke-linecap', 'round'); arc.setAttribute('transform', 'rotate(-90 52 52)');
    arc.setAttribute('stroke-dasharray', C.toFixed(2)); arc.setAttribute('stroke-dashoffset', C.toFixed(2));
    svg.append(mk('track'), arc);
    setTimeout(() => arc.setAttribute('stroke-dashoffset', (C * (1 - Math.max(0.02, Math.min(1, frac)))).toFixed(2)), 60);
    return h('div', { class: 'gauge' }, svg, h('div', { class: 'gauge-in' }, h('b', { text: big }), h('span', { text: small })));
  };
  const orbit = () => { const ns = 'http://www.w3.org/2000/svg'; const s = document.createElementNS(ns, 'svg'); s.setAttribute('class', 'orbit'); s.setAttribute('viewBox', '0 0 260 260'); s.setAttribute('aria-hidden', 'true'); for (const r of [40, 70, 100, 128]) { const c = document.createElementNS(ns, 'circle'); c.setAttribute('cx', 130); c.setAttribute('cy', 130); c.setAttribute('r', r); s.append(c); } return s; };
  let kick, ev, g;
  if (cur) { kick = 'Happening now'; ev = cur; const left = Math.max(0, Math.round((cur.e - now) / 60000)); g = gauge((now - cur.s) / (cur.e - cur.s), String(left), 'MIN LEFT'); }
  else if (next) { kick = 'Next up'; ev = next; const mins = Math.max(0, Math.round((next.s - now) / 60000)); g = gauge(1 - Math.min(mins, 120) / 120, mins >= 120 ? Math.round(mins / 60) + 'h' : String(mins), mins >= 120 ? 'HOURS' : 'MIN'); }
  if (!ev) return h('div', { class: 'hero' }, orbit(), h('div', { class: 'hero-in' }, gauge(1, '0', 'LEFT'), h('div', null, h('div', { class: 'big', text: 'Nothing else today' }), h('div', { class: 'sub', text: 'Enjoy the quiet.' }))));
  return h('div', { class: 'hero' }, orbit(), h('div', { class: 'hero-in' }, g, h('div', { class: 'grow' }, h('div', { class: 'big', text: ev.title }), h('div', { class: 'sub', text: [fmtTime(ev.s) + ' – ' + fmtTime(ev.e), ev.where].filter(Boolean).join(' · ') }), h('span', { class: 'when-pill', text: kick }))));
}
setInterval(() => { if (S.tab === 'today' && S.today && !document.hidden) renderToday(); }, 30000);

function jobsCard(jobs, title = 'Working for You') {
  const card = h('div', { class: 'card' }, h('h2', null, title));
  const rows = h('div', { class: 'rows' });
  for (const j of jobs) {
    const kind = j.kind.toLowerCase();
    const acts = h('span', { class: 'acts' });
    if (j.id) {
      const act = async (action, label, btn) => {
        btn.disabled = true;
        try {
          const d = await api('/api/jobs', { method: 'POST', body: { kind: j.kind, id: j.id, action } });
          toast(label + ': ' + j.title);
          if (S.tab === 'agents') { standing = d.jobs || []; renderAgentsPage(); } else loadToday(true);
        } catch (e) { if (!(e instanceof AuthError)) toast(e.message); btn.disabled = false; }
      };
      if (j.kind !== 'TIME') {
        const paused = j.state === 'Paused';
        const b = h('button', { class: 'btn small', type: 'button', text: paused ? 'Resume' : 'Pause' });
        b.addEventListener('click', () => act(paused ? 'resume' : 'pause', paused ? 'Resumed' : 'Paused', b));
        acts.append(b);
      }
      const del = h('button', { class: 'btn small danger', type: 'button', text: j.kind === 'GOAL' ? 'Drop' : 'Delete' });
      del.addEventListener('click', () => act('delete', j.kind === 'GOAL' ? 'Dropped' : 'Deleted', del));
      acts.append(del);
    }
    rows.append(h('div', { class: 'row' }, h('span', { class: 'tag ' + kind, text: j.kind }),
      h('span', { class: 'grow' }, h('span', { class: 't', text: j.title }), h('span', { class: 's', text: j.sub })),
      h('span', { class: 'state ' + (j.state === 'Paused' ? 'state-brass' : j.state === 'Active' || j.state === 'Waiting' ? 'state-ok' : 'state-quiet'), text: j.state }), acts));
  }
  card.append(rows);
  return card;
}

// ---------- settings ----------
let settingsEditing = null;

async function loadSettings() {
  try {
    // The profile and the notification list are extras: Settings opens without them, and does not wait on them in turn.
    const [st, c, me, notices, brief, rules] = await Promise.all([api('/api/settings'), api('/api/control'), api('/api/profile').catch(() => null), api('/api/notices').catch(() => null), api('/api/brief').catch(() => null), api('/api/rules').catch(() => null)]);
    S.settings = st; ctl = c; S.paused = c.paused; S.me = me; S.notices = notices; S.brief = brief; S.rules = rules;
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message); return; }
  renderSettings();
}

function profileNameCard(p) {
  const saved = p.has_key ? h('span', { class: 'pill info', text: 'key set via ' + (p.key_source || p.api_key_env || 'config') }) : h('span', { class: 'pill', text: 'no key' });
  const card = h('div', { class: 'card', 'data-profile': p.name });
  const head = h('div', { class: 'row' });
  head.append(h('span', { class: 'grow', text: p.name }), saved);
  if (p.active) head.append(h('span', { class: 'pill ok', text: 'IN USE' }));
  else if (p.default) head.append(h('span', { class: 'pill brass', text: 'DEFAULT' }));
  card.append(head);
  card.append(h('div', { class: 'field-note', text: [p.type, p.base_url, p.region, p.project, p.model && 'model ' + p.model].filter(Boolean).join(' · ') || 'No address or model set.' }));
  if (p.notes) card.append(h('div', { class: 'field-note', text: p.notes }));
  if (p.failing) card.append(h('div', { class: 'note', role: 'status', text: (p.failing_hard ? 'Not working: ' : 'Resting for a moment: ') + p.failing + (p.failing_hard ? '. Work moves on to the next model until you fix it.' : '. Work moves on to the next model meanwhile.') }));
  if (p.status) card.append(h('div', { class: 'field-note', text: p.available ? p.status : 'Unavailable: ' + p.status }));
  if (p.traits && p.traits.length) card.append(h('div', { class: 'field-note', text: 'Also: ' + p.traits.map((t) => t === 'vision' ? 'sees images' : 'reasons deeply').join(', ') }));
  const btns = h('div', { class: 'btn-row' });
  if (S.settings.active_profile && !p.active) {
    const use = h('button', { class: 'btn primary', type: 'button', text: 'Use', onclick: () => useProfile(p.name) });
    if (!p.available) use.disabled = true;
    btns.append(use);
  }
  if (S.settings.active_profile) {
    const test = h('button', { class: 'btn', type: 'button', text: 'Test', onclick: () => testProfile(p.name) });
    if (!p.available) test.disabled = true;
    btns.append(test);
  }
  if (p.has_key || !p.type || p.base_url) btns.append(h('button', { class: 'btn', type: 'button', text: 'Models', onclick: () => pickModel(p, card) }));
  btns.append(h('button', { class: 'btn', type: 'button', text: 'Edit', onclick: () => editProfile(p.name) }));
  btns.append(h('button', { class: 'btn danger', type: 'button', text: 'Delete', onclick: () => deleteProfile(p.name) }));
  card.append(btns);
  return card;
}

async function testProfile(name) {
  toast('Asking ' + name + ' to say ok…');
  const t0 = Date.now();
  try {
    const d = await api('/api/settings', { method: 'POST', body: { test_profile: name } });
    toast(name + ' answers (' + d.model + ', ' + ((Date.now() - t0) / 1000).toFixed(1) + 's): ' + d.reply);
  } catch (e) {
    if (e instanceof AuthError) return;
    toast('Test failed: ' + e.message);
    // A model the service does not know is the commonest failure, and the service can say which it does know.
    if (/model/i.test(e.message)) { const p = (S.settings.profiles || []).find((x) => x.name === name); const card = p && $(`[data-profile="${CSS.escape(name)}"]`); if (card) pickModel(p, card); }
    return;
  }
  loadSettings();
}

// Models asks the provider which models this profile's key can use, and lists them under the profile: tap one to
// use it. It is the answer to "the requested model was not found".
async function pickModel(p, card) {
  let box = card.querySelector('.models');
  if (!box) { box = h('div', { class: 'models' }); card.append(box); }
  box.replaceChildren(h('div', { class: 'field-note', text: 'Asking which models this key can use…' }));
  let d;
  try { d = await api('/api/settings', { method: 'POST', body: { list_models: p.name } }); }
  catch (e) { if (!(e instanceof AuthError)) box.replaceChildren(h('div', { class: 'note', text: 'Could not list the models: ' + e.message })); return; }
  const use = async (id) => {
    try { await api('/api/settings', { method: 'POST', body: { name: p.name, model: id } }); toast(p.name + ' now uses ' + id + '.'); }
    catch (e) { if (!(e instanceof AuthError)) toast(e.message); return; }
    loadSettings();
  };
  const note = !d.models.length ? 'The provider listed no models for this key.'
    : d.listed ? 'This key can use these. The profile uses ' + d.model + '.'
      : 'This key cannot use ' + d.model + ', which is why it is refused. Pick one it can use:';
  box.replaceChildren(h('div', { class: d.listed ? 'field-note' : 'note', text: note }),
    h('div', { class: 'presets' }, d.models.map((id) => h('button', { type: 'button', class: id === d.model ? 'on' : '', text: id, onclick: () => use(id) }))));
}

async function useProfile(name) {
  try {
    await api('/api/settings', { method: 'POST', body: { use_profile: name } });
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message); return; }
  toast('Now using ' + name + '. The conversation continues with the new model.');
  loadSettings();
  api('/api/state').then((d) => { S.model = d.model; renderChrome(); }).catch(() => {});
}

function strengthsRow(best, strengths) {
  const names = { code: 'Code', cheap: 'Cheap', fast: 'Fast', long: 'Long documents', writing: 'Writing' };
  const row = h('div', { class: 'checks' });
  for (const s of strengths || []) {
    const props = { type: 'checkbox', name: 'best-for', value: s };
    if ((best || []).includes(s)) props.checked = true;
    row.append(h('label', { class: 'check' }, h('input', props), ' ' + (names[s] || s)));
  }
  return h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Good at (Code and Cheap steer auto-routing; the agent reads all of them)' }), row);
}

// The account details the cloud types (azure, vertex, bedrock) need. Empty fields are left out of what is saved.
function cloudFields(p) {
  const f = (id, label, key, ph) => h('div', { class: 'field' }, h('label', { class: 'field-label', text: label, for: id }),
    h('input', { id, name: id, autocomplete: 'off', type: 'text', value: p[key] || '', placeholder: ph }));
  return [
    f('prof-region', 'Region (Bedrock, Vertex)', 'region', 'us-east-1, or us-central1 / global'),
    f('prof-project', 'Project (Vertex)', 'project', 'my-gcp-project'),
    f('prof-apiversion', 'API version (Azure)', 'api_version', '2024-10-21'),
  ];
}

function editProfile(name) {
  settingsEditing = name;
  const p = S.settings.profiles.find(x => x.name === name) || { name };
  const form = h('div', { class: 'card' },
    h('h2', null, 'Edit Profile'),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Profile name', for: 'prof-name' }), h('input', { id: 'prof-name', name: 'prof-name', autocomplete: 'off', type: 'text', value: p.name })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Type', for: 'prof-type' }), h('input', { id: 'prof-type', name: 'prof-type', autocomplete: 'off', type: 'text', value: p.type || 'openai' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Base URL', for: 'prof-baseurl' }), h('input', { id: 'prof-baseurl', name: 'prof-baseurl', autocomplete: 'off', type: 'text', value: p.base_url || '' })),
    ...cloudFields(p),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Model', for: 'prof-model' }), h('input', { id: 'prof-model', name: 'prof-model', autocomplete: 'off', type: 'text', value: p.model || '' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'API key env var', for: 'prof-apikeyenv' }), h('input', { id: 'prof-apikeyenv', name: 'prof-apikeyenv', autocomplete: 'off', type: 'text', value: p.api_key_env || '' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'API key', for: 'prof-apikey' }), h('input', { id: 'prof-apikey', name: 'prof-apikey', autocomplete: 'off', type: 'password', placeholder: 'leave blank to keep current' })),
    strengthsRow(p.best, S.settings.strengths),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'What it is for (the agent reads this when it picks a model for a task)', for: 'prof-notes' }), h('input', { id: 'prof-notes', name: 'prof-notes', autocomplete: 'off', type: 'text', maxlength: '200', value: p.notes || '', placeholder: 'e.g. my free one: fine for summaries and lookups' })),
    h('div', { class: 'field-note', text: 'The key is saved to config.json (mode 0600). Prefer api_key_env over pasting the key directly.' }),
    h('div', { class: 'btn-row' },
      h('button', { class: 'btn primary big', type: 'button', text: 'Save', onclick: saveProfile }),
      h('button', { class: 'btn big', type: 'button', text: 'Cancel', onclick: () => { settingsEditing = null; renderSettings(); } })));
  const editBody = $('#settings-pane');
  keepScroll(editBody, () => editBody.replaceChildren(form));
}

function presetBar() {
  const hint = h('div', { class: 'field-note', text: 'Pick a provider to fill in the address and model, or fill it by hand.' });
  const bar = h('div', { class: 'presets' });
  for (const pr of S.settings.presets || []) {
    bar.append(h('button', {
      type: 'button', text: pr.label, onclick: (e) => {
        $$('#settings-pane .presets button').forEach((b) => b.classList.toggle('on', b === e.currentTarget));
        const fill = (id, v) => { if (v) $('#' + id).value = v; };
        fill('prof-type', pr.type); fill('prof-baseurl', pr.base_url); fill('prof-region', pr.region); fill('prof-project', pr.project); fill('prof-apiversion', pr.api_version); fill('prof-model', pr.model); fill('prof-apikeyenv', pr.key_env);
        const name = $('#prof-name');
        if (!name.value.trim()) name.value = pr.label.toLowerCase().replace(/[^a-z0-9]+/g, '-');
        hint.textContent = pr.hint;
      }
    }));
  }
  return h('div', null, bar, hint);
}

function newProfileForm() {
  settingsEditing = 'new';
  const form = h('div', { class: 'card' },
    h('h2', null, 'Add AI Profile'),
    presetBar(),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Profile name', for: 'prof-name' }), h('input', { id: 'prof-name', name: 'prof-name', autocomplete: 'off', type: 'text', placeholder: 'e.g. openrouter' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Type', for: 'prof-type' }), h('input', { id: 'prof-type', name: 'prof-type', autocomplete: 'off', type: 'text', value: 'openai' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Base URL', for: 'prof-baseurl' }), h('input', { id: 'prof-baseurl', name: 'prof-baseurl', autocomplete: 'off', type: 'text', placeholder: 'https://api.openai.com/v1' })),
    ...cloudFields({}),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Model', for: 'prof-model' }), h('input', { id: 'prof-model', name: 'prof-model', autocomplete: 'off', type: 'text', placeholder: 'gpt-4o-mini' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'API key env var', for: 'prof-apikeyenv' }), h('input', { id: 'prof-apikeyenv', name: 'prof-apikeyenv', autocomplete: 'off', type: 'text', placeholder: 'OPENROUTER_API_KEY' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'API key', for: 'prof-apikey' }), h('input', { id: 'prof-apikey', name: 'prof-apikey', autocomplete: 'off', type: 'password', placeholder: 'sk-…' })),
    strengthsRow([], S.settings.strengths),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'What it is for (the agent reads this when it picks a model for a task)', for: 'prof-notes' }), h('input', { id: 'prof-notes', name: 'prof-notes', autocomplete: 'off', type: 'text', maxlength: '200', placeholder: 'e.g. my free one: fine for summaries and lookups' })),
    h('div', { class: 'field-note', text: 'Provider types: openai, anthropic, deepseek, muse, azure, vertex, bedrock or phone (the model on your Android phone, reached over its link). Keys are stored in config.json.' }),
    h('div', { class: 'btn-row' },
      h('button', { class: 'btn primary big', type: 'button', text: 'Add', onclick: saveProfile }),
      h('button', { class: 'btn big', type: 'button', text: 'Cancel', onclick: () => { settingsEditing = null; renderSettings(); } })));
  const newBody = $('#settings-pane');
  keepScroll(newBody, () => newBody.replaceChildren(form));
}

async function saveProfile() {
  const name = $('#prof-name').value.trim();
  const body = { // keys must match the Go struct tags: snake_case, not camelCase
    name,
    type: $('#prof-type').value.trim() || undefined,
    base_url: $('#prof-baseurl').value.trim() || undefined,
    region: $('#prof-region').value.trim() || undefined,
    project: $('#prof-project').value.trim() || undefined,
    api_version: $('#prof-apiversion').value.trim() || undefined,
    model: $('#prof-model').value.trim() || undefined,
    api_key_env: $('#prof-apikeyenv').value.trim() || undefined,
    api_key: $('#prof-apikey').value.trim() || undefined,
    best_for: $$('#settings-pane input[name="best-for"]:checked').map((el) => el.value),
    notes: $('#prof-notes') ? $('#prof-notes').value : undefined,
  };
  try {
    const d = await api('/api/settings', { method: 'POST', body });
    settingsEditing = null;
    if (d && d.warning) toast(d.warning);
    loadSettings();
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message); }
}

async function deleteProfile(name) {
  if (!confirm('Delete profile "' + name + '"? This cannot be undone.')) return;
  try {
    await api('/api/settings', { method: 'POST', body: { Name: name, _delete: true } });
    loadSettings();
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message); }
}

function emailCard() {
  const e = S.settings.email || {};
  const head = h('div', { class: 'row' });
  head.append(h('span', { class: 'grow', text: 'Email' }));
  head.append(e.available ? h('span', { class: 'pill ok', text: 'connected' }) : h('span', { class: 'pill', text: e.configured ? 'needs attention' : 'not connected' }));
  const card = h('div', { class: 'card' }, h('h2', null, 'Email'), head);
  if (e.status) card.append(h('div', { class: 'field-note', text: e.status + (e.password_source ? ' (key from ' + e.password_source + ')' : '') }));
  if (e.auth) card.append(h('div', { class: 'field-note', text: 'This mailbox signs in with ' + (e.auth === 'google' ? 'Google' : 'Microsoft') + ', not a password, so the password fields below are not used.' }));
  card.append(
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Address', for: 'mail-address' }), h('input', { id: 'mail-address', autocomplete: 'off', type: 'text', value: e.address || '' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Sign-in name, if not the address', for: 'mail-user' }), h('input', { id: 'mail-user', autocomplete: 'off', type: 'text', value: e.user || '' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Server (found automatically for common providers)', for: 'mail-server' }), h('input', { id: 'mail-server', autocomplete: 'off', type: 'text', value: e.server || '' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'App password', for: 'mail-password' }), h('input', { id: 'mail-password', autocomplete: 'off', type: 'password', placeholder: e.has_password ? 'leave blank to keep' : 'an app password, not your normal password' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Or a variable holding it', for: 'mail-passwordenv' }), h('input', { id: 'mail-passwordenv', autocomplete: 'off', type: 'text', placeholder: 'leave blank' })),
    h('div', { class: 'field-note', text: 'Clear everything to disconnect. Read-only: mail is never sent, deleted or marked.' }));
  const btns = h('div', { class: 'btn-row' });
  btns.append(h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: saveEmail }));
  if (e.configured) btns.append(h('button', { class: 'btn', type: 'button', text: 'Test', onclick: testEmail }));
  card.append(btns);
  return card;
}

async function saveEmail() {
  const val = (id) => $('#' + id).value.trim() || undefined;
  const body = { address: val('mail-address'), user: val('mail-user'), server: val('mail-server'), password: $('#mail-password').value || undefined, password_env: val('mail-passwordenv') };
  try {
    const d = await api('/api/settings', { method: 'POST', body: { email: body } });
    toast(d.restart_needed ? 'Saved. Restart the server to use the new mailbox.' : 'Mailbox saved.');
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message); return; }
  loadSettings();
}

async function testEmail() {
  toast('Checking the mailbox…');
  try {
    const d = await api('/api/settings', { method: 'POST', body: { test_email: true } });
    toast('The mailbox answers (' + d.folders + ' folders).');
  } catch (e) { if (!(e instanceof AuthError)) toast('Test failed: ' + e.message); }
}

function calendarsCard() {
  const list = S.settings.calendars || [];
  const card = h('div', { class: 'card' }, h('h2', null, 'Calendars'));
  if (!list.length) card.append(h('div', { class: 'empty', text: 'No calendars connected yet.' }));
  for (const c of list) {
    const head = h('div', { class: 'row' });
    head.append(h('span', { class: 'grow', text: c.name }));
    if (c.builtin) head.append(h('span', { class: 'pill info', text: 'built in' }));
    else if (c.source) head.append(h('span', { class: 'pill info', text: 'from ' + c.source }));
    else head.append(h('span', { class: 'pill', text: 'not set up' }));
    card.append(head);
    if (c.status) card.append(h('div', { class: 'field-note', text: c.status }));
    if (!c.builtin && c.source === 'settings') {
      const btns = h('div', { class: 'btn-row' });
      btns.append(h('button', { class: 'btn', type: 'button', text: 'Test', onclick: () => testCalendar(c.name) }));
      btns.append(h('button', { class: 'btn', type: 'button', text: 'Change address', onclick: () => editCalendar(c.name) }));
      btns.append(h('button', { class: 'btn danger', type: 'button', text: 'Remove', onclick: () => deleteCalendar(c.name) }));
      card.append(btns);
    } else if (!c.builtin && c.source === 'environment') {
      card.append(h('div', { class: 'field-note', text: 'Managed in the environment.' }));
    }
  }
  card.append(calendarForm());
  return card;
}

function calendarForm() {
  return h('div', null,
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Name', for: 'cal-name' }), h('input', { id: 'cal-name', autocomplete: 'off', type: 'text', placeholder: 'family' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Secret iCal address', for: 'cal-url' }), h('input', { id: 'cal-url', autocomplete: 'off', type: 'text', placeholder: 'https://…' })),
    h('div', { class: 'field' }, h('label', { class: 'check' }, h('input', { type: 'checkbox', id: 'cal-private' }), ' On this machine or a private network')),
    h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Add calendar', onclick: () => saveCalendar('add') })));
}

function editCalendar(name) {
  const form = h('div', { class: 'card' },
    h('h2', null, 'Change address'),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Name' }), h('input', { type: 'text', value: name, disabled: true })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Secret iCal address', for: 'cal-url' }), h('input', { id: 'cal-url', autocomplete: 'off', type: 'text', placeholder: 'https://…' })),
    h('div', { class: 'field' }, h('label', { class: 'check' }, h('input', { type: 'checkbox', id: 'cal-private' }), ' On this machine or a private network')),
    h('div', { class: 'btn-row' },
      h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: () => saveCalendar('edit', name) }),
      h('button', { class: 'btn', type: 'button', text: 'Cancel', onclick: renderSettings })));
  const body = $('#settings-pane');
  keepScroll(body, () => { body.replaceChildren(form); });
}

async function saveCalendar(op, name) {
  name = name || $('#cal-name').value.trim();
  const body = { op, name };
  if (op !== 'delete') {
    body.url = $('#cal-url').value.trim();
    body.allow_private = $('#cal-private').checked;
  }
  try {
    const d = await api('/api/settings', { method: 'POST', body: { calendar: body } });
    toast(d.restart_needed ? 'Saved. Restart the server to apply it.' : 'Calendar saved.');
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message); return; }
  loadSettings();
}

async function deleteCalendar(name) {
  if (!confirm('Remove the calendar ' + name + '?')) return;
  saveCalendar('delete', name);
}

async function testCalendar(name) {
  toast('Reading ' + name + '…');
  try {
    const d = await api('/api/settings', { method: 'POST', body: { test_calendar: name } });
    toast(name + ' answers (' + d.events + ' events today).');
  } catch (e) { if (!(e instanceof AuthError)) toast('Test failed: ' + e.message); }
}

function chatName(service) {
  return { telegram: 'Telegram', discord: 'Discord', slack: 'Slack', whatsapp: 'WhatsApp' }[service] || 'X';
}

async function testX() {
  toast('Checking the X sign-in…');
  try {
    const d = await api('/api/settings', { method: 'POST', body: { test_x: true } });
    toast(d.account);
  } catch (e) { if (!(e instanceof AuthError)) toast('Test failed: ' + e.message); }
}

function chatsCard() {
  const list = S.settings.chats || [];
  const card = h('div', { class: 'card' }, h('h2', null, 'Chat services'));
  for (const c of list) {
    const head = h('div', { class: 'row' });
    head.append(h('span', { class: 'grow', text: chatName(c.service) }));
    head.append(c.connected ? h('span', { class: 'pill ok', text: 'connected' + (c.source ? ' via ' + c.source : '') }) : h('span', { class: 'pill', text: 'not connected' }));
    card.append(head);
    if (c.service === 'x' && c.connected) {
      const btns = h('div', { class: 'btn-row' });
      btns.append(h('button', { class: 'btn', type: 'button', text: 'Test', onclick: testX }));
      card.append(btns);
    }
  }
  card.append(
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Service', for: 'chat-service' }), h('input', { id: 'chat-service', autocomplete: 'off', type: 'text', placeholder: 'telegram, discord or x' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Bot token', for: 'chat-token' }), h('input', { id: 'chat-token', autocomplete: 'off', type: 'password', placeholder: 'leave blank to disconnect' })),
    h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Or a variable holding it', for: 'chat-tokenenv' }), h('input', { id: 'chat-tokenenv', autocomplete: 'off', type: 'text', placeholder: 'leave blank' })),
    h('div', { class: 'field-note', text: 'Takes effect after a restart. Slack and WhatsApp need several secrets, so they are set with variables where Talaria runs (see the README).' }),
    h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: saveChatToken })));
  return card;
}

async function saveChatToken() {
  const val = (id) => $('#' + id).value.trim() || undefined;
  try {
    await api('/api/settings', { method: 'POST', body: { chat_token: { service: (val('chat-service') || '').toLowerCase(), token: $('#chat-token').value || undefined, token_env: val('chat-tokenenv') } } });
    toast('Saved. Restart the server to apply it.');
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message); return; }
  loadSettings();
}

// ---------- saved logins (the vault) ----------
// A list of the logins the agent may sign in with: each says its site, who it signs in as and where it works, with
// Edit and Remove. The form to add or change one opens on demand. Passwords are typed once and never shown again.
const VAULT = { form: null, q: '' }; // form: null, {} for a new login, or the login being edited
function siteOf(v) { return ((v.sites || [])[0] || v.name).replace(/^https?:\/\//, '').replace(/^www\./, ''); }
function siteTile(v) {
  const site = siteOf(v), tile = h('span', { class: 'site-tile', 'aria-hidden': 'true', text: (site.trim()[0] || '?').toUpperCase() });
  tile.style.background = 'hsl(' + (faceHash(site) % 24) * 15 + ',55%,92%)'; tile.style.color = 'hsl(' + (faceHash(site) % 24) * 15 + ',45%,32%)';
  return tile;
}
function vaultCard() {
  const card = h('div', { class: 'card vault-card' });
  const draw = () => card.replaceChildren(...vaultParts(draw));
  draw();
  return card;
}
function vaultParts(draw) {
  const list = S.settings.vault || [], status = S.settings.vault_status || '', none = !!S.settings.vault_none;
  const head = h('div', { class: 'vault-head' }, h('h2', null, 'Saved logins', list.length ? h('small', { text: String(list.length) }) : null));
  if (!none && !status && !VAULT.form) head.append(h('button', { class: 'btn primary small', type: 'button', text: '+ Add a login', onclick: () => { VAULT.form = {}; draw(); setTimeout(() => { const f = $('#vault-sites'); if (f) f.focus(); }, 0); } }));
  const out = [head, h('div', { class: 'field-note', text: 'Website logins the agent can sign in with. Passwords and keys are never shown again once saved: the agent types them straight into the page, only on the sites listed, and asks you each time.' })];
  if (none) {
    out.push(h('div', { class: 'vault-empty' },
      h('div', { class: 'vault-lock', 'aria-hidden': 'true' }, icon('lock')),
      h('b', { text: 'No vault yet' }),
      h('span', { class: 'muted', text: 'The vault keeps your logins encrypted on your server. Making it writes a key file, vault.key, beside your settings: keep a copy of it apart from your backups, since a backup without it cannot open the vault.' }),
      h('button', { class: 'btn primary', type: 'button', text: 'Make the vault', onclick: makeVault })));
    return out;
  }
  if (status) { out.push(h('div', { class: 'note', text: status })); return out; }
  if (VAULT.form) out.push(vaultForm(VAULT.form, draw));
  if (!list.length) {
    if (!VAULT.form) out.push(h('div', { class: 'vault-empty' }, h('b', { text: 'No logins saved' }), h('span', { class: 'muted', text: 'Add the sites you want the agent to sign in to: X, LinkedIn, your shop’s dashboard.' })));
    return out;
  }
  if (list.length > 5) {
    const q = h('input', { type: 'search', class: 'vault-search', placeholder: 'Find a login', 'aria-label': 'Find a login', value: VAULT.q });
    q.addEventListener('input', () => { VAULT.q = q.value; rows.replaceChildren(...vaultRows(list, draw)); });
    out.push(q);
  }
  const rows = h('div', { class: 'vault-list' }, vaultRows(list, draw));
  out.push(rows);
  return out;
}
function vaultRows(list, draw) {
  const q = VAULT.q.trim().toLowerCase();
  const shown = list.filter((v) => !q || [v.name, v.username || '', ...(v.sites || [])].join(' ').toLowerCase().includes(q))
    .sort((a, b) => siteOf(a).localeCompare(siteOf(b)) || a.name.localeCompare(b.name));
  if (!shown.length) return [h('div', { class: 'field-note', text: 'No login matches.' })];
  return shown.map((v) => h('div', { class: 'vault-row' + (VAULT.form && VAULT.form.name === v.name ? ' editing' : '') }, siteTile(v),
    h('span', { class: 'grow' },
      h('span', { class: 't' }, h('b', { text: siteOf(v) }), h('span', { class: 'muted', text: ' · ' + v.name })),
      h('span', { class: 's', text: v.kind === 'secret' ? 'API key or token' : v.username }),
      (v.sites || []).length > 1 ? h('span', { class: 'vault-sites' }, v.sites.map((x) => h('span', { class: 'chip', text: x }))) : null),
    h('span', { class: 'acts keep' },
      h('button', { class: 'btn small', type: 'button', text: 'Edit', onclick: () => { VAULT.form = v; draw(); } }),
      h('button', { class: 'btn small danger', type: 'button', text: 'Remove', onclick: () => deleteVaultCredential(v.name) }))));
}
function vaultForm(v, draw) {
  const editing = !!v.name, key = editing ? v.kind === 'secret' : !!v.key;
  const field = (id, label, input, note) => h('div', { class: 'field' }, h('label', { class: 'field-label', for: id, text: label }), input, note ? h('div', { class: 'field-note', text: note }) : null);
  const sites = h('input', { id: 'vault-sites', type: 'text', autocomplete: 'off', placeholder: 'x.com', value: editing ? (v.sites || []).join(', ') : '' });
  const user = h('input', { id: 'vault-user', type: 'text', autocomplete: 'off', placeholder: 'you@example.com', value: editing ? v.username || '' : '' });
  const pass = h('input', { id: 'vault-pass', type: 'password', autocomplete: 'new-password', placeholder: editing ? 'Leave blank to keep it' : key ? 'The key or token' : 'Its password' });
  const show = h('button', { class: 'btn small', type: 'button', text: 'Show', 'aria-label': 'Show the password' });
  show.addEventListener('click', () => { const hidden = pass.type === 'password'; pass.type = hidden ? 'text' : 'password'; show.textContent = hidden ? 'Hide' : 'Show'; });
  const label = h('input', { id: 'vault-name', type: 'text', autocomplete: 'off', maxlength: '40', placeholder: 'made from the site and username', value: editing ? v.name : '' });
  if (editing) label.disabled = true;
  const kinds = editing ? null : h('div', { class: 'seg inner vault-kind', role: 'radiogroup', 'aria-label': 'What it is' },
    ...[[false, 'Website login'], [true, 'API key or token']].map(([k, t]) => h('button', { type: 'button', role: 'radio', 'aria-checked': String(k === key), class: k === key ? 'on' : '', text: t, onclick: () => { VAULT.form = { key: k }; draw(); } })));
  const save = h('button', { class: 'btn primary', type: 'button', text: editing ? 'Save changes' : 'Save login' });
  save.addEventListener('click', async () => {
    const body = { op: editing ? 'edit' : 'add', name: editing ? v.name : label.value.trim(), username: key ? '' : user.value.trim(), password: pass.value, sites: sites.value.trim() };
    if (!body.sites) { toast('Say which site it is for, such as x.com.'); sites.focus(); return; }
    if (!key && !body.username) { toast('Give the username or email it signs in with.'); user.focus(); return; }
    if (!editing && !body.password) { toast(key ? 'Paste the key or token.' : 'Give its password.'); pass.focus(); return; }
    save.disabled = true;
    try {
      const d = await api('/api/settings', { method: 'POST', body: { vault_credential: body } });
      toast(editing ? 'Saved.' : 'Saved as “' + d.name + '”. It works at once.');
      VAULT.form = null; await loadSettings();
    } catch (e) { save.disabled = false; if (!(e instanceof AuthError)) toast(e.message); }
  });
  const form = h('form', { class: 'vault-form', autocomplete: 'off' },
    h('div', { class: 'vault-form-h' }, h('b', { text: editing ? 'Edit ' + v.name : 'Add a login' }), kinds),
    field('vault-sites', 'Website', sites, 'Where it may be used: x.com also covers its subdomains. Separate several with commas.'),
    key ? null : field('vault-user', 'Username or email', user),
    field('vault-pass', key ? 'Key or token' : 'Password', h('div', { class: 'pass-row' }, pass, show), editing ? null : 'Typed once: it is never shown again, to you or the agent.'),
    editing ? null : h('details', { class: 'vault-more' }, h('summary', null, 'Label'), field('vault-name', 'Label', label, 'A short name the agent asks for it by. Two logins on one site need different labels.')),
    h('div', { class: 'btn-row' }, save, h('button', { class: 'btn', type: 'button', text: 'Cancel', onclick: () => { VAULT.form = null; draw(); } })));
  form.addEventListener('submit', (e) => { e.preventDefault(); save.click(); });
  return form;
}
async function makeVault() {
  try {
    const d = await api('/api/settings', { method: 'POST', body: { vault_credential: { op: 'init' } } });
    toast(d.key_file ? 'The vault is made. Its key is in ' + d.key_file + ': keep a copy somewhere safe.' : 'The vault is made.');
    VAULT.form = {}; await loadSettings();
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message); }
}
async function deleteVaultCredential(name) {
  if (!confirm('Remove the saved login "' + name + '"? The agent can no longer sign in with it, and its password is gone.')) return;
  try {
    await api('/api/settings', { method: 'POST', body: { vault_credential: { op: 'delete', name } } });
    toast('Login removed.');
    if (VAULT.form && VAULT.form.name === name) VAULT.form = null;
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message); return; }
  loadSettings();
}

function uptime(sec) {
  const d = Math.floor(sec / 86400), hh = Math.floor((sec % 86400) / 3600), m = Math.floor((sec % 3600) / 60);
  return d ? `${d} d ${hh} h` : hh ? `${hh} h ${m} min` : `${m} min`;
}

const SETTINGS_PAGES = [
  { id: 'voice', title: 'Voice', icon: 'mic', sub: 'Turn voice notes into text, and read replies aloud.' },
  { id: 'setup', title: 'Setup', icon: 'check', sub: 'What Talaria needs, and what is ready.' },
  { id: 'you', title: 'You', icon: 'user', sub: 'Your name, the tone you like, and what it remembers.' },
  { id: 'models', title: 'AI models', icon: 'cpu', sub: 'Which models work for you, and when each is used.' },
  { id: 'permissions', title: 'Permissions', icon: 'lock', sub: 'When Talaria has to ask you first.' },
  { id: 'connections', title: 'Connections', icon: 'link', sub: 'Email, calendars and chat apps.' },
  { id: 'notifications', title: 'Notifications', icon: 'bell', sub: 'Hear from it when the app is closed.' },
  { id: 'about', title: 'About & account', icon: 'user', sub: 'Status, installing, and signing out.' },
];
function settingsSummary(id) {
  const s = S.settings || {}, c = ctl || {};
  switch (id) {
    case 'models': {
      const ps = s.profiles || [], cur = ps.find((p) => p.active) || ps.find((p) => p.default);
      return (cur && cur.model ? cur.model : S.model || 'Not set') + (ps.length > 1 ? ' · ' + ps.length + ' profiles' : '');
    }
    case 'permissions': return s.permissions === 'strict' ? 'Asks before anything risky' : 'Asks only to delete or post';
    case 'connections': {
      const on = [];
      if (s.email && s.email.available) on.push('Email');
      if ((s.calendars || []).some((x) => !x.builtin)) on.push('Calendars');
      for (const ch of s.chats || []) if (ch.connected) on.push(chatName(ch.service));
      if ((s.vault || []).length) on.push(s.vault.length + (s.vault.length === 1 ? ' login' : ' logins'));
      return on.length ? on.join(', ') : 'Nothing connected yet';
    }
    case 'notifications': return { on: 'On for this device', off: 'Off', denied: 'Blocked in the browser', unsupported: 'Not supported here', 'needs-install': 'Add the app to your Home Screen first' }[S.push] || '';
    case 'voice': return S.voice && S.voice.available ? 'On: ' + S.voice.model : 'Using the browser’s dictation';
    case 'setup': { const t = setupItems(); const open = t.filter((x) => !x.optional && x.state !== 'ready').length; return open ? open + ' to do' : 'Everything it needs is ready'; }
    case 'about': return 'Talaria ' + (c.version || S.version || '');
    case 'you': {
      const me = S.me || {}, n = ((me.user || {}).entries || []).length + ((me.memory || {}).entries || []).length;
      return [(me.profile || {}).name || 'No name set', n + (n === 1 ? ' note' : ' notes')].join(' · ');
    }
  }
  return '';
}

function paneModels(s) {
  const out = [], ps = s.profiles || [];
  const cur = ps.find((p) => p.active) || ps.find((p) => p.default);
  const usable = ps.filter((p) => p.available);
  out.push(h('div', { class: 'card' }, h('h2', null, 'How models are used'),
    h('div', { class: 'field-note', text: 'Main agent: ' + (cur ? cur.name + (cur.model ? ' (' + cur.model + ')' : '') : S.model || 'the default model') + '.' }),
    h('div', { class: 'field-note', text: usable.length > 1
      ? 'Each message can go to the profile that suits it: one marked Code for programming, one marked Cheap & fast for quick questions. Helpers can be given any profile too, so a cheap model does the lookups while a strong one does the thinking. The Agents screen shows which model each is using.'
      : 'Add a second profile and Talaria can use a cheap model for quick jobs and a strong one for hard ones, and hand lookups to helpers on a cheaper model.' })));
  const rc = routineCard(s); if (rc) out.push(rc);
  const fc = fallbackCard(s); if (fc) out.push(fc);
  const rtc = routingCard(s); if (rtc) out.push(rtc);
  out.push(usageCard());
  out.push(testQuestionsCard(s));
  for (const p of ps) out.push(profileNameCard(p));
  if (!ps.length) out.push(h('div', { class: 'card' }, h('h2', null, 'Profiles'), h('div', { class: 'empty', text: (S.model ? S.model + ' comes from the server settings. ' : '') + 'Add a profile to keep more than one model and switch between them.' })));
  out.push(h('button', { class: 'btn big', type: 'button', text: 'Add an AI profile', onclick: newProfileForm }));
  out.push(h('div', { class: 'field-note', text: s.has_default_key ? s.default_key_env + ' is set, so the default profile works without a config file.' : 'Set TALARIA_API_KEY in your server environment to use the default profile without a config file.' }));
  return out;
}

async function savePermissions(mode) {
  try {
    const d = await api('/api/settings', { method: 'POST', body: { permissions: mode } });
    toast(d.restart_needed ? 'Saved. It applies after Talaria restarts.' : 'Saved.');
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message); }
  loadSettings();
}
function panePermissions(s) {
  const opt = (id, title, text) => h('label', { class: 'opt' + (s.permissions === id ? ' on' : '') },
    h('input', { type: 'radio', name: 'perm', value: id, checked: s.permissions === id, onchange: () => savePermissions(id) }),
    h('span', { class: 'grow' }, h('b', { text: title }), h('span', { class: 's', text })));
  const out = [h('div', { class: 'card' }, h('h2', null, 'When Talaria asks you first'),
    opt('deletes_and_posts', 'Only to delete or to post', 'It runs commands, edits files, browses and sends you messages without asking. It asks before it deletes anything, and before it posts on social media.'),
    opt('strict', 'Before anything risky', 'It also asks before running commands, writing files, changing schedules, and sending anything out after it has read mail or the web.'))];
  if (s.permissions_env) out[0].append(h('div', { class: 'field-note', text: 'TALARIA_PERMISSIONS is set on the server, and it wins over this choice.' }));
  else if (s.permissions !== s.permissions_running) out[0].append(h('div', { class: 'field-note', text: 'Saved. It applies after Talaria restarts: it is still working the old way for now.' }));
  const rc = rulesCard(); if (rc) out.push(rc);
  out.push(h('div', { class: 'card' }, h('h2', null, 'What counts'),
    h('ul', { class: 'steps' },
      h('li', { text: 'Deleting: removing files or folders, git clean and force-pushes, dropping databases, deleting skills, schedules or goals.' }),
      h('li', { text: 'Posting: anything sent in public on X, Facebook, Instagram, LinkedIn, Reddit, TikTok, Bluesky and similar sites, by the X tool or by clicking and typing in the browser there.' })),
    h('div', { class: 'field-note', text: 'A command that deletes is recognised by what it says, so an unusual one can slip past. Turn on the stricter choice if you want a second pair of eyes on every command.' })));
  out.push(h('div', { class: 'card' }, h('h2', null, 'While it waits'),
    h('div', { class: 'field-note', text: 'The question is saved, the agent carries on with anything else, and you will find it under Agents and in your notifications. Answer whenever you like, even after a restart: the saved step is then done and the work picks up where it stopped. Unanswered questions lapse after a week.' })));
  out.push(downloadsCard(s));
  return out;
}

// Downloads live on the server until the retention runs out; the admin sets
// how long, from 1 to 168 hours (12 when unset).
async function saveFilesRetention(hours) {
  try {
    await api('/api/settings', { method: 'POST', body: { files_retention_hours: hours } });
    toast('Saved. Applies to new and kept files within the hour.');
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message); }
  loadSettings();
}
function downloadsCard(s) {
  const input = h('input', { id: 'files-retention', type: 'number', min: 1, max: 168, value: s.files_retention_hours || 12 });
  const save = async () => {
    const v = Math.floor(Number(input.value));
    if (!v || v < 1 || v > 168) { toast('Keep it between 1 and 168 hours.'); return; }
    await saveFilesRetention(v);
  };
  const quota = h('input', { id: 'files-quota', type: 'number', min: 10, max: 1024, value: s.files_max_total_mb || 100 });
  const saveQuota = async () => {
    const v = Math.floor(Number(quota.value));
    if (!v || v < 10 || v > 1024) { toast('Keep it between 10 and 1024 MB.'); return; }
    try {
      await api('/api/settings', { method: 'POST', body: { files_max_total_mb: v } });
      toast('Saved. Applies to the next file saved.');
    } catch (e) { if (!(e instanceof AuthError)) toast(e.message); }
    loadSettings();
  };
  return h('div', { class: 'card' }, h('h2', null, 'Downloads on this server'),
    h('div', { class: 'field-note', text: 'Uploaded PDFs and images, and PDFs the agent makes, are deleted automatically after this long. They are listed under Today.' }),
    h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'files-retention', text: 'Hours downloads are kept' }), input),
    h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'files-quota', text: 'MB kept in total (oldest evicted first)' }), quota),
    h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: save }),
      h('button', { class: 'btn', type: 'button', text: 'Save quota', onclick: saveQuota })));
}

function paneConnections(s) {
  const out = [];
  if ((s.chats || []).some((c) => c.service === 'telegram' && c.connected)) {
    out.push(h('div', { class: 'banner' }, icon('info'), h('span', { text: 'Telegram is connected. Ask for the result to be sent there ("research this and send me the summary on Telegram"), or use the Telegram button next to the message box.' })));
  }
  out.push(emailCard(), calendarsCard(), chatsCard(), vaultCard(), docsCard());
  return out;
}

function paneNotifications() { return [notifyCard(ctl || { push: {} }), ...noticeCards()]; }

function paneAbout() {
  const c = ctl || {};
  const rows = h('div', { class: 'rows' });
  for (const [k, v] of [['Version', c.version || S.version], ['Running for', c.uptimeSec != null ? uptime(c.uptimeSec) : ''], ['Model', c.model || S.model]]) {
    if (v) rows.append(h('div', { class: 'row' }, h('span', { class: 'grow', text: k }), h('span', { class: 'mono s', text: v })));
  }
  const out = [h('div', { class: 'card' }, h('h2', null, 'Status'), rows)];
  if ((c.links || []).length) {
    const lr = h('div', { class: 'rows' });
    for (const l of c.links) lr.append(h('div', { class: 'row' }, h('span', { class: 'link-dot' }), h('span', { class: 'grow' }, h('span', { class: 't', text: l.name }), h('span', { class: 's mono', text: l.detail })), h('span', { class: 'pill info', text: l.tag })));
    out.push(h('div', { class: 'card' }, h('h2', null, 'Connected'), lr));
  }
  const inst = installCard(); if (inst) out.push(inst);
  out.push(h('button', { class: 'btn big', type: 'button', text: 'Sign out', onclick: async () => { try { await api('/api/logout', { method: 'POST' }); } catch { /* signed out anyway */ } showLogin(); } }));
  return out;
}

const PANES = { voice: paneVoice, setup: paneSetup, you: paneYou, models: paneModels, permissions: panePermissions, connections: paneConnections, notifications: paneNotifications, about: paneAbout };
const wideScreen = () => window.matchMedia('(min-width: 900px)').matches;
window.matchMedia('(min-width: 900px)').addEventListener?.('change', () => { if (S.tab === 'settings') renderSettings(); });
$('#settings-back').addEventListener('click', () => { location.hash = '#settings'; });

async function renderSettings() {
  const s = S.settings; if (!s || S.tab !== 'settings') return;
  S.push = await pushState();
  if (S.tab !== 'settings') return;
  const wide = wideScreen();
  const sub = S.sub || (wide ? 'models' : '');
  const page = SETTINGS_PAGES.find((p) => p.id === sub);
  $('#settings-title').textContent = page && !wide ? page.title : 'Settings';
  $('#settings-sub').textContent = page && !wide ? page.sub : 'Models, permissions and connections.';
  $('#settings-back').hidden = !page || wide;
  const nav = h('nav', { class: 'set-nav', 'aria-label': 'Settings sections' }, SETTINGS_PAGES.map((p) => h('a', { class: 'set-item', href: '#settings/' + p.id, 'aria-current': p.id === sub ? 'page' : null },
    h('span', { class: 'set-icon' }, icon(p.icon)),
    h('span', { class: 'grow' }, h('span', { class: 't', text: p.title }), h('span', { class: 's', text: settingsSummary(p.id) })),
    icon('chev'))));
  const pane = h('div', { id: 'settings-pane', class: 'set-pane stack' }, page && wide ? h('h2', { class: 'pane-title', text: page.title }) : null, ...(page ? PANES[page.id](s) : []));
  const body = $('#settings-body');
  keepScroll(body, () => body.replaceChildren(h('div', { class: 'set-grid' + (page ? ' has-sub' : '') }, nav, pane)));
}

// ---------- notifications and installing ----------
function b64bytes(s) { s = s.replace(/-/g, '+').replace(/_/g, '/'); const bin = atob(s + '='.repeat((4 - (s.length % 4)) % 4)); return Uint8Array.from(bin, (c) => c.charCodeAt(0)); }
async function pushState() {
  if (!('serviceWorker' in navigator) || !('PushManager' in window) || !('Notification' in window)) return isIOS() && !standalone() ? 'needs-install' : 'unsupported';
  if (isIOS() && !standalone()) return 'needs-install';
  if (Notification.permission === 'denied') return 'denied';
  try { const reg = await navigator.serviceWorker.ready; return (await reg.pushManager.getSubscription()) ? 'on' : 'off'; } catch { return 'off'; }
}
async function enablePush() {
  if ((await Notification.requestPermission()) !== 'granted') { toast('Notifications were not allowed.'); return; }
  try {
    const { key } = await api('/api/push/key');
    const reg = await navigator.serviceWorker.ready;
    const sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: b64bytes(key) });
    await api('/api/push/subscribe', { method: 'POST', body: sub.toJSON() });
    toast('Notifications are on.');
  } catch (e) { if (!(e instanceof AuthError)) toast('Could not turn notifications on: ' + e.message); }
}
async function disablePush() {
  try {
    const reg = await navigator.serviceWorker.ready; const sub = await reg.pushManager.getSubscription();
    if (sub) { await api('/api/push/unsubscribe', { method: 'POST', body: { endpoint: sub.endpoint } }); await sub.unsubscribe(); }
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message); }
}
function notifyCard(c) {
  const st = S.push;
  const card = h('div', { class: 'card' }, h('h2', null, 'Notifications'));
  const done = () => renderSettings();
  if (!(c.push && c.push.available)) card.append(h('div', { class: 'note', text: 'Notifications are not set up on the server.' }));
  else if (st === 'on') card.append(h('div', { class: 'verdict ok' }, icon('check'), 'On for this device'), h('p', { class: 'field-note', text: 'I will notify you when something needs your OK, and when I have something to tell you while the app is closed.' }), h('p', null, h('button', { class: 'btn', type: 'button', text: 'Turn off', onclick: async () => { await disablePush(); done(); } })));
  else if (st === 'needs-install') card.append(h('div', { class: 'note', text: 'On iPhone, notifications work once Talaria is on your Home Screen:' }), h('ol', { class: 'steps' }, h('li', { text: 'Tap the Share button in Safari.' }), h('li', { text: 'Choose “Add to Home Screen”.' }), h('li', { text: 'Open Talaria from there, and come back to this screen.' })));
  else if (st === 'denied') card.append(h('div', { class: 'note', text: 'Notifications are blocked for this site. Allow them in your browser or phone settings, then come back.' }));
  else if (st === 'unsupported') card.append(h('div', { class: 'note', text: 'This browser cannot show notifications.' }));
  else card.append(h('div', { class: 'note', text: 'Get a notification when something needs your OK, even when the app is closed.' }), h('p', null, h('button', { class: 'btn primary big', type: 'button', text: 'Turn on notifications', onclick: async (e) => { e.target.disabled = true; await enablePush(); done(); } })));
  return card;
}
window.addEventListener('beforeinstallprompt', (e) => { e.preventDefault(); S.installEvent = e; renderInstall(); if (S.tab === 'settings') renderSettings(); });
window.addEventListener('appinstalled', () => { S.installEvent = null; renderInstall(); if (S.tab === 'settings') renderSettings(); });

// A banner at the top, so installing is never buried: a button where the browser allows it, and where it does not
// (Safari) the two taps that do it. It goes away once the app is installed or for as long as this page stays open.
let installDismissed = false;
function renderInstall() {
  const bar = $('#install');
  const ios = isIOS();
  const show = !standalone() && !installDismissed && (S.installEvent || ios);
  bar.hidden = !show;
  if (!show) return;
  $('#install-go').hidden = !S.installEvent;
  $('#install-hint').textContent = S.installEvent ? 'Add it to your home screen to open it like an app.' : 'Tap Share, then “Add to Home Screen”.';
}
$('#install-go').addEventListener('click', async () => {
  if (!S.installEvent) return;
  S.installEvent.prompt();
  try { await S.installEvent.userChoice; } catch { /* the browser closed it */ }
  S.installEvent = null; renderInstall(); if (S.tab === 'settings') renderSettings();
});
$('#install-close').addEventListener('click', () => { installDismissed = true; renderInstall(); });
function installCard() {
  if (standalone()) return null;
  const card = h('div', { class: 'card' }, h('h2', null, 'Install the App'),
    h('p', { class: 'note' }, 'On an Android phone you can also install Talaria itself: ',
      h('a', { href: '/talaria.apk', download: 'Talaria.apk', text: 'download the APK' }), '.'));
  if (S.installEvent) return (card.append(h('div', { class: 'note', text: 'Add Talaria to your home screen to open it like any app.' }), h('p', null, h('button', { class: 'btn primary big', type: 'button', text: 'Install', onclick: async () => { S.installEvent.prompt(); await S.installEvent.userChoice; S.installEvent = null; renderSettings(); } }))), card);
  if (isIOS()) return (card.append(h('ol', { class: 'steps' }, h('li', { text: 'Tap the Share button in Safari.' }), h('li', { text: 'Choose “Add to Home Screen”.' }), h('li', { text: 'Open Talaria from your Home Screen.' }))), card);
  // Chrome on Android offers installing from its own menu even when it has not offered a button yet.
  if (/android/i.test(navigator.userAgent)) return (card.append(h('div', { class: 'note', text: 'Your browser has not offered an Install button yet. You can still do it by hand:' }),
    h('ol', { class: 'steps' }, h('li', { text: 'Tap the ⋮ menu at the top right of Chrome.' }), h('li', { text: 'Choose “Install app” (or “Add to Home screen”).' }), h('li', { text: 'Open Talaria from your home screen.' })),
    h('div', { class: 'note', text: 'If you opened this link inside another app (Telegram, Gmail, Facebook), open it in Chrome first: that is where installing works.' })), card);
  return null;
}

// ---------- start ----------
async function start() {
  try { await loadState(); } catch (e) { if (e instanceof AuthError) return; $('#status-text').textContent = e.message; return; }
  $('#login').hidden = true; $('#app').hidden = false;
  connect(); route(); renderChrome(); flushOutbox();
  loadVoice();
}
function presence() { if (!document.hidden && S.connected) api('/api/presence', { method: 'POST', body: { visible: true } }).catch(() => {}); }
setInterval(presence, 20000);
document.addEventListener('visibilitychange', () => {
  if (document.hidden) return;
  presence(); flushOutbox();
  if (!S.es) { loadState().then(connect).catch(() => {}); }
  if (S.tab === 'today') loadToday(); if (S.tab === 'agents') loadAgentsPage();
});
window.addEventListener('online', () => { $('#offline').hidden = true; flushOutbox(); });
window.addEventListener('offline', () => { $('#offline').hidden = false; });
if (!navigator.onLine) $('#offline').hidden = false;
if ('serviceWorker' in navigator) navigator.serviceWorker.register('/sw.js').catch(() => {});
navigator.serviceWorker?.addEventListener('message', (e) => { if (e.data && e.data.go) { location.hash = e.data.go; } });
start();

// A suggestion may have arrived while the app was in the background: look again when it comes back.
document.addEventListener('visibilitychange', () => { if (!document.hidden && !$('#app').hidden) loadSuggestions(); });
