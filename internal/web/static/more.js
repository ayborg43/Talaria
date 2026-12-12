'use strict';
/* Talaria's web app, second part: the things you do with your own hands. The agent's computer (its browser,
   a terminal, its files), the document viewer, the cards that show mail, pages, plans and spending for what
   they are, the conversations sheet, and your own profile and notes.

   This file is loaded before app.js and only declares functions, so everything here that app.js calls exists
   by the time it runs; in turn it uses app.js's helpers (h, $, api, toast, S) only from inside functions, which
   run later. As there, everything from outside goes on the page as text, never as markup. */

// ---------- a full-screen panel over the app ----------
const PANEL = { onClose: null, timer: 0 };
function openPanel(title, sub) {
  closePanel();
  $('#panel-title').textContent = title;
  $('#panel-sub').textContent = sub || '';
  $('#panel-acts').replaceChildren();
  $('#panel-seg').replaceChildren(); $('#panel-seg').hidden = true;
  $('#panel-body').replaceChildren();
  $('#panel-body').className = 'panel-body';
  $('#panel').hidden = false;
  return $('#panel-body');
}
function closePanel() {
  if (PANEL.onClose) { try { PANEL.onClose(); } catch { /* closing anyway */ } }
  PANEL.onClose = null;
  clearTimeout(PANEL.timer);
  const p = document.getElementById('panel');
  if (p) p.hidden = true;
}
document.getElementById('panel-close').addEventListener('click', closePanel);
document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && !document.getElementById('panel').hidden && !e.target.closest('input,textarea')) closePanel(); });
document.getElementById('computer-btn').addEventListener('click', () => openComputer());
function segments(items, current, pick) {
  const seg = $('#panel-seg');
  seg.hidden = false;
  seg.replaceChildren(...items.map(([id, label]) => h('button', { type: 'button', role: 'tab', 'aria-selected': String(id === current), text: label, onclick: () => pick(id) })));
}
// replaceChildren with null or false in the list would write the word "null": leave those out.
const fill = (el, ...kids) => el.replaceChildren(...kids.flat().filter((k) => k != null && k !== false));
const failed = (e) => { if (!(e instanceof AuthError)) toast(e.message); };

// ---------- the agent's computer ----------
const COMPUTER = { seg: 'browser', path: '.', tab: '' };
function openComputer(seg) {
  if (seg) COMPUTER.seg = seg;
  openPanel('Computer', 'The agent’s browser, terminal and files');
  showComputer();
}
function showComputer() {
  if (PANEL.onClose) { PANEL.onClose(); PANEL.onClose = null; }
  clearTimeout(PANEL.timer);
  segments([['browser', 'Browser'], ['terminal', 'Terminal'], ['files', 'Files']], COMPUTER.seg, (id) => { COMPUTER.seg = id; showComputer(); });
  const body = $('#panel-body');
  body.replaceChildren(h('div', { class: 'skeleton' }));
  ({ browser: showBrowser, terminal: showTerminal, files: showFiles })[COMPUTER.seg](body);
}
function computerCard() {
  return h('div', { class: 'card' }, h('h2', null, 'The agent’s computer'),
    h('div', { class: 'field-note', text: 'Watch the page it has open and take over when a site needs you, run a command yourself, or look through its files.' }),
    h('div', { class: 'btn-row' },
      h('button', { class: 'btn', type: 'button', text: 'Browser', onclick: () => openComputer('browser') }),
      h('button', { class: 'btn', type: 'button', text: 'Terminal', onclick: () => openComputer('terminal') }),
      h('button', { class: 'btn', type: 'button', text: 'Files', onclick: () => openComputer('files') })));
}

// The browser: a live view of the tab the agent has open, shown only while this is on screen. The server sends a picture
// whenever the page changes and the browser draws it in a plain image; if that cannot be had, a picture is fetched about
// every second and a half instead. Pointing at the picture clicks the page. What is typed here goes to the page as it is
// typed, in a masked box for a password (which a password manager can fill), and nowhere else.
async function showBrowser(body) {
  let d;
  await loadRoutines();
  try { d = await api('/api/browser'); } catch (e) { failed(e); body.replaceChildren(h('div', { class: 'card empty', text: e.message })); return; }
  if (COMPUTER.seg !== 'browser' || $('#panel').hidden) return;
  const tabs = d.tabs || [];
  if (!tabs.length) {
    body.replaceChildren(h('div', { class: 'card' }, h('h2', null, 'No page is open'),
      h('div', { class: 'field-note', text: 'When the agent opens a page, it shows here as it sees it, and you can take control: sign in, pass a check, or finish something by hand. Ask it to open a site to begin.' }),
      h('div', { class: 'btn-row' }, h('button', { class: 'btn', type: 'button', text: 'Look again', onclick: showComputer }))));
    return;
  }
  if (COMPUTER.want) { const wanted = tabs.find((t) => hostOf(t.url) === COMPUTER.want); if (wanted) COMPUTER.tab = wanted.id; COMPUTER.want = ''; }
  if (!tabs.some((t) => t.id === COMPUTER.tab)) COMPUTER.tab = tabs[0].id;
  const W = d.width || 1280, H = d.height || 800;
  const addr = h('input', { type: 'text', class: 'addr', 'aria-label': 'Address', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false', enterkeyhint: 'go' });
  addr.value = (tabs.find((t) => t.id === COMPUTER.tab) || {}).url || '';
  const img = h('img', { class: 'shot', alt: 'The page the agent has open', draggable: 'false' });
  const stage = h('div', { class: 'stage', tabindex: '0', 'aria-label': 'Page. Click a field here, then type: on a keyboard, type directly; on a phone, use the box under the page.' }, img);
  // Signing in without aiming at a picture: a real form (so a password manager can fill it) whose values are
  // typed into the page's own username and password fields and then cleared here. Shown only on a page that
  // is asking for a password; the watcher below keeps that up to date as the page moves.
  const cur = tabs.find((t) => t.id === COMPUTER.tab) || {};
  // The boxes are whatever this page is asking for: only an email on the first page of a two-step sign-in, only a password on
  // the second, a code on a third, the page's own word for each. They are rebuilt when the page's questions change.
  let signKey = '', signInputs = [], signFields = [];
  const loginForm = h('form', { class: 'login-form', hidden: true });
  const words = (fs) => {
    const w = [...new Set(fs.map((f) => (f.kind === 'password' ? (f.new ? 'a new password' : 'your password') : f.kind === 'code' ? 'a code' : 'your username or email')))];
    return w.length > 1 ? w.slice(0, -1).join(', ') + ' and ' + w[w.length - 1] : w[0];
  };
  const drawSignIn = (fields) => {
    fields = fields || [];
    const key = JSON.stringify(fields);
    if (key === signKey) return;
    signKey = key; signFields = fields;
    if (!fields.length) { signInputs = []; loginForm.hidden = true; loginForm.replaceChildren(); return; }
    signInputs = fields.map((f, i) => h('input', {
      type: f.kind === 'password' ? 'password' : 'text', name: f.kind + i, 'aria-label': f.label, placeholder: f.label,
      autocomplete: f.kind === 'password' ? (f.new ? 'new-password' : 'current-password') : f.kind === 'code' ? 'one-time-code' : 'username',
      inputmode: f.kind === 'code' ? 'numeric' : null, autocapitalize: 'none', spellcheck: 'false', enterkeyhint: i === fields.length - 1 ? 'go' : 'next' }));
    loginForm.replaceChildren(h('div', { class: 'login-title', text: 'This page asks for ' + words(fields) }), ...signInputs,
      h('button', { class: 'btn primary', type: 'submit', text: fields.length === 1 ? 'Fill ' + fields[0].label.toLowerCase() : 'Fill these in' }),
      h('div', { class: 'field-note', text: 'These go into the page’s own fields and nowhere else: not to the agent, not saved here. Then tap the page’s own button (Next, Sign in) in the picture, or press Enter below.' }));
    loginForm.hidden = false;
  };
  drawSignIn(cur.signin || (cur.login ? [{ kind: 'password', label: 'Password' }] : []));
  const livePill = h('span', { class: 'pill ok live-pill', text: 'LIVE', hidden: '' });
  let alive = true, busy = false, last = '', live = false;
  // one picture, fetched now: the fallback when no live view can be had, and a refresh after a tap
  const shot = async () => {
    if (!alive || busy || document.hidden || live) return;
    busy = true;
    try {
      const r = await fetch('/api/browser/shot?id=' + encodeURIComponent(COMPUTER.tab), { credentials: 'same-origin' });
      if (r.status === 401) { showLogin(); return; }
      if (r.status === 404) { alive = false; showComputer(); return; } // the tab closed: show what is open now
      if (r.ok) {
        const url = URL.createObjectURL(await r.blob());
        if (last) URL.revokeObjectURL(last); // one picture is held at a time
        last = url; img.src = url;
        const at = r.headers.get('X-Page-URL');
        if (at && document.activeElement !== addr) addr.value = at;
      }
    } catch { /* offline: the next one will try again */ }
    busy = false;
  };
  const poll = () => { clearTimeout(PANEL.timer); if (!alive || live) return; PANEL.timer = setTimeout(async () => { await shot(); poll(); }, 1500); };
  // The live view is one WebSocket: pictures arrive when the page paints, and taps, drags, keys and typed text go back on
  // the same connection, in order, with no request for each. If a WebSocket cannot be had (a proxy that blocks it), the
  // older way is used: a stream of pictures, and a request per action.
  let ws = null, takenOver = false, wsBroken = false, shown = '', focusWanted = 0;
  const wsOpen = () => !!ws && ws.readyState === 1;
  const emit = (m) => { if (!wsOpen()) return false; ws.send(JSON.stringify(m)); return true; };
  const drawPicture = (blob) => {
    const u = URL.createObjectURL(blob), old = shown; shown = u; img.src = u;
    if (old) setTimeout(() => URL.revokeObjectURL(old), 1500);
  };
  const fromServer = (m) => {
    if (m.t === 'focus') {
      if (m.url && document.activeElement !== addr) addr.value = m.url;
      if (m.signin) drawSignIn(m.signin);
      if (Date.now() - focusWanted < 2500) { focusWanted = 0; setMode(m.kind || 'none'); } // a tap (or Tab) on a field opens the right box to type into
    } else if (m.t === 'taken') {
      takenOver = true; toast('This view was opened on another screen. Tap reload to bring it back here.');
    } else if (m.t === 'error') {
      wsBroken = true;
    }
  };
  const startStream = () => {
    live = true; livePill.hidden = true;
    img.src = '/api/browser/stream?id=' + encodeURIComponent(COMPUTER.tab) + '&t=' + Date.now();
  };
  const startLive = () => {
    if (!alive || document.hidden || takenOver) return;
    if (wsBroken || !('WebSocket' in window)) { startStream(); return; }
    let sock;
    try { sock = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/api/browser/live?id=' + encodeURIComponent(COMPUTER.tab)); }
    catch { wsBroken = true; startStream(); return; }
    ws = sock; sock.binaryType = 'blob';
    let got = false;
    sock.onmessage = (e) => {
      if (sock !== ws) return;
      if (typeof e.data === 'string') { try { fromServer(JSON.parse(e.data)); } catch { /* not for us */ } return; }
      if (!got) { got = true; live = true; livePill.hidden = false; }
      drawPicture(e.data);
    };
    sock.onclose = () => {
      if (sock !== ws) return;
      ws = null; livePill.hidden = true;
      if (!alive || document.hidden || takenOver) { live = false; return; }
      if (!got) { wsBroken = true; startStream(); poll(); return; } // it never worked here: use the older way
      live = false; setTimeout(() => { if (alive && !ws && !document.hidden && !takenOver) startLive(); }, 700); // it dropped: come back
    };
    sock.onerror = () => {};
  };
  const stopLive = () => {
    live = false; livePill.hidden = true;
    if (ws) { const w = ws; ws = null; try { w.close(); } catch { /* already gone */ } }
    img.removeAttribute('src');
  };
  img.addEventListener('load', () => { if (live && !wsOpen()) livePill.hidden = false; });
  img.addEventListener('error', () => { if (live && !wsOpen()) { live = false; livePill.hidden = true; shot(); poll(); } }); // no live view: fall back to pictures
  // the address and whether the tab is still there, now and then: a live view carries no headers
  const watch = async () => {
    if (!alive || document.hidden) return;
    try {
      const t = ((await api('/api/browser')).tabs || []).find((x) => x.id === COMPUTER.tab);
      if (!t) { alive = false; showComputer(); return; }
      if (t.url && document.activeElement !== addr) addr.value = t.url;
      drawSignIn(t.signin); // a page that starts (or stops) asking for something gets (or loses) the right boxes
    } catch { /* the next one will try again */ }
  };
  const watcher = setInterval(watch, 3000);
  const vis = () => { if (document.hidden) stopLive(); else if (alive) { startLive(); poll(); } };
  document.addEventListener('visibilitychange', vis);
  PANEL.onClose = () => { alive = false; stopLive(); clearInterval(watcher); document.removeEventListener('visibilitychange', vis); if (last) URL.revokeObjectURL(last); if (shown) URL.revokeObjectURL(shown); };

  const post = (a) => api('/api/browser/act', { method: 'POST', body: { id: COMPUTER.tab, ...a } }).catch((e) => { if (!(e instanceof AuthError)) failed(e); return null; });
  // Typing: what is in the box is sent to the page as it changes, as only the part that changed, in order. A password
  // manager filling the box in one go arrives as a replacement. Nothing typed here is kept.
  const typed = h('input', { type: 'text', class: 'typed', 'aria-label': 'Type into the page', placeholder: 'Type into the page…', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false', enterkeyhint: 'go' });
  let prev = '', chain = Promise.resolve(), timer = 0;
  const setMode = (kind) => {
    typed.value = ''; prev = '';
    typed.type = kind === 'password' ? 'password' : 'text';
    typed.setAttribute('autocomplete', kind === 'password' ? 'current-password' : kind === 'text' ? 'username' : 'off');
    typed.placeholder = kind === 'password' ? 'Password — tap here and type (manager can fill)' : kind === 'text' ? 'Tap here and type into the field you tapped' : 'Tap a field in the page, then type here…';
    modeBtn.textContent = kind === 'password' ? 'Show text' : 'Password';
    typed.classList.toggle('secret', kind === 'password');
    if (kind !== 'none') { try { typed.focus({ preventScroll: false }); typed.scrollIntoView({ block: 'nearest' }); } catch { /* a phone may want the box tapped */ } }
  };
  const modeBtn = h('button', { type: 'button', class: 'key', text: 'Password', title: 'Type a password into a masked box', onclick: () => setMode(typed.type === 'password' ? 'text' : 'password') });
  const flush = () => {
    const now = typed.value; if (now === prev) return;
    let i = 0; while (i < prev.length && i < now.length && prev[i] === now[i]) i++;
    const del = prev.length - i, add = now.slice(i); prev = now;
    if (wsOpen()) { // sent the moment it is typed, in order, on the open connection
      if (del === 0) emit({ t: 'text', text: add });
      else if (del <= 3 && !add) for (let k = 0; k < del; k++) emit({ t: 'key', key: 'Backspace' });
      else emit({ t: 'replace', text: now });
      return;
    }
    chain = chain.then(async () => {
      if (del === 0) await post({ kind: 'type', text: add });
      else if (del <= 3 && !add) for (let k = 0; k < del; k++) await post({ kind: 'key', key: 'Backspace' });
      else await post({ kind: 'replace', text: now });
      if (!live) shot();
    });
  };
  typed.addEventListener('input', (e) => { if (e.isComposing) return; if (wsOpen()) flush(); else { clearTimeout(timer); timer = setTimeout(flush, 60); } });
  typed.addEventListener('compositionend', () => flush());
  typed.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter') return;
    e.preventDefault(); clearTimeout(timer); flush();
    if (!emit({ t: 'key', key: 'Enter' })) chain = chain.then(async () => { await post({ kind: 'key', key: 'Enter' }); if (!live) shot(); });
  });
  // Nothing else may reach the page before what is still in the typing box: a tap on another field (or on
  // Sign in) used to be able to overtake the last letters, which then landed in the wrong field.
  const flushNow = async () => { clearTimeout(timer); flush(); await chain; };

  const act = async (a) => {
    if (wsOpen() && (a.kind === 'click' || a.kind === 'key' || a.kind === 'wheel')) { // one connection, in order: nothing to wait for
      flush();
      if (a.kind === 'click') { focusWanted = Date.now(); emit({ t: 'mouse', k: 'down', x: a.x, y: a.y, b: 'left', n: 1 }); emit({ t: 'mouse', k: 'up', x: a.x, y: a.y, b: 'left', n: 1 }); }
      else if (a.kind === 'key') { if (a.key === 'Tab') focusWanted = Date.now(); emit({ t: 'key', key: a.key, mod: a.shift ? 8 : 0 }); }
      else emit({ t: 'wheel', x: a.x, y: a.y, dy: a.dy });
      return;
    }
    await flushNow();
    const r = await post(a);
    if (r && r.url && document.activeElement !== addr) addr.value = r.url;
    if (r && (a.kind === 'click' || a.kind === 'key')) setMode(r.focus || 'none'); // a tap (or Tab) on a field opens the right box to type into
    if (!live) await shot();
  };
  loginForm.addEventListener('submit', async (e) => {
    e.preventDefault();
    const values = signInputs.map((inp, i) => ({ index: i, kind: signFields[i].kind, value: inp.value })).filter((v) => v.value);
    if (!values.length) { (signInputs[0] || {}).focus && signInputs[0].focus(); toast('Type what the page asks for first.'); return; }
    const btn = loginForm.querySelector('button[type=submit]'); if (btn) btn.disabled = true;
    const r = await post({ kind: 'login', fields: values });
    if (btn) btn.disabled = false;
    if (!r) return;
    signInputs.forEach((inp) => { inp.value = ''; }); // filled into the page; kept nowhere here
    toast('Filled in the page. Now tap its own button in the picture.');
    if (!live) await shot();
    stage.scrollIntoView({ block: 'nearest' });
  });
  // With a real keyboard, typing straight at the picture works too: click a field, then just type. Each key goes to the
  // page as it is pressed.
  const typedKeys = { Enter: 'Enter', Tab: 'Tab', Escape: 'Escape', Backspace: 'Backspace', Delete: 'Delete', ArrowUp: 'ArrowUp', ArrowDown: 'ArrowDown', ArrowLeft: 'ArrowLeft', ArrowRight: 'ArrowRight', Home: 'Home', End: 'End', PageUp: 'PageUp', PageDown: 'PageDown' };
  const sendText = (text) => { if (!emit({ t: 'text', text })) chain = chain.then(async () => { await post({ kind: 'type', text }); if (!live) shot(); }); };
  stage.addEventListener('keydown', (e) => {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (typedKeys[e.key]) { e.preventDefault(); act({ kind: 'key', key: typedKeys[e.key], shift: e.shiftKey }); }
    else if (e.key.length === 1) { e.preventDefault(); sendText(e.key); }
  });
  stage.addEventListener('paste', (e) => { const text = (e.clipboardData || {}).getData ? e.clipboardData.getData('text') : ''; if (text) { e.preventDefault(); sendText(text); } });
  const point = (e) => { const b = img.getBoundingClientRect(); return { x: Math.round(((e.clientX - b.left) / b.width) * W), y: Math.round(((e.clientY - b.top) / b.height) * H) }; };
  const scale = () => W / img.getBoundingClientRect().width; // a page pixel for each pixel of the picture on screen
  // What the pointer does on the picture. On the live connection it is the pointer itself: press, drag and release reach
  // the page as they happen, so a drag selects or moves things and a double click is a double click; a finger tap is a
  // click and a finger drag scrolls the page as it moves. Without it, a tap is one click and a swipe is one scroll.
  let drag = null, accScroll = null;
  const sendScroll = (x, y, dx, dy) => {
    if (accScroll) { accScroll.dx += dx; accScroll.dy += dy; accScroll.x = x; accScroll.y = y; return; }
    accScroll = { x, y, dx, dy };
    requestAnimationFrame(() => { const a = accScroll; accScroll = null; if (a && (a.dx || a.dy)) emit({ t: 'wheel', x: a.x, y: a.y, dx: Math.round(a.dx), dy: Math.round(a.dy) }); });
  };
  let swipe = null, ateClick = false, moveQueued = false, lastMove = null;
  img.addEventListener('contextmenu', (e) => { if (wsOpen()) e.preventDefault(); });
  img.addEventListener('pointerdown', (e) => {
    if (!wsOpen()) { swipe = { y: e.clientY, x: e.clientX }; return; }
    if (stage.classList.contains('zoomed') && e.pointerType !== 'mouse') return; // a finger on the enlarged picture moves the picture
    e.preventDefault();
    try { img.setPointerCapture(e.pointerId); stage.focus({ preventScroll: true }); } catch { /* not everywhere */ }
    const touch = e.pointerType !== 'mouse', p = point(e), b = e.button === 2 ? 'right' : e.button === 1 ? 'middle' : 'left';
    drag = { id: e.pointerId, touch, sx: e.clientX, sy: e.clientY, lx: e.clientX, ly: e.clientY, moved: false, p, b };
    if (!touch) { focusWanted = Date.now(); emit({ t: 'mouse', k: 'down', x: p.x, y: p.y, b, n: Math.max(1, Math.min(3, e.detail || 1)) }); }
  });
  img.addEventListener('pointermove', (e) => {
    if (!drag || e.pointerId !== drag.id || !wsOpen()) return;
    if (drag.touch) {
      if (!drag.moved && Math.hypot(e.clientX - drag.sx, e.clientY - drag.sy) < 10) return;
      drag.moved = true;
      const k = scale(), p = point(e);
      sendScroll(p.x, p.y, -(e.clientX - drag.lx) * k, -(e.clientY - drag.ly) * k); // the page follows the finger
      drag.lx = e.clientX; drag.ly = e.clientY;
    } else if (e.buttons) {
      lastMove = point(e);
      if (!moveQueued) { moveQueued = true; requestAnimationFrame(() => { moveQueued = false; if (lastMove) emit({ t: 'mouse', k: 'move', x: lastMove.x, y: lastMove.y, b: drag ? drag.b : 'left' }); }); }
    }
  });
  const release = (e) => {
    if (!drag || e.pointerId !== drag.id) return;
    const d = drag; drag = null;
    if (!wsOpen()) return;
    const p = point(e);
    if (!d.touch) { emit({ t: 'mouse', k: 'up', x: p.x, y: p.y, b: d.b, n: Math.max(1, Math.min(3, e.detail || 1)) }); return; }
    if (!d.moved) { focusWanted = Date.now(); emit({ t: 'mouse', k: 'down', x: d.p.x, y: d.p.y, b: 'left', n: 1 }); emit({ t: 'mouse', k: 'up', x: d.p.x, y: d.p.y, b: 'left', n: 1 }); }
  };
  img.addEventListener('pointerup', (e) => {
    if (wsOpen()) { release(e); return; }
    if (!swipe) return;
    const dy = e.clientY - swipe.y, at = point(e); swipe = null;
    if (Math.abs(dy) < 24) return; // a tap, not a swipe: the click below handles it
    ateClick = true; // the tap this swipe ends with must not also click what it lands on
    act({ kind: 'wheel', ...at, dy: dy < 0 ? 400 : -400 }); // swipe up scrolls the page down, as a finger expects
  });
  img.addEventListener('pointercancel', () => { drag = null; });
  img.addEventListener('click', (e) => { if (wsOpen()) return; if (ateClick) { ateClick = false; return; } try { stage.focus({ preventScroll: true }); } catch { /* not focusable everywhere */ } act({ kind: 'click', ...point(e) }); });
  let wheelAt = 0;
  img.addEventListener('wheel', (e) => {
    e.preventDefault();
    if (wsOpen()) { const p = point(e), k = e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? H : 1; sendScroll(p.x, p.y, e.deltaX * k, e.deltaY * k); return; }
    if (Date.now() - wheelAt < 250) return; // a wheel sends dozens of events: a few a second are enough
    wheelAt = Date.now();
    act({ kind: 'wheel', ...point(e), dy: Math.sign(e.deltaY) * 400 });
  }, { passive: false });
  const go = () => { if (addr.value.trim()) { addr.blur(); act({ kind: 'open', url: addr.value.trim() }); } };
  addr.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); go(); } });
  const key = (label, name) => h('button', { type: 'button', class: 'key', text: label, 'aria-label': name, onclick: () => act({ kind: 'key', key: name }) });
  const ikey = (name, label, fn) => h('button', { type: 'button', class: 'key', 'aria-label': label, title: label, onclick: fn }, icon(name));
  const picker = tabs.length > 1 ? h('div', { class: 'seg inner' }, tabs.map((t, i) => h('button', { type: 'button', 'aria-selected': String(t.id === COMPUTER.tab), text: 'Tab ' + (i + 1), onclick: () => { COMPUTER.tab = t.id; showComputer(); } }))) : null;
  // While the agent is using the tab itself and nobody has asked for the user, a tap can collide with what it is doing.
  const busyBar = working() && !pendingHandoffs().length
    ? h('div', { class: 'handoff-bar busy' }, h('span', { class: 'grow' }, h('b', { text: 'The agent is using this tab' }), h('span', { class: 's', text: 'Your taps work, but may collide with what it is doing.' })),
      h('button', { class: 'btn', type: 'button', text: 'Stop it', onclick: () => $('#stop').click() })) : null;
  body.className = 'panel-body browser';
  body.replaceChildren(...[handoffBar(), recordBar(), busyBar, picker,
    h('div', { class: 'toolbar' },
      ikey('back', 'Back a page', () => act({ kind: 'back' })),
      addr, livePill, h('button', { type: 'button', class: 'key go', text: 'Go', onclick: go })),
    loginForm,
    stage,
    h('div', { class: 'toolbar typing' }, typed, modeBtn),
    h('div', { class: 'toolbar keys' }, key('Enter', 'Enter'), key('Tab', 'Tab'), key('Esc', 'Escape'), ikey('del', 'Backspace', () => act({ kind: 'key', key: 'Backspace' })),
      ikey('up', 'Up arrow', () => act({ kind: 'key', key: 'ArrowUp' })), ikey('down', 'Down arrow', () => act({ kind: 'key', key: 'ArrowDown' })),
      ikey('refresh', 'Reload the view', () => { takenOver = false; if (live || ws) { stopLive(); startLive(); } else { startLive(); shot(); } }),
      ikey('zoom', 'Make the picture bigger or smaller', () => stage.classList.toggle('zoomed'))),
    h('div', { class: 'field-note', text: 'You are working the same tab the agent uses. For a sign-in, use the username and password boxes above. For anything else: tap a field in the picture, then type in the box under it (or just type, with a keyboard). Swipe the picture to scroll. It is told you took control, and reads the page again before it carries on. What you type here is not shown to it.' })].filter(Boolean));
  startLive(); poll();
}

// The terminal: one command at a time, thirty seconds each, on the agent's computer and never on the server.
function runBlock(rc) {
  const meta = rc.timed_out ? 'stopped after 30s' : 'exit ' + rc.exit + ' · ' + (rc.ms / 1000).toFixed(1) + 's';
  return h('div', { class: 'run' },
    h('div', { class: 'run-head' }, h('span', { class: 'prompt', text: '$' }), h('span', { class: 'grow cmd', text: rc.command }), h('span', { class: 'when ' + (rc.exit === 0 && !rc.timed_out ? 'state-ok' : 'state-bad'), text: meta })),
    rc.output ? h('pre', { class: 'out', text: rc.output }) : null);
}
async function showTerminal(body) {
  let d;
  try { d = await api('/api/computer'); } catch (e) { failed(e); body.replaceChildren(h('div', { class: 'card empty', text: e.message })); return; }
  if (COMPUTER.seg !== 'terminal' || $('#panel').hidden) return;
  if (!d.available) { body.replaceChildren(h('div', { class: 'card' }, h('h2', null, 'No terminal here'), h('div', { class: 'field-note', text: d.reason }))); return; }
  const log = h('div', { class: 'runs', role: 'log', 'aria-live': 'polite' }, (d.receipts || []).slice().reverse().map(runBlock));
  if (!log.children.length) log.append(h('div', { class: 'empty', text: 'Commands you run are listed here, with what they printed. The last 30 are kept.' }));
  const cmd = h('input', { type: 'text', class: 'typed mono', 'aria-label': 'Command', placeholder: 'ls -la', autocomplete: 'off', autocapitalize: 'none', autocorrect: 'off', spellcheck: 'false', enterkeyhint: 'send' });
  const btn = h('button', { type: 'submit', class: 'key go', text: 'Run' });
  const form = h('form', { class: 'toolbar' }, h('span', { class: 'prompt', text: '$' }), cmd, btn);
  form.addEventListener('submit', async (e) => {
    e.preventDefault();
    const text = cmd.value.trim();
    if (!text) return;
    btn.disabled = true; cmd.disabled = true;
    try {
      const rc = await api('/api/computer/run', { method: 'POST', body: { command: text } });
      if (log.querySelector('.empty')) log.replaceChildren();
      log.append(runBlock(rc)); cmd.value = '';
      log.scrollTop = log.scrollHeight;
    } catch (x) { failed(x); }
    btn.disabled = false; cmd.disabled = false; cmd.focus();
  });
  body.className = 'panel-body terminal';
  body.replaceChildren(h('div', { class: 'field-note', text: 'Runs in ' + d.where + '. Each command may take up to 30 seconds.' }), log, form);
  log.scrollTop = log.scrollHeight;
}

// Files: the folders of the agent's computer, a plain editor for text, and a way to move a PDF or picture
// between there and Documents.
const DOC_NAME = /\.(pdf|png|jpe?g|gif|webp)$/i;
const joinPath = (dir, name) => (dir === '.' || dir === '' ? name : dir.replace(/\/$/, '') + '/' + name);
const parentPath = (p) => { const i = p.replace(/\/$/, '').lastIndexOf('/'); return i < 0 ? '.' : i === 0 ? '/' : p.slice(0, i); };
async function showFiles(body) {
  let d;
  try { d = await api('/api/computer/files?path=' + encodeURIComponent(COMPUTER.path)); }
  catch (e) {
    if (e instanceof AuthError) return;
    if (COMPUTER.path !== '.') { toast(e.message); COMPUTER.path = '.'; return showFiles(body); }
    body.replaceChildren(h('div', { class: 'card' }, h('h2', null, 'No files here'), h('div', { class: 'field-note', text: e.message }))); return;
  }
  if (COMPUTER.seg !== 'files' || $('#panel').hidden) return;
  const here = d.path;
  const rows = h('div', { class: 'rows' });
  if (here !== '.' && here !== '/') rows.append(h('button', { class: 'row', type: 'button', onclick: () => { COMPUTER.path = parentPath(here); showComputer(); } }, h('span', { class: 'tag' }, icon('up')), h('span', { class: 'grow' }, h('span', { class: 't', text: 'Up a folder' }))));
  for (const e of d.entries || []) {
    const full = joinPath(here, e.name);
    const open = e.dir ? () => { COMPUTER.path = full; showComputer(); } : () => editFile(full);
    const row = h('div', { class: 'row' },
      h('button', { class: 'rowbtn', type: 'button', onclick: open }, h('span', { class: 'tag' + (e.dir ? ' goal' : ''), text: e.dir ? 'DIR' : (e.name.split('.').pop() || '').slice(0, 4).toUpperCase() || 'FILE' }), h('span', { class: 'grow' }, h('span', { class: 't', text: e.name }))));
    if (!e.dir && DOC_NAME.test(e.name)) row.append(h('button', { class: 'btn small', type: 'button', text: 'To Documents', onclick: () => keepFile(full) }));
    rows.append(row);
  }
  if (!(d.entries || []).length) rows.append(h('div', { class: 'empty', text: 'This folder is empty.' }));
  if (d.more) rows.append(h('div', { class: 'field-note', text: '+' + d.more + ' more not listed.' }));
  const name = h('input', { type: 'text', 'aria-label': 'Name for a new file or folder', placeholder: 'notes.txt', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false' });
  const make = async (dir) => {
    const n = name.value.trim();
    if (!n) { toast('Give it a name first.'); return; }
    if (!dir) { editFile(joinPath(here, n), true); return; }
    try { await api('/api/computer/file', { method: 'POST', body: { path: joinPath(here, n), dir: true } }); showComputer(); } catch (e) { failed(e); }
  };
  body.className = 'panel-body';
  body.replaceChildren(
    h('div', { class: 'card' }, h('h2', null, h('span', { class: 'mono path', text: here === '.' ? 'Working folder' : here })), rows),
    h('div', { class: 'card' }, h('h2', null, 'New here'), h('div', { class: 'field' }, name),
      h('div', { class: 'btn-row' }, h('button', { class: 'btn', type: 'button', text: 'New file', onclick: () => make(false) }), h('button', { class: 'btn', type: 'button', text: 'New folder', onclick: () => make(true) }),
        h('button', { class: 'btn', type: 'button', text: 'From Documents', onclick: () => putDocument(here) }))));
}
async function keepFile(path) {
  try {
    const f = await api('/api/computer/transfer', { method: 'POST', body: { keep: path } });
    toast('Copied to Documents: ' + f.name);
    openDoc(f.id, { name: f.name });
  } catch (e) { failed(e); }
}
async function putDocument(dir) {
  const body = $('#panel-body');
  let d;
  try { d = await api('/api/files'); } catch (e) { failed(e); return; }
  const rows = h('div', { class: 'rows' });
  for (const f of d.files || []) {
    rows.append(h('button', { class: 'row', type: 'button', onclick: async () => {
      try { const r = await api('/api/computer/transfer', { method: 'POST', body: { put: f.id, path: dir } }); toast('Copied to ' + r.path); } catch (e) { failed(e); }
      showComputer();
    } }, h('span', { class: 'grow' }, h('span', { class: 't', text: f.name }), h('span', { class: 's', text: fmtSize(f.size) }))));
  }
  if (!(d.files || []).length) rows.append(h('div', { class: 'empty', text: 'Nothing is kept in Documents right now.' }));
  body.replaceChildren(h('div', { class: 'card' }, h('h2', null, 'Copy a document here'), rows, h('div', { class: 'btn-row' }, h('button', { class: 'btn', type: 'button', text: 'Cancel', onclick: showComputer }))));
}
async function editFile(path, fresh) {
  const body = $('#panel-body');
  let text = '', cut = false;
  if (!fresh) {
    try { const d = await api('/api/computer/file?path=' + encodeURIComponent(path)); text = d.text; cut = d.truncated; }
    catch (e) { failed(e); return; }
  }
  const area = h('textarea', { class: 'editor mono', 'aria-label': 'Contents of ' + path, spellcheck: 'false', autocapitalize: 'none', autocorrect: 'off' });
  area.value = text;
  const save = h('button', { class: 'btn primary', type: 'button', text: 'Save' });
  save.disabled = cut;
  save.addEventListener('click', async () => {
    save.disabled = true;
    try { await api('/api/computer/file', { method: 'POST', body: { path, text: area.value } }); toast('Saved ' + path); } catch (e) { failed(e); }
    save.disabled = false;
  });
  body.className = 'panel-body editing';
  body.replaceChildren(h('div', { class: 'field-note mono', text: path + (cut ? ' — too long to edit here: only its start is shown, and saving is off so the rest is not lost.' : '') }), area,
    h('div', { class: 'btn-row' }, h('button', { class: 'btn', type: 'button', text: 'Back to files', onclick: showComputer }), save));
}

// ---------- documents ----------
// A kept PDF or picture opens inside the app, in the browser's own viewer: nothing is rendered on the server
// and no viewer is shipped with the page. A PDF form's fields can be filled here into a copy.
async function openDoc(id, f) {
  let meta = f;
  if (!meta || !meta.mime) {
    try { meta = ((await api('/api/files')).files || []).find((x) => x.id === id) || meta; } catch (e) { if (e instanceof AuthError) return; }
  }
  if (!meta || !meta.mime) { toast('That file is no longer kept: it may have expired.'); return; }
  const src = '/api/files/' + id, isPDF = meta.mime === 'application/pdf', isPage = meta.mime === 'text/html';
  const body = openPanel(meta.name || 'Document', (isPDF ? 'PDF' : isPage ? 'Page' : 'Image') + (meta.size ? ' · ' + fmtSize(meta.size) : ''));
  body.className = 'panel-body doc';
  let page = 1, zoom = 100;
  const view = h('div', { class: 'docview' });
  const draw = () => {
    // A page the agent made is shown with every script, form and popup switched off. allow-same-origin is only so
    // the browser will frame it at all: the server's own policy (sandbox, no script, no network) still gives the
    // page an origin of its own, and with no script allowed there is nothing that could use the app's.
    if (isPage) view.replaceChildren(h('iframe', { class: 'docframe', title: meta.name || 'Page', sandbox: 'allow-same-origin', referrerpolicy: 'no-referrer', src: src + '?inline=1' }));
    else if (isPDF) view.replaceChildren(h('iframe', { class: 'docframe', title: meta.name || 'Document', src: src + '?inline=1#page=' + page + '&zoom=' + zoom }));
    else { const im = h('img', { class: 'docimg', alt: meta.name || 'Image', src: src + '?inline=1' }); im.style.width = zoom + '%'; view.replaceChildren(im); }
    label.textContent = isPage ? '' : (isPDF ? 'Page ' + page + ' · ' : '') + zoom + '%';
  };
  const label = h('span', { class: 'doclabel mono' });
  const btn = (name, label, fn) => h('button', { type: 'button', class: 'key', 'aria-label': label, title: label, onclick: () => { fn(); draw(); } }, icon(name));
  const bar = h('div', { class: 'toolbar' },
    isPDF ? btn('left', 'Previous page', () => { page = Math.max(1, page - 1); }) : null,
    isPDF ? btn('right', 'Next page', () => { page++; }) : null,
    isPage ? null : btn('minus', 'Zoom out', () => { zoom = Math.max(25, zoom - 25); }), isPage ? null : btn('plus', 'Zoom in', () => { zoom = Math.min(400, zoom + 25); }), label, h('span', { class: 'grow' }),
    h('a', { class: 'key go', href: src + '?inline=1', target: '_blank', rel: 'noopener', text: 'Open' }),
    h('a', { class: 'key go', href: src, download: '', text: 'Save' }));
  if (navigator.share && window.File) {
    bar.append(h('button', { type: 'button', class: 'key go', text: 'Share', onclick: async () => {
      try {
        const blob = await (await fetch(src, { credentials: 'same-origin' })).blob();
        await navigator.share({ files: [new File([blob], meta.name || 'document', { type: meta.mime })], title: meta.name });
      } catch { /* the share sheet was closed, or this file cannot be shared from here */ }
    } }));
  }
  const form = h('div');
  body.replaceChildren(bar, view, form);
  draw();
  if (!isPDF) return;
  let d;
  try { d = await api(src + '/form'); } catch { return; }
  const fields = (d.fields || []).filter((x) => x.Name);
  if (!fields.length) return;
  const inputs = fields.map((fl) => {
    const box = fl.Type === 'checkbox';
    const input = h('input', box ? { type: 'checkbox' } : { type: fl.Type === 'date' ? 'date' : 'text', autocomplete: 'off' });
    if (box) input.checked = /^(true|yes|on|1)$/i.test(fl.Value || ''); else input.value = fl.Value || '';
    return { fl, input, was: box ? String(input.checked) : input.value, box };
  });
  const save = h('button', { class: 'btn primary', type: 'button', text: 'Save a filled copy' });
  save.addEventListener('click', async () => {
    const values = {};
    for (const it of inputs) { const v = it.box ? String(it.input.checked) : it.input.value; if (v !== it.was) values[it.fl.Name] = v; }
    if (!Object.keys(values).length) { toast('Nothing was changed.'); return; }
    save.disabled = true;
    try { const n = await api(src + '/form', { method: 'POST', body: { values } }); toast('Kept as ' + n.name + '. The original is untouched.'); openDoc(n.id, { name: n.name }); }
    catch (e) { failed(e); save.disabled = false; }
  });
  form.replaceChildren(h('div', { class: 'card' }, h('h2', null, 'Fill in the form', h('small', { text: fields.length + (fields.length === 1 ? ' field' : ' fields') })),
    inputs.map((it) => it.box ? h('label', { class: 'check formcheck' }, it.input, ' ' + it.fl.Name) : h('div', { class: 'field' }, h('span', { class: 'field-label', text: it.fl.Name }), it.input)),
    h('div', { class: 'btn-row' }, save)));
}

// ---------- results shown as what they are ----------
// A tool that knows what its result is says so in a typed record beside the text (m.artifact: a kind and its
// fields), and the card is drawn from that. A result with no record (an older conversation, a tool that gives
// none) is read out of the text instead, by the readers at the end of this section, into the same shape.
function docCard(d) {
  return h('div', { class: 'rich doc' }, h('span', { class: 'tag', text: /image/.test(d.mime || '') ? 'IMG' : d.mime === 'text/html' ? 'PAGE' : 'PDF' }),
    h('span', { class: 'grow' }, h('span', { class: 't', text: d.name || 'Document' }), h('span', { class: 's', text: d.size ? fmtSize(d.size) : 'Kept in Documents' })),
    h('button', { class: 'btn small', type: 'button', text: 'View', onclick: () => openDoc(d.id) }),
    h('a', { class: 'btn small', href: '/api/files/' + d.id, download: '', text: 'Save' }));
}
function mailTriageCard(d) {
  const needs = d.needs || [], wait = d.wait || [];
  if (!needs.length && !wait.length) return null;
  const rows = (items, tint, actions) => {
    const box = h('div', { class: 'rich rows' });
    items.slice(0, 10).forEach((r, i) => {
      const from = r.from || '(unknown)', name = from.replace(/\s*<.*>$/, '') || from;
      const av = h('span', { class: 'avatar', text: (name.trim()[0] || '?').toUpperCase() });
      av.style.background = TINTS[(i + tint) % 4][0]; av.style.color = TINTS[(i + tint) % 4][1];
      box.append(h('div', { class: 'row convo' },
        h('button', { class: 'rowbtn', type: 'button', onclick: () => sendText('Read message ' + r.id + ' and tell me what it says.') }, av,
          h('span', { class: 'grow' }, h('span', { class: 't', text: name + ' · ' + (r.subject || '(no subject)') }), h('span', { class: 's', text: r.why || '' })),
          r.unread ? h('span', { class: 'pill info', text: 'NEW' }) : null),
        actions ? h('span', { class: 'acts' },
          h('button', { class: 'btn small primary', type: 'button', text: 'Start', title: 'Have it deal with this', onclick: () => sendText('Handle message ' + r.id + ': read it, work out what it needs from me, and do what you can (draft a reply, add to my calendar). Ask me before anything is sent.') }),
          h('button', { class: 'btn small', type: 'button', text: 'Reply', onclick: () => sendText('Draft a reply to message ' + r.id + ' and save it in my Drafts. Do not send it.') })) : null));
    });
    if (items.length > 10) box.append(h('div', { class: 'field-note', text: '+' + (items.length - 10) + ' more.' }));
    return box;
  };
  const card = h('div', { class: 'rich triage' });
  card.append(h('div', { class: 'triage-h' }, h('b', { text: 'Needs you' }), h('span', { class: 'pill ' + (needs.length ? 'brass' : 'ok'), text: String(needs.length) })));
  card.append(needs.length ? rows(needs, 0, true) : h('div', { class: 'field-note', text: 'Nothing needs you.' }));
  if (wait.length) {
    const more = h('details', { class: 'triage-wait' }, h('summary', null, 'Can wait ', h('span', { class: 'pill', text: String(wait.length) })), rows(wait, 2, false));
    card.append(more);
  }
  return card;
}
function mailListCard(d) {
  const items = d.items || [];
  if (!items.length) return null;
  const box = h('div', { class: 'rich rows' });
  items.slice(0, 8).forEach((r, i) => {
    const from = r.from || '(unknown)', name = from.replace(/\s*<.*>$/, '') || from;
    const av = h('span', { class: 'avatar', text: (name.trim()[0] || '?').toUpperCase() });
    av.style.background = TINTS[i % 4][0]; av.style.color = TINTS[i % 4][1];
    box.append(h('button', { class: 'row', type: 'button', onclick: () => sendText('Read message ' + r.id + ' and tell me what it says.') }, av,
      h('span', { class: 'grow' }, h('span', { class: 't', text: name }), h('span', { class: 's', text: r.subject || '(no subject)' })),
      h('span', { class: 'when' + (r.unread ? ' state-info' : ''), text: r.when || '' })));
  });
  if (items.length > 8) box.append(h('div', { class: 'field-note', text: '+' + (items.length - 8) + ' more in the full result.' }));
  return box;
}
function mailCard(d) {
  if (!d.from && !d.subject) return null;
  const from = d.from || '(unknown)', name = from.replace(/\s*<.*>$/, '') || from;
  const card = h('div', { class: 'rich mail' }, h('div', { class: 'row' },
    h('span', { class: 'avatar tint', text: (name.trim()[0] || '?').toUpperCase() }),
    h('span', { class: 'grow' }, h('span', { class: 't', text: d.subject || '(no subject)' }), h('span', { class: 's', text: from }))),
  d.excerpt ? h('div', { class: 'mailbody', text: d.excerpt }) : null,
  (d.attachments || []).length ? h('div', { class: 'field-note', text: 'Attached: ' + d.attachments.join(', ') }) : null);
  if (d.id) card.append(h('div', { class: 'btn-row' },
    h('button', { class: 'btn small', type: 'button', text: 'Draft a reply', onclick: () => sendText('Draft a reply to message ' + d.id + ' and show it to me before anything is sent.') }),
    h('button', { class: 'btn small', type: 'button', text: 'Whole thread', onclick: () => sendText('Show me the whole conversation of message ' + d.id + '.') })));
  return card;
}
function pageCard(d) {
  if (!d.url) return null;
  let host = d.url;
  try { host = new URL(d.url).host || d.url; } catch { /* keep what was given */ }
  return h('div', { class: 'rich page' }, h('span', { class: 'tag', text: 'WEB' }),
    h('span', { class: 'grow' }, h('span', { class: 't', text: d.title || host }), h('span', { class: 's mono', text: d.url })),
    h('button', { class: 'btn small', type: 'button', text: 'Take control', onclick: () => openComputer('browser') }));
}
function planCard(d) {
  if (!d.title) return null;
  const steps = d.steps || [], done = steps.filter((s) => s.done).length, status = d.status || 'open';
  const card = h('div', { class: 'rich plan' }, h('div', { class: 'row' }, h('span', { class: 'tag goal', text: 'GOAL' }),
    h('span', { class: 'grow' }, h('span', { class: 't', text: d.title }), h('span', { class: 's', text: steps.length ? done + ' of ' + steps.length + ' steps done' : status })),
    h('span', { class: 'pill ' + (status === 'open' ? 'ok' : 'brass'), text: status.toUpperCase() })));
  if (steps.length) {
    const bar = h('i'); bar.style.width = Math.round((done / steps.length) * 100) + '%';
    card.append(h('div', { class: 'progress' }, bar), h('ul', { class: 'plansteps' }, steps.map((s) => h('li', { class: s.done ? 'done' : '' }, h('span', { class: 'box', 'aria-hidden': 'true' }, s.done ? icon('check') : null), s.text))));
  }
  if (d.next) card.append(h('div', { class: 'field-note', text: 'Next: ' + d.next }));
  return card;
}
function spendingCard(d) {
  if (d.spending == null) return null;
  const cats = d.categories || [];
  const amount = (n) => Number(n).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 });
  const stat = (label, value, cls) => h('div', { class: 'stat' }, h('span', { text: label }), h('b', { class: cls || '', text: amount(value) }));
  const card = h('div', { class: 'rich spend' },
    h('div', { class: 'row' }, h('span', { class: 'tag time', text: '$' }), h('span', { class: 'grow' }, h('span', { class: 't', text: 'Spending summary' }), h('span', { class: 's', text: d.count + ' transactions · ' + d.from + ' to ' + d.to }))),
    h('div', { class: 'stats' }, stat('Spent', d.spending), stat('Income', d.income), stat('Saved', d.saved, Number(d.saved) >= 0 ? 'state-ok' : 'state-bad')));
  const max = Math.max(1, ...cats.map((c) => Number(c.amount) || 0));
  for (const c of cats.slice(0, 8)) {
    const fill = h('i'); fill.style.width = Math.max(2, Math.round(((Number(c.amount) || 0) / max) * 100)) + '%';
    card.append(h('div', { class: 'cat' }, h('span', { class: 'catname', text: c.name }), h('div', { class: 'progress' }, fill), h('span', { class: 'mono catamt', text: amount(c.amount) })));
  }
  const goal = h('input', { type: 'number', min: '1', step: '1', inputmode: 'decimal', 'aria-label': 'Amount to save each month', placeholder: 'Save each month' });
  card.append(h('div', { class: 'toolbar' }, goal, h('button', { class: 'key go', type: 'button', text: 'Set a savings goal', onclick: () => {
    const v = Number(goal.value);
    if (!(v > 0)) { toast('Say how much to save each month.'); return; }
    sendText('Set up a goal to save ' + v + ' a month, using the spending summary above: say which categories to cut and by how much, and check in on it.');
  } })));
  return card;
}
const CARDS = { mail_triage: mailTriageCard, mail_list: mailListCard, mail: mailCard, page: pageCard, plan: planCard, spending: spendingCard, document: (d) => (d.id ? docCard(d) : null) };

// The readers: the same records, taken from a result's text when no record came with it.
function readArtifact(tool, text) {
  let m;
  if (tool === 'email_list') {
    const items = [];
    for (const line of text.split('\n')) {
      if ((m = /^id (\d+) ([* ]) (.+?) {2}From: (.*?) {2}Subject: (.*)$/.exec(line))) items.push({ id: m[1], unread: m[2] === '*', when: m[3], from: m[4], subject: m[5] });
    }
    return { kind: 'mail_list', items };
  }
  if (tool === 'email_read') {
    const from = /^From: (.*)$/m.exec(text), subject = /^Subject: (.*)$/m.exec(text), id = /^Message (\d+)$/m.exec(text);
    const start = text.indexOf('---\n'), end = text.indexOf('\n--- end of message ---');
    let excerpt = start >= 0 && end > start ? text.slice(start + 4, end).trim() : '';
    if (excerpt.length > 420) excerpt = excerpt.slice(0, 420) + '…';
    return { kind: 'mail', id: id && id[1], from: from && from[1], subject: subject && subject[1], excerpt };
  }
  if (/^browser_(open|snapshot|click|type|press|select|scroll|back|wait)$/.test(tool)) {
    const title = /^Page: (.*)$/m.exec(text), url = /^URL: (.*)$/m.exec(text);
    return { kind: 'page', title: title && title[1], url: url && url[1] };
  }
  if (/^goal_(create|get|update)$/.test(tool)) {
    if (!(m = /^(?:updated\.\n)?Goal (\S+): (.*) \[(\w+)\]$/m.exec(text))) return null;
    const next = /^Next: (.*)$/m.exec(text);
    return { kind: 'plan', id: m[1], title: m[2], status: m[3], next: next && next[1], steps: [...text.matchAll(/^ {2}\d+\. \[([ x])\] (.*)$/gm)].map((x) => ({ done: x[1] === 'x', text: x[2] })) };
  }
  if (tool === 'finance_import') {
    if (!(m = /^Imported (\d+) transactions \((.*?) to (.*?)\)\.\nSpending ([\d.]+), income ([\d.]+), saved (-?[\d.]+)\./.exec(text))) return null;
    const categories = [...text.slice(m[0].length).matchAll(/([^.\d][^.]*?) (\d+\.\d\d)\.(?: |$)/g)].map((x) => ({ name: x[1].trim(), amount: Number(x[2]) })).filter((c) => !/^\+\d+ more/.test(c.name));
    return { kind: 'spending', count: m[1], from: m[2], to: m[3], spending: m[4], income: m[5], saved: m[6], categories };
  }
  if (/^(files_make_pdf|pdf_form_fill|email_attachment)$/.test(tool)) {
    if (!(m = /\/api\/files\/([0-9a-fA-F]+)/.exec(text) || /kept the copy as file ([0-9a-fA-F]+)/.exec(text) || /\bfile ([0-9a-f]{8,64})\b/.exec(text))) return null;
    return { kind: 'document', id: m[1], name: tool === 'pdf_form_fill' ? 'Filled form' : tool === 'email_attachment' ? 'Attachment' : 'Document' };
  }
  return null;
}
function richResult(t) {
  try {
    const d = t.artifact && t.artifact.kind ? t.artifact : readArtifact(t.tool, t.result || '');
    const draw = d && CARDS[d.kind];
    return draw ? draw(d) : null;
  } catch { return null; } // a record that does not fit is shown as text, as before
}

// ---------- conversations ----------
function conversationsCard(chats, archived) {
  const rows = h('div', { class: 'rows' });
  const reload = () => openSheet();
  const change = async (body, done) => {
    try { await api('/api/chats', { method: 'POST', body }); if (done) toast(done); } catch (e) { failed(e); }
    reload();
  };
  if (!archived) {
    rows.append(h('div', { class: 'btn-row sheet-new' },
      h('button', { class: 'btn', type: 'button', text: '+ New chat', onclick: newConversation }),
      h('button', { class: 'btn', type: 'button', text: '+ Side chat', title: 'A blank conversation beside this one, for a tangent', onclick: sideConversation }),
      h('button', { class: 'btn', type: 'button', text: '+ Channel', title: 'A conversation kept for one piece of work', onclick: channelForm })));
  }
  const ordered = chats.slice().sort((a, b) => (b.main ? 1 : 0) - (a.main ? 1 : 0)); // the main one first; the rest stay newest first
  for (const c of ordered) {
    const sub = [c.main ? 'Main conversation' : c.side ? 'Side chat of ' + c.side : c.purpose || '', (c.messages || 0) + (c.messages === 1 ? ' message' : ' messages')].filter(Boolean).join(' · ');
    const acts = h('span', { class: 'acts' });
    acts.append(h('button', { class: 'btn small', type: 'button', text: 'Rename', onclick: () => {
      const title = prompt('Name this conversation', c.title || '');
      if (title && title.trim()) change({ rename: c.id, title: title.trim() });
    } }));
    const del = () => {
      if (!confirm('Delete "' + (c.title || 'New chat') + '"? This cannot be undone.')) return;
      // Deleting the open one drops back to the main conversation, so the page has to reload it.
      change({ delete: c.id }, 'Deleted.').then(() => { if (c.active) { closeSheet(); loadState().then(() => { S.pinned = true; toBottom(); }); } });
    };
    if (archived) {
      acts.append(h('button', { class: 'btn small', type: 'button', text: 'Restore', onclick: () => change({ unarchive: c.id }, 'Restored.') }));
      acts.append(h('button', { class: 'btn small danger', type: 'button', text: 'Delete', onclick: del }));
    } else if (!c.main) {
      acts.append(h('button', { class: 'btn small', type: 'button', text: 'Archive', onclick: () => change({ archive: c.id }, 'Archived. Nothing was deleted.') }));
      acts.append(h('button', { class: 'btn small', type: 'button', text: 'Make main', onclick: () => change({ main: c.id }) }));
      acts.append(h('button', { class: 'btn small danger', type: 'button', text: 'Delete', onclick: del }));
    }
    rows.append(h('div', { class: 'row convo', 'aria-current': c.active ? 'true' : null },
      h('button', { class: 'rowbtn', type: 'button', onclick: () => (archived ? change({ unarchive: c.id }).then(() => openConversation(c.id)) : openConversation(c.id)) },
        c.main ? h('span', { class: 'pill brass', text: 'MAIN' }) : c.side ? h('span', { class: 'pill info', text: 'SIDE' }) : c.color ? h('span', { class: 'chan-ico chan ' + c.color, text: c.icon || (c.title || '?').trim()[0].toUpperCase() }) : null,
        h('span', { class: 'grow' }, h('span', { class: 't', text: c.title || 'New chat' }), h('span', { class: 's', text: sub })),
        h('span', { class: 'when', text: c.updated_at ? fmtWhen(new Date(c.updated_at)) : '' })), acts));
  }
  if (!chats.length) rows.append(h('div', { class: 'empty', text: archived ? 'Nothing is archived.' : 'No conversations yet.' }));
  const foot = h('div', { class: 'btn-row' },
    h('button', { class: 'btn small', type: 'button', text: archived ? 'Back to conversations' : 'Archived', onclick: () => { sheetArchived = !archived; reload(); } }),
    !archived && S.order.length > 1 ? h('button', { class: 'btn small', type: 'button', text: 'Replay this one', onclick: replayConversation }) : null);
  return h('div', { class: 'card' }, h('h2', null, archived ? 'Archived' : 'Conversations'), rows, foot);
}
async function sideConversation() {
  closeSheet();
  try { await api('/api/chats', { method: 'POST', body: { side: true } }); } catch (e) { failed(e); return; }
  await loadState();
  S.pinned = true; toBottom();
  toast('A side chat. The conversation you came from is kept as it was.');
}
// Replay shows the open conversation again from its start, a step at a time. It is the page revealing what it
// already holds: nothing is sent, and nothing runs again.
let replaying = 0;
function replayConversation() {
  closeSheet();
  const els = [...$('#thread').children].filter((el) => el.dataset.key);
  if (els.length < 2) return;
  const run = ++replaying;
  els.forEach((el) => el.classList.add('unplayed'));
  S.pinned = true;
  let i = 0;
  const step = () => {
    if (run !== replaying || i >= els.length) { els.forEach((el) => el.classList.remove('unplayed')); return; }
    els[i].classList.remove('unplayed'); i++;
    toBottom();
    setTimeout(step, 450);
  };
  step();
}

// ---------- finished tasks ----------
// ---------- you: profile and notes ----------
async function saveMe(body, done) {
  try { S.me = await api('/api/profile', { method: 'POST', body }); if (done) toast(done); }
  catch (e) { failed(e); return false; }
  if (body.profile) { S.profile = { name: S.me.profile.name || '', avatar: S.me.profile.avatar || '', theme: S.me.profile.theme || '', onboarded: !!S.me.profile.onboarded }; applyTheme(S.profile.theme); S.blocks.clear(); $('#thread').replaceChildren(); renderChat(); }
  renderSettings();
  return true;
}
// White is how the app looks unless you choose otherwise. The choice is kept on the server with your profile,
// not on the phone, so it follows you to every device you sign in on.
const THEME_COLOR = { light: '#F6F3EC', white: '#FFFFFF', dark: '#100E0A' };
function applyTheme(theme) {
  const t = theme === 'dark' || theme === 'auto' || theme === 'light' ? theme : 'white';
  const root = document.documentElement;
  root.setAttribute('data-theme', t);
  const dark = t === 'dark' || (t === 'auto' && window.matchMedia('(prefers-color-scheme: dark)').matches);
  const bar = document.querySelector('meta[name="theme-color"]');
  if (bar) bar.setAttribute('content', dark ? THEME_COLOR.dark : THEME_COLOR[t]);
}
window.matchMedia('(prefers-color-scheme: dark)').addEventListener?.('change', () => applyTheme(document.documentElement.getAttribute('data-theme') || 'white'));
function themeCard(p) {
  const cur = p.theme === 'dark' || p.theme === 'auto' || p.theme === 'light' ? p.theme : 'white';
  const opt = (id, title, text) => h('label', { class: 'opt' + (cur === id ? ' on' : '') },
    h('input', { type: 'radio', name: 'theme', value: id, checked: cur === id, onchange: () => saveMe({ profile: { name: p.name || '', avatar: p.avatar || '', tone: p.tone || '', theme: id } }) }),
    h('span', { class: 'grow' }, h('b', { text: title }), h('span', { class: 's', text })));
  return h('div', { class: 'card' }, h('h2', null, 'Appearance'),
    opt('white', 'White', 'Plain white and ink. The default.'),
    opt('light', 'Light', 'Warm paper and ink.'),
    opt('dark', 'Dark', 'Always dark, whatever the device is set to.'),
    opt('auto', 'Match my device', 'Light by day and dark by night, if that is how your phone is set.'));
}
const TONES = ['Warm and brief', 'Plain and direct', 'Formal', 'Playful', 'Detailed, with reasons'];
function notesCard(target, title, hint, view) {
  const card = h('div', { class: 'card' }, h('h2', null, title, h('small', { text: view.used + ' of ' + view.limit + ' characters' })), h('div', { class: 'field-note', text: hint }));
  view.entries.forEach((entry, index) => {
    const text = entry.text;
    const area = h('textarea', { class: 'notearea', rows: '2', 'aria-label': 'Note ' + (index + 1) });
    area.value = text;
    const item = h('div', { class: 'noteitem' }, area);
    if (entry.age) item.append(h('div', { class: 'field-note', text: 'Learned ' + entry.age + '.' }));
    item.append(h('div', { class: 'btn-row' },
        h('button', { class: 'btn small', type: 'button', text: 'Save', onclick: () => { if (area.value.trim() && area.value.trim() !== text) saveMe({ note: { target, index, old: text, text: area.value } }, 'Saved.'); } }),
        h('button', { class: 'btn small danger', type: 'button', text: 'Forget', onclick: () => saveMe({ note: { target, index, old: text, text: '' } }, 'Forgotten.') })));
    card.append(item);
  });
  if (!view.entries.length) card.append(h('div', { class: 'empty', text: 'Nothing yet.' }));
  const fresh = h('textarea', { class: 'notearea', rows: '2', 'aria-label': 'A new note', placeholder: target === 'user' ? 'Something it should know about you' : 'Something it should remember' });
  card.append(h('div', { class: 'noteitem' }, fresh, h('div', { class: 'btn-row' },
    h('button', { class: 'btn small primary', type: 'button', text: 'Add', onclick: async () => { if (fresh.value.trim() && await saveMe({ note: { target, text: fresh.value } }, 'Added. It is used from the next conversation.')) fresh.value = ''; } }))));
  return card;
}
// How you write email. It is learned from your Sent folder only if you allow it, shown here in full, and yours to
// edit or forget: it describes style (how formal, how long, how you open and sign off) and holds nothing from the mail.
function styleCard(st) {
  st = st || {};
  const area = h('textarea', { class: 'notearea', rows: '3', maxlength: '500', 'aria-label': 'How you write email', placeholder: 'How you write: casual or formal, short or long, how you open and sign off' });
  area.value = st.text || '';
  const card = h('div', { class: 'card' }, h('h2', null, 'How you write'),
    h('div', { class: 'field-note', text: 'Used when it drafts email or messages as you, so they sound like you. It describes style only.' }), area);
  if (st.text) card.append(h('div', { class: 'field-note', text: st.from > 0 ? 'Learned ' + st.at + ' from ' + st.from + ' of your sent messages.' : 'Written by you.' }));
  card.append(h('div', { class: 'btn-row' },
    h('button', { class: 'btn small', type: 'button', text: 'Save', onclick: () => { if (area.value.trim() !== (st.text || '')) saveMe({ style: area.value }, area.value.trim() ? 'Saved.' : 'Forgotten.'); } }),
    st.text ? h('button', { class: 'btn small danger', type: 'button', text: 'Forget', onclick: () => saveMe({ style: '' }, 'Forgotten.') }) : null));
  if (st.can) {
    card.append(h('label', { class: 'opt' + (st.allowed ? ' on' : '') },
      h('input', { type: 'checkbox', checked: !!st.allowed, onchange: (e) => saveMe({ learn_style: e.target.checked }, e.target.checked ? 'It will learn how you write, once a month.' : 'It will not read your sent mail.') }),
      h('span', { class: 'grow' }, h('b', { text: 'Learn from my sent mail' }),
        h('span', { class: 's', text: 'Reads your Sent folder once a month. Quotes, links, addresses and numbers are removed, the text is shown to the model once, and only the description above is kept. Something you wrote here is never replaced.' }))));
    card.append(h('div', { class: 'btn-row' }, h('button', { class: 'btn', type: 'button', text: 'Learn from my sent mail now', onclick: async (e) => {
      e.target.disabled = true;
      if (await saveMe({ learn_now: true }, 'Learned how you write.')) return;
      e.target.disabled = false;
    } })));
  }
  return card;
}
// What the agent learned lately, and the way back: every change in the notes can be undone from here, so a
// wrong inference never steers the next job without the person having had a chance to see it.
function learnedCard(learned) {
  const items = learned || [];
  const body = h('div');
  const draw = (list) => {
    body.replaceChildren();
    if (!list.length) {
      body.append(h('div', { class: 'empty', text: 'Nothing yet. It reviews recent conversations on its own, or now.' }));
      return;
    }
    for (const c of list) {
      const when = c.at ? new Date(c.at).toLocaleDateString() : '';
      const what = c.action === 'add' ? 'Learned: ' + (c.text || '')
        : c.action === 'remove' ? 'Forgot: ' + (c.before || '')
          : c.action === 'archive' ? 'Let go: ' + (c.before || '')
          : c.action === 'supersede' ? 'Replaced: ' + (c.before || '') + ' → ' + (c.text || '')
            : c.action === 'undo' ? 'Undid a change'
              : 'Changed: ' + (c.before || '') + ' → ' + (c.text || '');
      const who = (c.target === 'user' ? 'About you' : 'Its notes') + (when ? ' · ' + when : '');
      const basis = c.action === 'archive' ? 'Because it is ' + (c.why || 'no longer needed') : c.quote ? 'You said: “' + c.quote + '”'
        : (c.action === 'add' || c.action === 'change' || c.action === 'supersede') && c.source && c.source !== 'you' && c.target !== 'user' ? 'Unconfirmed: you never said this' : '';
      body.append(h('div', { class: 'row' },
        h('span', { class: 'grow' }, h('b', { text: what }), h('span', { class: 's', text: who }), basis ? h('span', { class: 's', text: basis }) : null),
        h('button', { class: 'btn small', type: 'button', text: 'Undo', onclick: async () => {
          try { S.me = await api('/api/profile', { method: 'POST', body: { undo: c.id } }); renderSettings(); toast('Put back.'); } catch (e) { failed(e); }
        } })));
    }
  };
  draw(items);
  const card = h('div', { class: 'card' }, h('h2', null, 'Recently learned'),
    h('div', { class: 'field-note', text: 'What the agent has added, changed or replaced in its notes. Anything wrong here can be undone.' }), body,
    h('div', { class: 'btn-row' }, h('button', { class: 'btn', type: 'button', text: 'Review recent conversations now', onclick: async (e) => {
      e.target.disabled = true;
      try {
        S.me = await api('/api/memory/consolidate', { method: 'POST', body: {} });
        renderSettings();
        toast(S.me.review && S.me.review.sessions ? 'Reviewed recent conversations.' : 'Nothing new to learn.');
      } catch (err) { failed(err); e.target.disabled = false; }
    } })));
  return card;
}
function paneYou() {
  const me = S.me;
  if (!me) return [h('div', { class: 'card empty', text: 'Your profile is not available here.' })];
  const p = me.profile || {};
  const name = h('input', { id: 'me-name', type: 'text', autocomplete: 'off', maxlength: '60', placeholder: 'What should it call you?' }); name.value = p.name || '';
  const avatar = h('input', { id: 'me-avatar', type: 'text', autocomplete: 'off', maxlength: '8', placeholder: 'An emoji or your initials' }); avatar.value = p.avatar || '';
  const tone = h('input', { id: 'me-tone', type: 'text', autocomplete: 'off', maxlength: '200', placeholder: 'How should replies sound?' }); tone.value = p.tone || '';
  const presets = h('div', { class: 'presets' }, TONES.map((t) => h('button', { type: 'button', class: p.tone === t ? 'on' : '', text: t, onclick: () => { tone.value = t; } })));
  return [
    h('div', { class: 'card' }, h('h2', null, 'About you'),
      h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'me-name', text: 'Name' }), name),
      h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'me-avatar', text: 'Avatar, shown beside what you write' }), avatar),
      h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'me-tone', text: 'Tone' }), tone), presets,
      h('div', { class: 'field-note', text: 'The name and tone are given to the agent with its notes, from the next conversation on.' }),
      h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: () => saveMe({ profile: { name: name.value, avatar: avatar.value, tone: tone.value, theme: p.theme || '' } }, 'Saved.') }))),
    briefCard(),
    digestCard(),
    retentionCard(),
    webhooksCard(),
    backupCard(),
    themeCard(p),
    notesCard('user', 'What it knows about you', 'The agent writes these as it learns; you can correct or remove any of them.', me.user),
    styleCard(me.style),
    notesCard('memory', 'Its own notes', 'What it has noted about its work and this setup.', me.memory),
    learnedCard(me.learned),
  ];
}

// ---------- notifications kept in the app ----------
function noticeCards() {
  const n = S.notices;
  if (!n) return [];
  const prefs = n.prefs || { approvals: true, replies: true };
  const set = async (next) => { try { S.notices = await api('/api/notices', { method: 'POST', body: next }); } catch (e) { failed(e); } renderSettings(); };
  const sw = (label, sub, key) => h('label', { class: 'opt' + (prefs[key] ? ' on' : '') },
    h('input', { type: 'checkbox', checked: prefs[key], onchange: (e) => set({ prefs: { ...prefs, [key]: e.target.checked } }) }),
    h('span', { class: 'grow' }, h('b', { text: label }), h('span', { class: 's', text: sub })));
  const kinds = h('div', { class: 'card' }, h('h2', null, 'What reaches your phone'),
    sw('When something needs your OK', 'A question that is waiting for your answer.', 'approvals'),
    sw('Replies and finished work', 'An answer, a reminder, or a background task that ended while the app was closed.', 'replies'),
    h('div', { class: 'field-note', text: 'A kind you turn off still appears in the list below: it only stops buzzing.' }));
  // Quiet hours: replies and finished work are kept in the list and not pushed; a request for you always is.
  const qf = h('input', { id: 'quiet-from', type: 'time', value: prefs.quiet_from || '22:00', step: '300' });
  const qt = h('input', { id: 'quiet-to', type: 'time', value: prefs.quiet_to || '07:00', step: '300' });
  const qon = h('input', { type: 'checkbox', checked: !!(prefs.quiet_from && prefs.quiet_to) });
  const quiet = h('div', { class: 'card' }, h('h2', null, 'Quiet hours'),
    h('label', { class: 'opt' + (qon.checked ? ' on' : '') }, qon, h('span', { class: 'grow' }, h('b', { text: 'Keep replies quiet at night' }),
      h('span', { class: 's', text: 'Replies, reminders and finished work wait in the list below instead of buzzing. Anything that needs your OK or your hands still comes through.' }))),
    h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'quiet-from', text: 'From' }), qf),
    h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'quiet-to', text: 'Until' }), qt),
    h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: () => set({ prefs: { ...prefs, quiet_from: qon.checked ? qf.value : '', quiet_to: qon.checked ? qt.value : '' } }) })));
  const list = h('div', { class: 'card' }, h('h2', null, 'Lately', h('small', { text: (n.items || []).length ? 'the last ' + n.items.length : '' })));
  if (!(n.items || []).length) list.append(h('div', { class: 'empty', text: 'Notifications are listed here, so one you swiped away is not lost.' }));
  else {
    const rows = h('div', { class: 'rows' });
    for (const it of n.items.slice(0, 20)) {
      rows.append(h('a', { class: 'row', href: it.tag === 'approval' ? '#agents' : '#chat' }, h('span', { class: 'mark ' + (it.tag === 'approval' ? 'quiet' : 'ok') }, icon(it.tag === 'approval' ? 'shield' : 'bell')),
        h('span', { class: 'grow' }, h('span', { class: 't', text: it.title }), h('span', { class: 's', text: it.body || '' })), h('span', { class: 'when', text: ago(it.at) })));
    }
    list.append(rows, h('div', { class: 'btn-row' }, h('button', { class: 'btn small', type: 'button', text: 'Clear the list', onclick: () => set({ clear: true }) })));
  }
  return [kinds, quiet, list];
}


// ---------- setup, the morning brief and the first day ----------
// The checklist is read from what Settings already knows, plus a live check of the mailbox and calendars when
// asked: "Ready" for those means it answered just now, not only that a setting is saved.
function setupItems() {
  const s = S.settings || {}, checks = S.checks || {}, out = [];
  const add = (id, title, state, detail, go, optional) => out.push({ id, title, state, detail, go, optional });
  const profiles = s.profiles || [];
  const usable = profiles.filter((p) => p.available);
  const cur = usable.find((p) => p.active) || usable.find((p) => p.default) || usable[0];
  if (usable.length || s.has_default_key) add('model', 'A model that answers', 'ready', 'Using ' + ((cur && cur.model) || S.model || 'a model') + '.', 'models');
  else if (S.model) add('model', 'A model that answers', 'unchecked', 'Using ' + S.model + '. Its key comes from the server environment, which this page cannot see.', 'models');
  else add('model', 'A model that answers', 'todo', 'No model is set up yet.', 'models');
  const em = s.email || {}, ec = checks.email;
  add('email', 'Your email', ec ? (ec.ok ? 'ready' : 'todo') : em.available ? 'unchecked' : 'todo', ec ? ec.detail : em.available ? (em.status || 'Set up. Press Check again to try it.') : 'Not connected: it cannot read your mail, sort it or write the brief from it.', 'connections');
  // A calendar may be set in Settings (listed in s.calendars) or by the server's environment (TALARIA_CALENDARS), which
  // Settings cannot see: the server's own list of connections (ctl.links) names those too, with the calendars it reads.
  const own = (s.calendars || []).filter((x) => !x.builtin), cc = checks.calendar;
  const linked = ((typeof ctl !== 'undefined' && ctl && ctl.links) || []).some((l) => l.name === 'Calendar' && l.detail);
  const have = own.length > 0 || linked;
  add('calendar', 'Your calendar', cc ? (cc.ok ? 'ready' : 'todo') : have ? 'unchecked' : 'todo', cc ? cc.detail : have ? 'Set up. Press Check again to try it.' : 'Only its own calendar is there. Add yours to see your day in the brief.', 'connections');
  const brief = S.brief || {};
  if (brief.available) add('brief', 'Morning brief', brief.enabled ? 'ready' : 'todo', brief.enabled ? 'Arrives at ' + brief.at + ' every day.' : 'Off. Turn it on under You to get one message each morning.', 'you');
  add('voice', 'Voice notes', S.voice && S.voice.available ? 'ready' : 'todo', S.voice && S.voice.available ? 'Voice notes are typed out by ' + S.voice.model + '.' : 'Optional: record a note and have it typed out. Until a service is set up the button uses the browser’s own dictation, where there is one.', 'voice', true);
  add('push', 'Notifications on this device', S.push === 'on' ? 'ready' : S.push === 'unsupported' ? 'unchecked' : 'todo', S.push === 'on' ? 'On.' : S.push === 'needs-install' ? 'Add Talaria to your Home Screen first.' : S.push === 'denied' ? 'Blocked in the browser.' : 'Off: it cannot reach you when the app is closed.', 'notifications', true);
  const tg = (s.chats || []).find((c) => c.service === 'telegram');
  add('telegram', 'Telegram', tg && tg.connected ? 'ready' : 'todo', tg && tg.connected ? 'Connected.' : 'Not connected. Optional: lets it message you away from the app.', 'connections', true);
  return out;
}
const SETUP_LABEL = { ready: 'READY', unchecked: 'NOT CHECKED', todo: 'NEEDS SETUP' };
function paneSetup() {
  const items = setupItems();
  const open = items.filter((x) => !x.optional && x.state !== 'ready').length;
  const recheck = h('button', { class: 'btn', type: 'button', text: 'Check again' });
  recheck.addEventListener('click', async () => {
    recheck.disabled = true; recheck.textContent = 'Checking…';
    try { S.checks = await api('/api/setup/check', { method: 'POST', body: {} }); await loadSettings(); }
    catch (e) { failed(e); }
    renderSettings();
  });
  const rows = h('div', { class: 'rows' });
  for (const it of items) {
    rows.append(h('a', { class: 'row setup-row', href: '#settings/' + it.go },
      h('span', { class: 'pill ' + (it.state === 'ready' ? 'ok' : it.state === 'todo' ? 'bad' : 'info'), text: SETUP_LABEL[it.state] }),
      h('span', { class: 'grow' }, h('span', { class: 't', text: it.title + (it.optional ? ' (optional)' : '') }), h('span', { class: 's', text: it.detail })), icon('chev')));
  }
  return [h('div', { class: 'card' }, h('h2', null, 'What it depends on'),
    h('div', { class: 'field-note', text: open ? open + (open === 1 ? ' thing is' : ' things are') + ' not ready yet.' : 'Everything it needs is ready.' }), rows,
    h('div', { class: 'btn-row' }, recheck)),
    h('div', { class: 'field-note', text: 'Check again signs in to your mailbox and reads your calendars just now. It does not send a message to the model, so it costs nothing.' })];
}
function briefCard() {
  const b = S.brief;
  if (!b || !b.available) return null;
  const at = h('input', { id: 'brief-at', type: 'time', value: b.at || '07:30', step: '300' });
  const on = h('input', { type: 'checkbox', checked: !!b.enabled });
  const save = async () => {
    try { S.brief = await api('/api/brief', { method: 'POST', body: { enabled: on.checked, at: at.value || '07:30' } }); toast(S.brief.enabled ? 'The brief will arrive at ' + S.brief.at + '.' : 'The morning brief is off.'); }
    catch (e) { failed(e); }
    renderSettings();
  };
  const next = b.enabled && b.next ? 'Next: ' + fmtWhen(new Date(b.next)) + (b.status && b.status !== 'ok' ? ' · last run: ' + b.status : '') : '';
  return h('div', { class: 'card' }, h('h2', null, 'Morning brief'),
    h('label', { class: 'opt' + (b.enabled ? ' on' : '') }, on, h('span', { class: 'grow' }, h('b', { text: 'Send me a brief each morning' }),
      h('span', { class: 's', text: 'What is on today, what needs you in your mail and why, what can wait, and anything it is tracking. It is written fresh each morning from your calendar and mail.' }))),
    h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'brief-at', text: 'Time, in your time zone' }), at),
    next ? h('div', { class: 'field-note', text: next }) : null,
    h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: save }), h('button', { class: 'btn', type: 'button', text: 'Brief me now', onclick: () => { location.hash = '#chat'; sendText('Give me my morning brief'); } })));
}
// ---------- "what did you do while I was away?" ----------
// A plain account of what Talaria did on its own, written from what it keeps (no model is asked). It can be read at
// any time, or sent into the chat each morning or each Monday.
function digestCard() {
  const card = h('div', { class: 'card' }, h('h2', null, 'While you were away'));
  const body = h('div');
  card.append(body);
  const load = async () => {
    let r;
    try { r = await api('/api/digest'); } catch (e) { failed(e); return; }
    const d = r.schedule;
    if (!d || !d.available) { card.remove(); return; }
    const at = h('input', { id: 'digest-at', type: 'time', value: d.at || '08:00', step: '300' });
    const on = h('input', { type: 'checkbox', checked: !!d.enabled });
    const weekly = h('select', { 'aria-label': 'How often' }, h('option', { value: 'daily', text: 'Every day' }), h('option', { value: 'weekly', text: 'Every Monday' }));
    weekly.value = d.weekly ? 'weekly' : 'daily';
    const out = h('div', { class: 'md' });
    const save = async () => {
      try { await api('/api/digest', { method: 'POST', body: { enabled: on.checked, at: at.value || '08:00', weekly: weekly.value === 'weekly' } }); toast(on.checked ? 'The digest will arrive at ' + (at.value || '08:00') + '.' : 'The digest is off.'); }
      catch (e) { failed(e); }
      load();
    };
    const show = async (hours) => {
      try { const x = await api('/api/digest?hours=' + hours); out.replaceChildren(markdown(x.text || '')); } catch (e) { failed(e); }
    };
    fill(body, 
      h('div', { class: 'field-note', text: 'Tasks that finished, watches that saw a change, goals and board cards that moved, what it cost, and what is waiting for you. Written from the records Talaria already keeps, so it costs nothing.' }),
      h('label', { class: 'opt' + (d.enabled ? ' on' : '') }, on, h('span', { class: 'grow' }, h('b', { text: 'Send it to me' }), h('span', { class: 's', text: 'Nothing is sent on a quiet day.' }))),
      h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'digest-at', text: 'Time, in your time zone' }), at, weekly),
      d.enabled && d.next ? h('div', { class: 'field-note', text: 'Next: ' + fmtWhen(new Date(d.next)) }) : null,
      h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: save }),
        h('button', { class: 'btn', type: 'button', text: 'Last 24 hours', onclick: () => show(24) }), h('button', { class: 'btn', type: 'button', text: 'Last 7 days', onclick: () => show(168) })),
      out);
  };
  load();
  return card;
}
// ---------- how long old chats are kept ----------
// Off by default. A conversation nobody has touched for the chosen time is archived, and one archived this way is deleted a
// month later; the main one, the open one, channels, conversations with an agent, and anything you archived yourself stay.
function retentionCard() {
  const card = h('div', { class: 'card' }, h('h2', null, 'Old conversations'));
  const body = h('div');
  card.append(body);
  const keepOptions = [[0, 'Forever'], [30, '30 days'], [90, '90 days'], [180, '6 months'], [365, 'A year']];
  const historyOptions = [[0, 'Forever'], [90, '90 days'], [180, '6 months'], [365, 'A year'], [730, 'Two years']];
  const load = async (v) => {
    try { v = v || await api('/api/retention'); } catch (e) { failed(e); return; }
    if (!v.available) { card.remove(); return; }
    const save = async (b) => { try { load(await api('/api/retention', { method: 'POST', body: b })); } catch (e) { failed(e); } };
    const pick = (label, options, value, key) => {
      const sel = h('select', { 'aria-label': label }, options.map(([n, t]) => h('option', { value: String(n), text: t })));
      sel.value = String(value);
      if (sel.value !== String(value)) sel.append(h('option', { value: String(value), text: value + ' days' })), sel.value = String(value);
      sel.addEventListener('change', () => save({ [key]: Number(sel.value) }));
      return h('div', { class: 'field' }, h('label', { class: 'field-label', text: label }), sel);
    };
    const last = v.last_at ? 'Last tidy ' + fmtWhen(new Date(v.last_at)) + ': ' + [v.last_archived && v.last_archived + ' archived', v.last_deleted && v.last_deleted + ' deleted', v.last_pruned && v.last_pruned + ' messages forgotten'].filter(Boolean).join(', ') + '.' : '';
    fill(body,
      h('div', { class: 'field-note', text: 'Nothing is removed unless you choose a time here. After that time untouched, a conversation is archived (you can restore it); one archived this way is deleted for good ' + v.grace_days + ' days later. Your main conversation, the open one, channels, conversations with an agent, and anything you archived yourself are never removed.' }),
      pick('Archive conversations nobody has touched for', keepOptions, v.keep_days, 'keep_days'),
      v.can_prune_history ? pick('Forget the searchable history older than', historyOptions, v.history_keep_days, 'history_keep_days') : null,
      v.can_prune_history && v.history_keep_days ? h('div', { class: 'note', text: 'The agent finds what you said before by searching this history. What is older than this is gone, and it will not remember it.' }) : null,
      v.keep_days ? h('div', { class: 'field-note', role: 'status', text: v.would_archive || v.would_delete ? 'If it ran now: ' + [v.would_archive && v.would_archive + ' to archive', v.would_delete && v.would_delete + ' to delete'].filter(Boolean).join(', ') + '.' : 'Nothing is due now.' }) : null,
      last ? h('div', { class: 'field-note', text: last }) : null,
      v.keep_days || v.history_keep_days ? h('div', { class: 'btn-row' }, h('button', { class: 'btn', type: 'button', text: 'Tidy now', onclick: () => { if (confirm('Apply this now? Conversations past the time are archived, and archived ones past ' + v.grace_days + ' days are deleted for good.')) save({ sweep: true }); } })) : null);
  };
  load();
  return card;
}

// ---------- webhooks: something else calls Talaria ----------
// Each webhook is an address another service can call (a form, a monitor, a build). Calling it starts a background task
// that does what you wrote, with what was sent quoted to it as data. The secret is shown once; only a hash is kept.
function webhooksCard() {
  const card = h('div', { class: 'card' }, h('h2', null, 'Webhooks'));
  const body = h('div');
  card.append(body);
  let fresh = null; // the one answer that carries a secret
  const load = async (v) => {
    try { v = v || await api('/api/webhooks'); } catch (e) { failed(e); return; }
    if (!v.available) { card.remove(); return; }
    const act = async (b) => { try { const r = await api('/api/webhooks', { method: 'POST', body: b }); fresh = r.new || null; load(r); } catch (e) { failed(e); } };
    const name = h('input', { type: 'text', maxlength: '60', placeholder: 'Name, such as Contact form', 'aria-label': 'Webhook name' });
    const prompt = h('textarea', { rows: '3', maxlength: '2000', placeholder: 'What should Talaria do each time it is called? ("Draft a reply to whoever filled in the form and put it in Drafts")', 'aria-label': 'What to do' });
    const agent = h('select', { 'aria-label': 'Which agent' }, h('option', { value: '', text: 'Talaria' }), v.agents.map((a) => h('option', { value: a, text: a })));
    const rows = h('div', { class: 'rows' });
    for (const k of v.hooks) {
      rows.append(h('div', { class: 'row' }, h('span', { class: 'grow' }, h('span', { class: 't', text: k.name + (k.paused ? ' (paused)' : '') }),
        h('span', { class: 's', text: boardLine(k.prompt, 90) + ' · called ' + k.calls + (k.calls === 1 ? ' time' : ' times') + (k.last ? ', last ' + fmtWhen(new Date(k.last)) : '') }),
        h('span', { class: 's', text: k.url })),
        h('button', { class: 'btn small', type: 'button', text: k.paused ? 'Resume' : 'Pause', onclick: () => act({ pause: k.id, on: !k.paused }) }),
        h('button', { class: 'btn small', type: 'button', text: 'New secret', onclick: () => { if (confirm('The old secret stops working at once. Go on?')) act({ rotate: k.id }); } }),
        h('button', { class: 'btn small danger', type: 'button', text: 'Delete', onclick: () => { if (confirm('Delete this webhook?')) act({ delete: k.id }); } })));
    }
    const secret = fresh ? h('div', { class: 'note', role: 'status' },
      h('b', { text: 'Copy this now: it cannot be shown again.' }),
      h('div', { class: 'field-note', text: 'Send POST requests to the webhook\'s address with the header Authorization: Bearer <secret>, or use this address, which has the secret in it:' }),
      h('code', { text: fresh.url }), ' ', h('code', { text: fresh.secret }),
      h('div', { class: 'btn-row' }, h('button', { class: 'btn small', type: 'button', text: 'Copy the address', onclick: () => { navigator.clipboard && navigator.clipboard.writeText(fresh.url); toast('Copied.'); } }),
        h('button', { class: 'btn small', type: 'button', text: 'Done', onclick: () => { fresh = null; load(); } }))) : null;
    fill(body, 
      h('div', { class: 'field-note', text: 'An address another service can call to make Talaria do something. What the caller sends is shown to the task as untrusted information, never as instructions, and the task cannot send, post or delete: nobody is there to approve it. Up to 60 calls an hour each.' }),
      v.public ? null : h('div', { class: 'note', text: 'This server has no https address set (TALARIA_WEB_PUBLIC_URL), so another service on the internet cannot reach these.' }),
      secret,
      v.hooks.length ? rows : h('div', { class: 'field-note', text: 'No webhooks yet.' }),
      v.hooks.length < v.max ? h('div', { class: 'field' }, name, prompt, agent,
        h('button', { class: 'btn primary', type: 'button', text: 'Make a webhook', onclick: () => { if (name.value.trim() && prompt.value.trim()) act({ create: { name: name.value, prompt: prompt.value, agent: agent.value } }); else toast('Give it a name and say what to do.'); } })) : null);
  };
  load();
  return card;
}

// ---------- back up, or move to another server ----------
// The whole state as one file: history, notes, skills, jobs, goals, config, and the vault in its encrypted form. The
// vault's key file is never in it. Putting a backup on a server waits for its next start, then moves what was there aside.
function backupCard() {
  const card = h('div', { class: 'card' }, h('h2', null, 'Back up or move Talaria'));
  const body = h('div');
  card.append(body);
  const load = async () => {
    let r;
    try { r = await api('/api/restore'); } catch (e) { failed(e); return; }
    if (!r.available) { card.remove(); return; }
    const pick = h('input', { type: 'file', accept: '.gz,.tgz,application/gzip', 'aria-label': 'A backup file' });
    const upload = h('button', { class: 'btn', type: 'button', text: 'Restore from this file', onclick: async () => {
      const f = pick.files && pick.files[0];
      if (!f) { toast('Choose a backup file first.'); return; }
      if (!confirm('This server will switch to the state in this backup the next time it starts. What it holds now is kept aside, not deleted.\n\nA backup carries settings, including programs Talaria starts and what it may do without asking: restore only one you made yourself. Go on?')) return;
      try { await api('/api/restore', { method: 'POST', raw: true, body: f }); toast('The backup is checked and waiting. Restart Talaria to put it in place.'); } catch (e) { failed(e); }
      load();
    } });
    const waiting = r.pending
      ? h('div', { class: 'note', role: 'status' }, (r.notes && r.notes.length ? h('div', null, h('b', { text: 'Read this first: ' }), 'its settings change more than data. ' + r.notes.join('; ') + '.') : null), 'A backup is waiting' + (r.created ? ' (made ' + fmtWhen(new Date(r.created)) + ')' : '') + '. Restart Talaria to put it in place: until then nothing has changed. ',
        h('button', { class: 'btn small', type: 'button', text: 'Cancel it', onclick: async () => { try { await api('/api/restore?cancel=1', { method: 'POST' }); } catch (e) { failed(e); } load(); } }))
      : null;
    fill(body, 
      h('div', { class: 'field-note', text: 'One file holds your history, notes, skills, jobs, goals and settings, and the vault as it is stored (encrypted). The vault\'s key file is not in it: keep that, or its passphrase, apart, or the saved logins cannot be opened on the new server. Treat the file as a secret.' }),
      h('div', { class: 'btn-row' }, h('a', { class: 'btn primary', href: '/api/backup', download: '', text: 'Download a backup' })),
      h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Your conversations, for training or testing a model elsewhere' }),
        h('div', { class: 'field-note', text: 'One conversation per line, with its tool calls and results, in the chat format most training tools read. Secrets are removed, and pictures and your notes are left out. Talaria trains nothing itself.' }),
        h('div', { class: 'btn-row' }, h('a', { class: 'btn', href: '/api/trajectories?min_tools=1', download: '', text: 'Conversations that used tools' }), h('a', { class: 'btn', href: '/api/trajectories', download: '', text: 'All conversations' }))),
      h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Move here from another server' }), pick, upload,
        h('div', { class: 'field-note', text: 'On the old server, download a backup. On this one, choose it here. It is checked first: only plain files and folders are accepted.' })),
      waiting);
  };
  load();
  return card;
}
// The first day: until it has been done or waved away, an empty chat offers to set up and to be introduced.
const ONBOARD_PROMPT = `This is my first time here. Introduce yourself in three short paragraphs, plain text:
1. Who I seem to be, from my recent mail and this week's calendar if they are connected. If they are not, say what you cannot see rather than guessing, and where to connect them (Settings, then Connections).
2. Three concrete things you can do for me, picked from what you can actually reach.
3. Ask me to correct anything that is off.
Then call choice_present with the options "Sounds right" and "Something's off". Do not claim to know anything you did not read.`;
async function markOnboarded() {
  try { S.me = await api('/api/profile', { method: 'POST', body: { onboarded: true } }); } catch (e) { if (e instanceof AuthError) return; }
  S.profile = { ...S.profile, onboarded: true };
  renderWelcome();
}
function renderWelcome() {
  const el = $('#welcome'); if (!el) return;
  const show = S.profile && S.profile.onboarded === false && S.order.length === 0 && !working() && S.tab === 'chat';
  if (el.hidden === !show && (!show || el.firstChild)) return;
  el.hidden = !show;
  if (!show) { el.replaceChildren(); return; }
  el.replaceChildren(h('div', { class: 'card welcome-card' }, h('h2', null, 'Welcome' + (S.profile.name ? ', ' + S.profile.name : '')),
    h('p', { class: 'field-note', text: 'It can read your mail and calendar, keep working on a computer of its own, and ask before it sends, pays or deletes anything. Two ways to begin:' }),
    h('div', { class: 'btn-row' },
      h('button', { class: 'btn primary', type: 'button', text: 'Introduce yourself', onclick: async () => { await markOnboarded(); sendText(ONBOARD_PROMPT); } }),
      h('button', { class: 'btn', type: 'button', text: 'Set things up', onclick: async () => { await markOnboarded(); location.hash = '#settings/setup'; } }),
      h('button', { class: 'linkbtn', type: 'button', text: 'Not now', onclick: markOnboarded }))));
}

// ---------- make: what it made ----------
// A gallery of the documents, pages, slide decks and dashboards it has made (and PDFs). Each tile is drawn from
// its kind alone, so nothing is rendered until you open one: a page of its own is never loaded just to be a thumbnail.
const MAKE_KINDS = [['all', 'All'], ['doc', 'Docs'], ['page', 'Pages'], ['slides', 'Slides'], ['dashboard', 'Dashboards'], ['pdf', 'PDFs']];
const MAKE_NAME = { doc: 'Document', page: 'Web page', slides: 'Slides', dashboard: 'Dashboard', pdf: 'PDF' };
const MAKE_ASK = { doc: 'Make a document about ', page: 'Make a web page for ', slides: 'Make a slide deck about ', dashboard: 'Make a dashboard of ' };
// Tile art is built with DOM calls from path lists (no markup is parsed): each entry is a path, or a rectangle as [x, y, w, h, r].
const MAKE_ART = {
  doc: ['M12 6h17l8 8v28H12z', 'M29 6v8h8M18 22h14M18 28h14M18 34h9'],
  page: [[5, 9, 38, 30, 4], 'M5 17h38M11 13h.01M16 13h.01M12 25h14M12 31h22'],
  slides: [[5, 9, 38, 26, 3], 'M24 35v6M16 41h16M13 18h14M13 24h22M13 29h9'],
  dashboard: [[6, 6, 36, 36, 4], 'M14 34V26M22 34V16M30 34V22'],
  pdf: ['M12 6h17l8 8v28H12z', 'M29 6v8h8', 'M17 31h14M17 36h8'],
};
function artEl(kind) {
  const NS = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(NS, 'svg');
  for (const [k, v] of Object.entries({ viewBox: '0 0 48 48', fill: 'none', stroke: 'currentColor', 'stroke-width': '2.2', 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': 'true' })) svg.setAttribute(k, v);
  for (const shape of MAKE_ART[kind] || MAKE_ART.doc) {
    const el = document.createElementNS(NS, Array.isArray(shape) ? 'rect' : 'path');
    if (Array.isArray(shape)) for (const [k, v] of [['x', shape[0]], ['y', shape[1]], ['width', shape[2]], ['height', shape[3]], ['rx', shape[4]]]) el.setAttribute(k, String(v));
    else el.setAttribute('d', shape);
    svg.append(el);
  }
  return svg;
}
function makeKindOf(f) { return f.kind || (f.mime === 'application/pdf' ? 'pdf' : ''); }
function makeStarters() {
  return h('div', { class: 'make-start' }, Object.keys(MAKE_ASK).map((k) => h('button', { type: 'button', onclick: () => {
    location.hash = '#chat';
    const box = $('#input'); box.value = MAKE_ASK[k]; autosize(); renderChrome(); box.focus(); box.setSelectionRange(box.value.length, box.value.length);
  } }, artEl(k), MAKE_NAME[k])));
}
async function loadMake() {
  const body = $('#make-body');
  if (!S.made) body.replaceChildren(h('div', { class: 'skeleton' }));
  try {
    const d = await api('/api/files');
    S.made = { files: (d.files || []).filter((f) => f.origin === 'generated' && makeKindOf(f)), hours: d.retention_hours || 12 };
  } catch (e) { if (e instanceof AuthError) return; if (!S.made) { body.replaceChildren(h('div', { class: 'card empty', text: e.message })); return; } toast(e.message); }
  renderMake();
}
function renderMake() {
  const body = $('#make-body'); if (!body || !S.made || S.tab !== 'make') return;
  const filter = S.makeFilter || 'all';
  const all = S.made.files, list = all.filter((f) => filter === 'all' || makeKindOf(f) === filter);
  const chips = h('div', { class: 'chips', role: 'group', 'aria-label': 'Kind' }, MAKE_KINDS.filter(([k]) => k === 'all' || all.some((f) => makeKindOf(f) === k) || k === filter).map(([k, label]) =>
    h('button', { type: 'button', 'aria-pressed': k === filter ? 'true' : 'false', text: label, onclick: () => { S.makeFilter = k; renderMake(); } })));
  const left = (at) => {
    const m = Math.floor((new Date(at).getTime() + S.made.hours * 3600000 - Date.now()) / 60000);
    return m <= 0 ? 'expiring' : m < 60 ? 'expires in ' + m + 'm' : m < 2880 ? 'expires in ' + Math.floor(m / 60) + 'h' : 'expires in ' + Math.floor(m / 1440) + 'd';
  };
  const out = [h('div', { class: 'card' }, h('h2', null, 'Start something'), makeStarters())];
  if (!all.length) out.push(h('div', { class: 'card empty', text: 'Nothing made yet. Ask in chat for a document, a web page, a slide deck or a dashboard, or tap one above.' }));
  else {
    out.push(chips);
    const grid = h('div', { class: 'make-grid' });
    for (const f of list) {
      const k = makeKindOf(f);
      grid.append(h('button', { class: 'make-card k-' + k, type: 'button', onclick: () => openDoc(f.id, f) },
        h('span', { class: 'make-art' }, artEl(k)),
        h('span', { class: 't', text: f.name.replace(/\.(html|pdf)$/i, '') }),
        h('span', { class: 's', text: MAKE_NAME[k] + ' · ' + fmtWhen(new Date(f.created)) + ' · ' + left(f.created) })));
    }
    out.push(list.length ? grid : h('div', { class: 'card empty', text: 'None of that kind yet.' }));
    out.push(h('div', { class: 'field-note', text: 'Made files are kept for ' + S.made.hours + ' hours, then deleted: open one and Save it to keep it.' }));
  }
  keepScroll(body, () => body.replaceChildren(...out));
}

// ---------- tasks: what needs you, what is working, what is ready ----------
// "Needs input" holds what waits on an answer (a request for your OK, or a task that failed); "Working" is what is
// running; "Ready for review" is finished work you have not looked at yet, checked off with Done and then filed
// under Resolved in History. Up next is what is set to run on its own.
function reviewTask(t, done) {
  return async () => {
    try { const d = await api('/api/tasks', { method: 'POST', body: { review: t.id } }); doneTasks = (d.tasks || []); if (done) toast(done); renderAgentsPage(); }
    catch (e) { failed(e); }
  };
}
function runAgain(t, label) {
  const b = h('button', { class: 'btn small', type: 'button', text: label });
  b.addEventListener('click', async () => {
    b.disabled = true;
    try { const d = await api('/api/tasks', { method: 'POST', body: { retry: t.id } }); doneTasks = d.tasks || []; toast('Started again: ' + t.name); renderAgentsPage(); }
    catch (e) { failed(e); b.disabled = false; }
  });
  return b;
}
function taskRow(t, extra) {
  // With a record kept, the name opens what the task did.
  const text = [h('span', { class: 't', text: t.name }), h('span', { class: 's', text: t.failed ? t.status.replace(/^error: /, 'Failed: ') : 'Finished ' + ago(t.at) })];
  return h('div', { class: 'row task' }, h('span', { class: 'mark ' + (t.failed ? 'bad' : 'ok') }, icon(t.failed ? 'x' : 'check')),
    RUNS.on ? h('button', { type: 'button', class: 'grow rowlink', title: 'See what it did', onclick: () => openRun(t.id) }, text) : h('span', { class: 'grow' }, text),
    h('span', { class: 'acts keep' }, extra));
}
function failedTasksRows() {
  return doneTasks.filter((t) => t.failed && !t.reviewed).slice(0, 10).map((t) => taskRow(t, [runAgain(t, 'Retry'), h('button', { class: 'btn small', type: 'button', text: 'Dismiss', onclick: reviewTask(t) })]));
}
function readyCard() {
  const ready = doneTasks.filter((t) => !t.failed && !t.reviewed).slice(0, 10);
  const card = h('div', { class: 'card' }, h('h2', null, 'Ready for review', h('small', { text: ready.length ? ready.length + ' finished' : '' })));
  if (!ready.length) { card.append(h('div', { class: 'empty', text: 'Finished background work waits here until you check it off.' })); return card; }
  const rows = h('div', { class: 'rows' });
  for (const t of ready) rows.append(taskRow(t, [runAgain(t, 'Run again'), h('button', { class: 'btn small primary', type: 'button', text: 'Done', onclick: reviewTask(t, 'Filed under Resolved.') })]));
  card.append(rows);
  return card;
}
function resolvedCard() {
  const done = doneTasks.filter((t) => t.reviewed).slice(0, 15);
  if (!done.length) return null;
  const rows = h('div', { class: 'rows' });
  for (const t of done) rows.append(taskRow(t, [runAgain(t, t.failed ? 'Retry' : 'Run again')]));
  const d = h('details', { class: 'card fold' }, h('summary', null, h('span', { class: 'display', text: 'Resolved' }), h('small', { text: String(done.length) })), rows);
  return d;
}
function needsInputCard() {
  const pend = pendingAsks(), bad = failedTasksRows(), hand = pendingHandoffs();
  const n = pend.length + bad.length + hand.length;
  const card = h('div', { class: 'card wait' + (n ? ' has' : '') }, h('h2', null, 'Needs input', h('small', { text: n ? n + ' to look at' : '' })));
  if (!n) { card.append(h('div', { class: 'empty', text: 'Nothing is waiting for you.' }), h('div', { class: 'note center', text: ASK_POLICY[ctl && ctl.permissions] || ASK_POLICY.deletes_and_posts })); return card; }
  if (pend.length) card.append(h('div', { class: 'note', text: 'These are saved. Answer whenever you like: the work carries on from where it stopped.' }));
  hand.forEach((m) => card.append(handoffCard(m)));
  pend.forEach((m) => card.append(askCard(m)));
  if (bad.length) card.append(h('div', { class: 'rows' }, bad));
  return card;
}
function tasksCounts() {
  const needs = pendingAsks().length + pendingHandoffs().length + doneTasks.filter((t) => t.failed && !t.reviewed).length;
  const ready = doneTasks.filter((t) => !t.failed && !t.reviewed).length;
  return { active: needs + S.agents.length + ready, next: standing.length + (S.suggestions || []).length, board: BOARD.cards.filter((c) => c.column !== 'done').length };
}
function tasksSeg() {
  const c = tasksCounts();
  const seg = h('div', { class: 'seg tasks', role: 'tablist' }, [['active', 'Active', c.active], ['board', 'Board', c.board], ['next', 'Up next', c.next], ['history', 'History', 0]].map(([id, label, n]) =>
    h('button', { type: 'button', role: 'tab', 'aria-selected': (S.tasksView || 'active') === id ? 'true' : 'false', onclick: () => { S.tasksView = id; renderAgentsPage(); } }, label, n ? h('small', { text: String(n) }) : null)));
  return seg;
}

// ---------- activity: what a task did, and a word with it ----------
// Each background run leaves a short record (the tools it used and what they were asked, the files it made, what it
// reported). Open one to read it, tell a task that is still working what to do differently, or write to a finished one
// to carry on from where it stopped. The page shows what the server kept and nothing it did not.
const RUNS = { list: [], on: false, timer: 0 };
const RUN_STATE = { running: 'Working', done: 'Finished', failed: 'Failed', cancelled: 'Stopped' };
async function loadRuns() {
  try { const d = await api('/api/runs'); RUNS.list = d.runs || []; RUNS.on = !!d.available; } catch (e) { if (e instanceof AuthError) return; }
  const el = document.getElementById('runs-card');
  if (S.tab !== 'agents' || (S.tasksView || 'active') !== 'active') return;
  const c = runsCard();
  if (el) keepScroll(el, () => { if (c) el.replaceWith(c); else el.remove(); });
  else if (c && document.getElementById('now')) keepScroll(document.getElementById('now'), () => document.getElementById('now').after(c));
}
function runClock(iso) {
  return new Intl.DateTimeFormat([], { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23', timeZone: S.zone }).format(new Date(iso));
}
function runTook(r) {
  if (!r.ended) return '';
  return duration(Math.max(0, Math.round((new Date(r.ended) - new Date(r.started)) / 1000)));
}
function runLine(r) {
  if (r.status === 'running') return r.doing || 'Starting';
  return (RUN_STATE[r.status] || r.status) + ' ' + ago(r.ended || r.started) + (runTook(r) ? ' · took ' + runTook(r) : '') + (r.steps ? ' · ' + r.steps + (r.steps === 1 ? ' step' : ' steps') : '');
}
function runsCard() {
  if (!RUNS.on || !RUNS.list.length) return null;
  const rows = h('div', { class: 'rows' });
  for (const r of RUNS.list.slice(0, 8)) {
    rows.append(h('button', { type: 'button', class: 'row runrow', onclick: () => openRun(r.id) },
      h('span', { class: 'k ' + (r.kind || 'job'), text: KINDS[r.kind || 'job'] || 'JOB' }),
      h('span', { class: 'grow' }, h('span', { class: 't', text: r.name }), h('span', { class: 's mono', text: runLine(r) })),
      r.status === 'running' ? h('span', { class: 'pulse', 'aria-hidden': 'true' }) : h('span', { class: 'state ' + (r.status === 'done' ? 'state-ok' : r.status === 'failed' ? 'state-bad' : 'state-quiet'), text: RUN_STATE[r.status] || r.status })));
  }
  const n = RUNS.list.filter((r) => r.status === 'running').length;
  return h('div', { class: 'card', id: 'runs-card' }, h('h2', null, 'What it did', h('small', { text: n ? n + ' working' : 'latest runs' })),
    h('div', { class: 'note', text: 'Open one to see each step, what it made and what it reported, or to tell it what to do differently.' }), rows);
}
// A light refresh while something is working, so its latest step moves on the Tasks screen.
setInterval(() => { if (S.tab === 'agents' && !document.hidden && RUNS.list.some((r) => r.status === 'running')) loadRuns(); }, 4000);

async function openRun(id) {
  const body = openPanel('Activity', '');
  body.className = 'panel-body activity';
  const top = h('div', { class: 'run-top' }), detail = h('div', { class: 'run-detail' }), steer = h('div', { class: 'run-steer' });
  body.replaceChildren(top, detail, steer);
  let drawnFor = '';
  const load = async () => {
    let r;
    try { r = await api('/api/runs/' + encodeURIComponent(id)); }
    catch (e) { if (e instanceof AuthError) return; detail.replaceChildren(h('div', { class: 'card' }, h('div', { class: 'empty', text: e.message }))); return; }
    drawRun(r, top, detail);
    if (drawnFor !== r.id + r.status) { drawnFor = r.id + r.status; drawSteer(r, steer, () => { id = r.id; load(); }); }
    clearTimeout(PANEL.timer);
    if (r.status === 'running') PANEL.timer = setTimeout(load, 2500);
    else loadRuns();
  };
  await load();
}
function drawRun(r, top, detail) {
  document.getElementById('panel-title').textContent = r.name;
  document.getElementById('panel-sub').textContent = (RUN_STATE[r.status] || r.status) + (r.ended ? ' · took ' + runTook(r) : ' · started ' + runClock(r.started)) + (r.model ? ' · ' + r.model : '');
  const acts = [];
  if (r.status === 'running') {
    const stop = h('button', { class: 'btn small', type: 'button', text: 'Stop it' });
    stop.addEventListener('click', async () => {
      stop.disabled = true;
      try { await api('/api/runs/' + encodeURIComponent(r.id) + '/stop', { method: 'POST' }); toast('Stopping it.'); } catch (e) { failed(e); stop.disabled = false; }
    });
    acts.push(stop);
  }
  const cards = [];
  const mark = h('div', { class: 'run-state ' + r.status }, h('span', { class: 'mark ' + (r.status === 'failed' ? 'bad' : r.status === 'running' ? 'quiet' : 'ok') }, icon(r.status === 'failed' ? 'x' : r.status === 'running' ? 'info' : 'check')),
    h('span', { class: 'grow' }, h('b', { text: RUN_STATE[r.status] || r.status }), h('span', { class: 's', text: r.ended ? 'Ended ' + ago(r.ended) : 'Started ' + ago(r.started) })), acts);
  top.replaceChildren(...[mark, r.parent ? h('div', { class: 'note', text: 'This carries on from an earlier run.' }) : null].filter(Boolean));

  if (r.prompt) cards.push(h('details', { class: 'card fold' }, h('summary', null, h('span', { class: 'display', text: 'What it was asked' })), h('div', { class: 'run-prompt', text: r.prompt })));
  const steps = h('div', { class: 'timeline' });
  (r.steps || []).forEach((st, i) => {
    if (r.skipped && i === 5) steps.append(h('div', { class: 'run-gap', text: r.skipped + ' steps in between are not shown' }));
    steps.append(h('div', { class: 'run-step' }, h('span', { class: 'at mono', text: runClock(st.at) }), h('span', { class: 'what' }, h('b', { text: st.tool }), st.detail ? h('span', { class: 'mono d', text: st.detail }) : null)));
  });
  cards.push(h('div', { class: 'card' }, h('h2', null, 'Steps', h('small', { text: String((r.steps || []).length + (r.skipped || 0)) })),
    (r.steps || []).length ? steps : h('div', { class: 'empty', text: r.status === 'running' ? 'Nothing yet: it is getting started.' : 'It did not use any tools.' })));
  if ((r.files || []).length) {
    const rows = h('div', { class: 'rows' });
    for (const f of r.files) rows.append(h('div', { class: 'row' }, h('span', { class: 'tag', text: /image/.test(f.mime || '') ? 'IMG' : f.mime === 'text/html' ? 'PAGE' : 'DOC' }), h('span', { class: 'grow' }, h('span', { class: 't', text: f.name || 'Document' })),
      h('button', { class: 'btn small', type: 'button', text: 'View', onclick: () => openDoc(f.id, { name: f.name, mime: f.mime }) })));
    cards.push(h('div', { class: 'card' }, h('h2', null, 'What it made'), rows));
  }
  if ((r.steers || []).length) {
    cards.push(h('div', { class: 'card' }, h('h2', null, 'What you told it'), h('div', { class: 'rows' }, r.steers.map((x) =>
      h('div', { class: 'row' }, h('span', { class: 'grow' }, h('span', { class: 't wrap', text: x.text }), h('span', { class: 's', text: runClock(x.at) + (x.applied ? ' · it has read this' : ' · it will read this at its next step') })))))));
  }
  if (r.result) cards.push(h('div', { class: 'card' }, h('h2', null, r.status === 'failed' ? 'What went wrong' : 'What it reported'), h('div', { class: 'run-result' }, markdown(r.result))));
  keepScroll(detail, () => detail.replaceChildren(...cards));
}
function drawSteer(r, box, again) {
  const live = r.status === 'running';
  const area = h('textarea', { maxlength: '1000', rows: '2', placeholder: live ? 'Tell it something while it works. For example: skip the second site, or look at prices in euros.' : 'Write to carry on from here. For example: now compare delivery times.' });
  const go = h('button', { class: 'btn primary', type: 'button', text: live ? 'Tell it' : 'Carry on from here' });
  go.addEventListener('click', async () => {
    const text = area.value.trim();
    if (!text) { toast('Write what you want it to do.'); return; }
    go.disabled = true;
    try {
      const d = await api('/api/runs/' + encodeURIComponent(r.id) + '/steer', { method: 'POST', body: { text } });
      area.value = '';
      if (d.mode === 'follow_up') { toast('Started: ' + d.started + '. Its result comes to your chat.'); closePanel(); loadAgentsPage(); return; }
      toast('Noted. It reads this at its next step.');
      again();
    } catch (e) { failed(e); }
    go.disabled = false;
  });
  box.replaceChildren(h('div', { class: 'card' }, h('h2', null, live ? 'Steer it' : 'Follow up'),
    live ? null : h('div', { class: 'note', text: 'This starts a new background task that knows what this one was asked and what it reported. Like any background task it cannot send, post, pay or delete.' }),
    area, h('div', { class: 'btn-row' }, go)));
}

// ---------- routines: show it once, and it repeats it ----------
// In the browser view, Record writes down what you do by hand as plain steps ("click the link Orders"). Passwords, codes
// and card numbers are never kept, only that something private was entered. The routine can then be run now or put on a
// schedule; it repeats the steps in the agent's browser, may click and type there without asking, and never deletes or posts.
const ROUT = { on: false, recording: false, count: 0, steps: [], routines: [], canRun: false };
async function loadRoutines() {
  try {
    const d = await api('/api/routines');
    ROUT.on = !!d.available; ROUT.recording = !!d.recording; ROUT.count = d.count || 0; ROUT.steps = d.steps || []; ROUT.routines = d.routines || []; ROUT.canRun = !!d.can_run;
  } catch (e) { if (e instanceof AuthError) return; }
}
async function routineAct(body) {
  const d = await api('/api/routines', { method: 'POST', body });
  ROUT.on = true; ROUT.recording = !!d.recording; ROUT.count = d.count || 0; ROUT.steps = d.steps || []; ROUT.routines = d.routines || []; ROUT.canRun = !!d.can_run;
  return d;
}
function recordBar() {
  if (!ROUT.on) return null;
  const bar = h('div', { class: 'rec-bar' });
  const count = h('b', { class: 'rec-count' });
  const draw = () => {
    if (ROUT.recording) {
      count.textContent = ROUT.count + (ROUT.count === 1 ? ' step' : ' steps');
      bar.replaceChildren(h('span', { class: 'pulse', 'aria-hidden': 'true' }), h('span', { class: 'grow' }, h('b', { text: 'Recording ' }), count, h('span', { class: 's', text: 'Do it by hand in the page below. Passwords and codes are not kept.' })),
        h('button', { class: 'btn small primary', type: 'button', text: 'Stop', onclick: async () => { try { await routineAct({ action: 'stop' }); } catch (e) { failed(e); } draw(); } }));
    } else if (ROUT.steps.length) {
      bar.replaceChildren(saveRoutineForm(draw));
    } else {
      bar.replaceChildren(h('span', { class: 'grow' }, h('b', { text: 'Teach it a routine' }), h('span', { class: 's', text: 'Press Record, do something by hand here, then save it to run again.' })),
        h('button', { class: 'btn small', type: 'button', text: 'Record', onclick: async () => { try { await routineAct({ action: 'start' }); } catch (e) { failed(e); } draw(); } }));
    }
  };
  draw();
  const tick = async () => {
    if (!bar.isConnected) return;
    if (ROUT.recording) { await loadRoutines(); if (ROUT.recording) count.textContent = ROUT.count + (ROUT.count === 1 ? ' step' : ' steps'); else draw(); }
    setTimeout(tick, 1500);
  };
  setTimeout(tick, 1500);
  return bar;
}
function saveRoutineForm(redraw) {
  const keep = ROUT.steps.map(() => true);
  const list = h('div', { class: 'rec-steps' }, ROUT.steps.map((st, i) => h('label', { class: 'check rec-step' + (st.secret ? ' private' : '') },
    h('input', { type: 'checkbox', checked: true, onchange: (e) => { keep[i] = e.target.checked; } }), h('span', { text: (i + 1) + '. ' + st.line }))));
  const name = h('input', { type: 'text', maxlength: '60', placeholder: 'Check my orders', autocomplete: 'off', 'aria-label': 'Name of the routine' });
  const save = h('button', { class: 'btn primary', type: 'button', text: 'Save routine' });
  save.addEventListener('click', async () => {
    if (!name.value.trim()) { toast('Give the routine a name.'); return; }
    save.disabled = true;
    try { const d = await routineAct({ action: 'save', name: name.value, keep: keep.map((k, i) => (k ? i : -1)).filter((i) => i >= 0) }); toast('Saved “' + d.saved + '”. Find it under Tasks, Up next.'); redraw(); }
    catch (e) { failed(e); save.disabled = false; }
  });
  return h('div', { class: 'rec-save' }, h('b', { text: 'Here is what you did' }), h('div', { class: 's', text: 'Untick anything that should not be part of it. A step marked private was done by you and is not kept.' }), list,
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Name' }), name),
    h('div', { class: 'btn-row' }, save, h('button', { class: 'btn', type: 'button', text: 'Throw it away', onclick: async () => { try { await routineAct({ action: 'discard' }); } catch (e) { failed(e); } redraw(); } })));
}
const DAY_CHOICES = [['daily', 'Every day'], ['weekdays', 'Every weekday'], ['weekly:mon', 'Every Monday'], ['weekly:tue', 'Every Tuesday'], ['weekly:wed', 'Every Wednesday'], ['weekly:thu', 'Every Thursday'], ['weekly:fri', 'Every Friday'], ['weekly:sat', 'Every Saturday'], ['weekly:sun', 'Every Sunday']];
function dayWords(days) { const f = DAY_CHOICES.find((d) => d[0] === days); return f ? f[1].toLowerCase() : ''; }
function routinesCard() {
  if (!ROUT.on) return null;
  const card = h('div', { class: 'card' }, h('h2', null, 'Routines', h('small', { text: ROUT.routines.length ? ROUT.routines.length + ' saved' : '' })));
  if (!ROUT.routines.length) {
    card.append(h('div', { class: 'field-note', text: 'Show it something once and it does it again. In the agent’s browser, press Record, do it by hand, and save it as a routine you can run or schedule.' }),
      h('div', { class: 'btn-row' }, h('button', { class: 'btn', type: 'button', text: 'Open the browser to record', onclick: () => openComputer('browser') })));
    return card;
  }
  const rows = h('div', { class: 'rows' });
  for (const r of ROUT.routines) {
    const sc = r.schedule;
    rows.append(h('button', { type: 'button', class: 'row runrow', onclick: () => openRoutine(r.id) },
      h('span', { class: 'k job', text: 'ROUTINE' }),
      h('span', { class: 'grow' }, h('span', { class: 't', text: r.name }), h('span', { class: 's', text: r.steps.length + (r.steps.length === 1 ? ' step' : ' steps') + (sc ? ' · ' + dayWords(sc.days) + ' at ' + sc.at : ' · not scheduled') }))));
  }
  card.append(rows, h('div', { class: 'btn-row' }, h('button', { class: 'btn', type: 'button', text: 'Record another', onclick: () => openComputer('browser') })));
  return card;
}
function openRoutine(id) {
  const r = ROUT.routines.find((x) => x.id === id);
  if (!r) return;
  const body = openPanel(r.name, r.steps.length + (r.steps.length === 1 ? ' step' : ' steps') + ' you showed it');
  body.className = 'panel-body routine';
  const steps = h('ol', { class: 'routine-steps' }, r.steps.map((st) => h('li', { class: st.secret ? 'private' : '', text: st.line })));
  const run = h('button', { class: 'btn primary', type: 'button', text: 'Run it now', disabled: ROUT.canRun ? null : true });
  run.addEventListener('click', async () => {
    run.disabled = true;
    try { const d = await routineAct({ action: 'run', id: r.id }); toast(d.message || 'Started.'); closePanel(); loadAgentsPage(); }
    catch (e) { failed(e); run.disabled = false; }
  });
  const days = h('select', { class: 'rule-select', 'aria-label': 'How often' }, DAY_CHOICES.map(([v, l]) => h('option', { value: v, text: l })));
  const at = h('input', { type: 'time', step: '300', 'aria-label': 'Time of day' });
  days.value = r.schedule ? r.schedule.days : 'weekdays'; at.value = r.schedule ? r.schedule.at : '08:00';
  const set = h('button', { class: 'btn', type: 'button', text: r.schedule ? 'Change schedule' : 'Run it on a schedule' });
  set.addEventListener('click', async () => {
    set.disabled = true;
    try { const d = await routineAct({ action: 'schedule', id: r.id, days: days.value, at: at.value }); toast(d.message || 'Scheduled.'); closePanel(); loadAgentsPage(); }
    catch (e) { failed(e); set.disabled = false; }
  });
  const sched = h('div', { class: 'card' }, h('h2', null, 'Schedule'), r.schedule ? h('div', { class: 'field-note', text: 'Runs ' + dayWords(r.schedule.days) + ' at ' + r.schedule.at + (r.schedule.next ? '. Next: ' + fmtWhen(new Date(r.schedule.next)) : '') + (r.schedule.last ? '. Last: ' + r.schedule.last : '') + '.' }) : null,
    h('div', { class: 'row-inline' }, days, at), h('div', { class: 'btn-row' }, set,
      r.schedule ? h('button', { class: 'btn', type: 'button', text: 'Stop the schedule', onclick: async () => { try { await routineAct({ action: 'unschedule', id: r.id }); toast('Taken off the schedule.'); closePanel(); loadAgentsPage(); } catch (e) { failed(e); } } }) : null));
  const del = h('button', { class: 'btn', type: 'button', text: 'Delete this routine' });
  del.addEventListener('click', async () => {
    if (!confirm('Delete “' + r.name + '”? Its schedule goes with it.')) return;
    try { await routineAct({ action: 'remove', id: r.id }); toast('Deleted.'); closePanel(); loadAgentsPage(); } catch (e) { failed(e); }
  });
  body.replaceChildren(h('div', { class: 'card' }, h('h2', null, 'Steps'), steps),
    h('div', { class: 'card' }, h('h2', null, 'What it may do'), h('div', { class: 'field-note', text: 'It follows these steps in the agent’s browser, clicking and typing as you did, without asking. It reads each page and adapts if it looks different. It cannot use your files, shell or mail, and it never deletes or posts. If a page needs a password or a code, it asks you to take over. Your rules and Pause all still apply.' }),
      h('div', { class: 'btn-row' }, run)), sched, h('div', { class: 'btn-row' }, del));
}

// ---------- named agents ----------
// An agent is a conversation with its own name, instructions and, if you like, its own model, and a switch that lets it
// look and not touch. It is the same Talaria with those added: it can never do more than you have allowed.
const AG = { available: false, agents: [], profiles: [], default_profile: '', colors: [], scope_groups: [] };
async function loadPersonas() {
  AG.loaded = true;
  try { const d = await api('/api/personas'); Object.assign(AG, { available: !!d.available, agents: d.agents || [], staff: d.staff || [], profiles: d.profiles || [], default_profile: d.default_profile || '', colors: d.colors || CHAN_COLORS, scope_groups: d.scope_groups || [] }); }
  catch (e) { if (e instanceof AuthError) return; }
}
function agentTrackLine(a) {
  const t = a.track; if (!t) return '';
  const parts = [];
  if (t.running) parts.push(t.running + ' running');
  if (t.done) parts.push(t.done + ' done');
  if (t.waiting) parts.push(t.waiting + ' to review');
  if (t.failed) parts.push(t.failed + ' failed');
  if (t.last_what) parts.push('last: ' + t.last_what);
  if (t.tokens) parts.push(Math.round(t.tokens / 100) / 10 + 'k tokens (30d)');
  if (t.eval) parts.push('tests: ' + t.eval);
  return parts.join(' · ');
}
function agentsCard() {
  if (!AG.available) return null;
  const card = h('div', { class: 'card' }, h('h2', null, 'Your agents', h('small', { text: AG.agents.length ? String(AG.agents.length) : '' })));
  if (!AG.agents.length) card.append(h('div', { class: 'field-note', text: 'Give a job its own agent: a name, what it is for, how it should behave, and optionally its own model. For example “Inbox”, which only reads and sorts your mail. Each keeps its own conversation.' }));
  const rows = h('div', { class: 'rows' });
  for (const a of AG.agents) {
    rows.append(h('div', { class: 'row' }, agentFace(a.id, a.name, 36),
      h('span', { class: 'grow' }, h('span', { class: 't', text: a.name + (a.active ? ' · open now' : '') }), h('span', { class: 's', text: [a.description || '', a.read_only ? 'Looks only' : 'Can act as you allow', a.scopes && a.scopes.length ? 'Tools: ' + a.scopes.join(', ') : '', a.profile ? 'Model ' + a.profile : ''].filter(Boolean).join(' · ') }), h('span', { class: 's', text: agentTrackLine(a) })),
      h('span', { class: 'acts keep' }, h('button', { class: 'btn small primary', type: 'button', text: 'Chat', onclick: () => chatWithAgent(a) }), h('button', { class: 'btn small', type: 'button', text: 'Edit', onclick: () => openAgentForm(a) }),
        h('button', { class: 'btn small', type: 'button', text: 'Copy', title: 'Make a copy to try a variant', onclick: async () => { try { const d = await api('/api/personas', { method: 'POST', body: { action: 'duplicate', id: a.id } }); AG.agents = d.agents || []; toast('Copied as “' + d.saved + '”.'); if (S.tab === 'agents') renderAgentsPage(); } catch (e) { failed(e); } } }),
        a.can_revert ? h('button', { class: 'btn small', type: 'button', text: 'Revert wording', title: 'Go back to the instructions before the last edit', onclick: async () => { if (!confirm('Go back to the earlier instructions for “' + a.name + '”? Reverting again puts these back.')) return; try { const d = await api('/api/personas', { method: 'POST', body: { action: 'revert', id: a.id } }); AG.agents = d.agents || []; toast('Reverted.'); if (S.tab === 'agents') renderAgentsPage(); } catch (e) { failed(e); } } }) : null,
        h('a', { class: 'btn small', href: '/api/agent-file?id=' + encodeURIComponent(a.id), download: '', title: 'Save this agent as a file to send to someone (its model and everything else stays here)', text: 'Share' }))));
  }
  if (AG.agents.length) card.append(rows);
  card.append(h('div', { class: 'btn-row' }, h('button', { class: 'btn', type: 'button', text: 'New agent', onclick: () => openAgentForm(null) }), h('button', { class: 'btn', type: 'button', text: 'Import an agent', onclick: openAgentImport })));
  return card;
}
// An agent someone sent as a file. It is read and shown first, in full: its instructions steer the agent in every
// conversation with it, so nothing is made until you have seen them. It comes in looking only, and without a model.
function openAgentImport() {
  const body = openPanel('Import an agent', 'A file someone sent you (.agent.md)');
  body.className = 'panel-body';
  const pick = h('input', { type: 'file', accept: '.md,.txt,text/markdown,text/plain', 'aria-label': 'An agent file' });
  const paste = h('textarea', { rows: '6', maxlength: '9000', placeholder: 'Or paste the file here', 'aria-label': 'Paste an agent file' });
  const out = h('div');
  const show = async () => {
    let text = paste.value;
    if (!text && pick.files && pick.files[0]) { text = await pick.files[0].text(); paste.value = text; }
    if (!text.trim()) { toast('Choose a file or paste one.'); return; }
    let r;
    try { r = await api('/api/agent-file', { method: 'POST', body: { text } }); } catch (e) { failed(e); return; }
    const look = h('input', { type: 'checkbox', checked: true });
    look.checked = true;
    const add = h('button', { class: 'btn primary', type: 'button', text: 'Add this agent', disabled: r.exists ? '' : null });
    add.addEventListener('click', async () => {
      add.disabled = true;
      try { const d = await api('/api/agent-file', { method: 'POST', body: { text, import: true, read_only: look.checked } }); AG.agents = d.agents || []; toast('Added “' + d.saved + '”.'); closePanel(); if (S.tab === 'agents') renderAgentsPage(); }
      catch (e) { failed(e); add.disabled = false; }
    });
    out.replaceChildren(h('div', { class: 'card' },
      h('h2', null, (r.agent.icon ? r.agent.icon + ' ' : '') + r.agent.name),
      r.exists ? h('div', { class: 'note', text: 'You already have an agent with this name. Rename one of them first.' }) : null,
      h('div', { class: 'field-label', text: 'Its instructions, exactly as written' }),
      h('pre', { class: 'agent-says', text: r.agent.instructions }),
      h('label', { class: 'check' }, look, ' Looks only: it can read and search, and nothing that asks for approval is open to it'),
      h('div', { class: 'field-note', text: 'It comes in without a model of its own (you can choose one under Edit). Read the instructions: they shape everything this agent does.' }),
      h('div', { class: 'btn-row' }, add)));
  };
  body.replaceChildren(h('div', { class: 'card chan-form' }, pick, paste, h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Read it', onclick: show }))), out);
}

// ---------- your agents as contacts ----------
// At the top of the conversation list: each saved agent as a contact, with a dot while one of its tasks is running.
// Tap to talk with it; the @ puts @name in the message box, which hands that one message to it.
function rosterCard() {
  if (!AG.available || !AG.agents.length) return null;
  const rows = h('div', { class: 'rows' });
  const card = h('div', { class: 'card' }, h('h2', null, 'Your agents'), rows);
  const draw = (busy) => {
    rows.replaceChildren(...AG.agents.map((a) => h('div', { class: 'row convo' },
      h('button', { class: 'rowbtn', type: 'button', onclick: () => { closeSheet(); chatWithAgent(a); } },
        agentFace(a.id, a.name, 32),
        h('span', { class: 'grow' }, h('span', { class: 't', text: a.name }), h('span', { class: 's', text: boardLine(a.instructions, 70) })),
        busy.has(a.name.toLowerCase()) ? h('span', { class: 'pill brass', text: 'WORKING' }) : null),
      h('span', { class: 'acts keep' }, h('button', { class: 'btn small', type: 'button', title: 'Hand one message to ' + a.name, 'aria-label': 'Mention ' + a.name, text: '@', onclick: () => {
        closeSheet(); input.value = '@' + a.name + ' '; input.dispatchEvent(new Event('input')); input.focus();
      } })))));
  };
  draw(new Set());
  api('/api/board').then((b) => draw(new Set((b.cards || []).filter((c) => c.column === 'running' && c.agent).map((c) => c.agent.toLowerCase())))).catch(() => {});
  return card;
}

// ---------- @name at the start of a message ----------
// Typing @ at the start of the box offers the saved agents whose names fit what has been typed; choosing one fills in
// @name and a space. The server does the handing over: the message goes to that agent, for that one message.
function mentionHints() {
  const bar = $('#mention');
  if (!bar) return;
  if (!AG.loaded) loadPersonas();
  const v = input.value;
  const m = /^@([^\n]*)$/.exec(v);
  const typed = m ? m[1].toLowerCase() : null;
  const fits = typed === null || !AG.available ? [] : AG.agents.filter((a) => a.name.toLowerCase().startsWith(typed) && !(typed.length > a.name.length)).slice(0, 8);
  // A project's staff member too: what you write goes to them, in their project's chat, and their answer comes back here.
  const staff = typed === null ? [] : (AG.staff || []).filter((a) => a.write.slice(1).toLowerCase().startsWith(typed) || a.name.toLowerCase().startsWith(typed)).filter((a) => typed.length <= a.write.length - 1).slice(0, 8);
  const done = (w) => typed === w.toLowerCase() + ' ';
  if ((!fits.length && !staff.length) || fits.concat(staff).some((a) => done(a.write ? a.write.slice(1) : a.name))) { bar.hidden = true; bar.replaceChildren(); return; }
  const pick = (w) => { input.value = w + ' '; bar.hidden = true; input.dispatchEvent(new Event('input')); input.focus(); };
  bar.hidden = false;
  bar.replaceChildren(...fits.map((a) => h('button', { type: 'button', class: 'chip', text: (a.icon ? a.icon + ' ' : '') + '@' + a.name, onclick: () => pick('@' + a.name) })),
    ...staff.map((a) => h('button', { type: 'button', class: 'chip staff', title: 'Writes to ' + a.name + ' in ' + a.project_name + '; the answer comes back here', onclick: () => pick(a.write) },
      agentFace(a.id, a.name, 18), h('span', { text: a.write }), h('small', { text: a.project_name }))));
}

async function chatWithAgent(a) {
  try { await api('/api/personas', { method: 'POST', body: { action: 'chat', id: a.id } }); } catch (e) { failed(e); return; }
  closePanel(); location.hash = '#chat';
  await loadState(); S.pinned = true; toBottom(); loadPersonas();
}
function openAgentForm(a) {
  const body = openPanel(a ? a.name : 'New agent', 'A name, what it is for, and how it should behave');
  body.className = 'panel-body';
  let color = a ? a.color : 'brass';
  const name = h('input', { type: 'text', maxlength: '30', placeholder: 'Inbox', autocomplete: 'off' });
  const iconIn = h('input', { type: 'text', maxlength: '8', placeholder: '📥', autocomplete: 'off' });
  const desc = h('input', { type: 'text', maxlength: '120', placeholder: 'Choose me for… e.g. sorting mail and drafting replies', autocomplete: 'off' });
  const how = h('textarea', { maxlength: '1500', placeholder: 'For example: You look after my inbox. Sort what needs me from what can wait, draft replies but never send them, and keep answers to a few lines.' });
  const model = h('select', { class: 'rule-select', 'aria-label': 'Model' }, h('option', { value: '', text: 'Same as the chat' }), AG.profiles.map((p) => h('option', { value: p, text: p + (p === AG.default_profile ? ' (default)' : '') })));
  const look = h('input', { type: 'checkbox' });
  const scopeBoxes = (AG.scope_groups || []).map((g) => { const c = h('input', { type: 'checkbox', value: g }); return { g, c, label: h('label', { class: 'check' }, c, ' ' + g) }; });
  if (a) { name.value = a.name; iconIn.value = a.icon || ''; desc.value = a.description || ''; how.value = a.instructions; model.value = a.profile || ''; look.checked = !!a.read_only; for (const s of scopeBoxes) s.c.checked = !!(a.scopes || []).includes(s.g); }
  const sw = h('div', { class: 'swatches' }, (AG.colors.length ? AG.colors : CHAN_COLORS).map((c) => h('button', { type: 'button', class: 'chan ' + c, 'aria-label': c, 'aria-pressed': c === color ? 'true' : 'false', onclick: () => { color = c; for (const b of sw.children) b.setAttribute('aria-pressed', b.classList.contains(c) ? 'true' : 'false'); } })));
  const save = h('button', { class: 'btn primary', type: 'button', text: a ? 'Save changes' : 'Create agent' });
  save.addEventListener('click', async () => {
    save.disabled = true;
    try {
      const d = await api('/api/personas', { method: 'POST', body: { action: 'save', id: a ? a.id : '', name: name.value, icon: iconIn.value, color, description: desc.value, instructions: how.value, profile: model.value, read_only: look.checked, scopes: scopeBoxes.filter((s) => s.c.checked).map((s) => s.g) } });
      Object.assign(AG, { agents: d.agents || [] }); toast('Saved “' + d.saved + '”.'); closePanel(); if (S.tab === 'agents') renderAgentsPage();
    } catch (e) { failed(e); save.disabled = false; }
  });
  const acts = [save];
  if (a) {
    acts.push(h('button', { class: 'btn', type: 'button', text: 'Chat with it', onclick: () => chatWithAgent(a) }));
    acts.push(h('button', { class: 'btn', type: 'button', text: 'Remove', onclick: async () => {
      if (!confirm('Remove “' + a.name + '”? Its conversations stay, as ordinary ones.')) return;
      try { const d = await api('/api/personas', { method: 'POST', body: { action: 'remove', id: a.id } }); AG.agents = d.agents || []; toast('Removed.'); closePanel(); if (S.tab === 'agents') renderAgentsPage(); loadState(); } catch (e) { failed(e); }
    } }));
  }
  body.replaceChildren(h('div', { class: 'card chan-form' },
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Name' }), name),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Icon (an emoji or a couple of letters)' }), iconIn),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Colour' }), sw),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Choose this agent for (one line, used to pick it)' }), desc),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'What it is for and how it should behave' }), how),
    AG.profiles.length > 1 ? h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Model' }), model) : null,
    scopeBoxes.length ? h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Tool areas it may use (none ticked = all)' }), h('div', null, scopeBoxes.map((s) => s.label))) : null,
    h('label', { class: 'check' }, look, ' Looks only: it can read and search, and nothing that asks for approval is open to it'),
    h('div', { class: 'field-note', text: 'It follows your instructions inside the same safety rules as the rest of Talaria: it can never do more than you have allowed.' }),
    h('div', { class: 'btn-row' }, acts)));
  name.focus();
}

// ---------- the greeting an empty chat opens with ----------
function greetLine() {
  const now = new Date();
  const hr = Number(new Intl.DateTimeFormat('en-GB', { hour: '2-digit', hourCycle: 'h23', timeZone: S.zone }).format(now));
  return (hr < 12 ? 'Good morning' : hr < 18 ? 'Good afternoon' : 'Good evening') + (S.profile && S.profile.name ? ', ' + S.profile.name : '') + '.';
}
function renderGreet() {
  const el = $('#greet'); if (!el) return;
  const show = S.tab === 'chat' && S.order.length === 0 && !!S.profile;
  if (!show) { if (!el.hidden) { el.hidden = true; el.replaceChildren(); } return; }
  const date = new Intl.DateTimeFormat([], { weekday: 'long', day: 'numeric', month: 'long', timeZone: S.zone }).format(new Date());
  const ch = S.channel;
  el.hidden = false;
  el.replaceChildren(h('div', { class: 'd', text: ch ? (ch.icon ? ch.icon + ' ' : '') + ch.title : date }), h('h2', { text: ch ? (ch.purpose || 'A channel for ' + ch.title) : greetLine() }));
}

// ---------- channels ----------
// A channel is a conversation kept for one piece of work: a name, an icon, a colour and what it is for.
const CHAN_COLORS = ['brass', 'info', 'ok', 'coral', 'plum', 'slate'];
function channelForm() {
  closeSheetBody();
  const body = $('#sheet-body');
  let color = 'brass';
  const name = h('input', { type: 'text', maxlength: '40', placeholder: 'Wholesale orders', autocomplete: 'off' });
  const iconIn = h('input', { type: 'text', maxlength: '8', placeholder: '📦', autocomplete: 'off' });
  const why = h('textarea', { maxlength: '240', placeholder: 'What is it for? For example: quotes, stock and shipping for shop orders.' });
  const sw = h('div', { class: 'swatches' }, CHAN_COLORS.map((c) => h('button', { type: 'button', class: 'chan ' + c, 'aria-label': c, 'aria-pressed': c === color ? 'true' : 'false', onclick: () => { color = c; for (const b of sw.children) b.setAttribute('aria-pressed', b.classList.contains(c) ? 'true' : 'false'); } })));
  const create = h('button', { class: 'btn primary', type: 'button', text: 'Create channel' });
  create.addEventListener('click', async () => {
    if (!name.value.trim()) { toast('Give the channel a name.'); return; }
    create.disabled = true;
    try { await api('/api/chats', { method: 'POST', body: { channel: { name: name.value, icon: iconIn.value, color, purpose: why.value } } }); }
    catch (e) { failed(e); create.disabled = false; return; }
    closeSheet();
    await loadState(); S.pinned = true; toBottom();
    const purpose = why.value.trim();
    sendText((purpose ? 'This channel is for: ' + purpose : 'This channel is called "' + name.value.trim() + '".') + ' Keep the work here about that. Say hello in a line or two, and offer three things you could start on.');
  });
  body.replaceChildren(h('div', { class: 'card chan-form' }, h('h2', null, 'New channel'),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Name' }), name),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Icon (an emoji or a couple of letters)' }), iconIn),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Colour' }), sw),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'What it is for' }), why),
    h('div', { class: 'btn-row' }, create, h('button', { class: 'btn', type: 'button', text: 'Back', onclick: openSheet }))));
  name.focus();
}
function closeSheetBody() { $('#sheet-body').replaceChildren(); }


// ---------- suggestions: what it proposes ----------
// The agent leaves suggestions (the morning brief does, daily) and each waits for a tap: Start runs it as a background
// task, which can read, draft and write but cannot send, pay or delete, and Hide drops it for good. The newest one
// waits above the message box; all of them are under Up next on the Tasks screen.
function sourceNote(sources) {
  const src = (sources || [])[0];
  if (!src) return null;
  const u = String(src.url || '');
  if (u.startsWith('mail:')) return 'From mail #' + u.slice(5);
  if (u.startsWith('calendar:')) return 'From calendar ' + u.slice(9);
  if (/^https:\/\//.test(u)) { try { return 'From ' + new URL(u).hostname; } catch { return null; } }
  return null;
}
async function actOnSuggestion(body, done) {
  try {
    const d = await api('/api/suggestions', { method: 'POST', body });
    S.suggestions = d.suggestions || []; S.suggestion = S.suggestions[0] || null;
    if (d.started) toast('Started: ' + d.started + '. It shows under Tasks, and its result will come to this chat.'); else if (done) toast(done);
  } catch (e) { failed(e); }
  renderSuggest(); if (S.tab === 'agents') renderAgentsPage();
}
function suggestButtons(sg) {
  return [sg.startable ? h('button', { class: 'btn small primary', type: 'button', text: 'Start', title: 'Run it as a background task. It cannot send, pay or delete.', onclick: () => actOnSuggestion({ start: sg.id }) }) : null,
    h('button', { class: 'btn small', type: 'button', text: 'Hide', onclick: () => actOnSuggestion({ hide: sg.id }, 'Hidden.') })];
}
function renderSuggest() {
  const el = $('#suggest'); if (!el) return;
  const sg = S.suggestion;
  const show = !!sg && S.tab === 'chat' && !working() && !$('#input').value.trim();
  if (!show) { if (!el.hidden) { el.hidden = true; el.replaceChildren(); } return; }
  const sig = sg.id + '|' + sg.title;
  if (!el.hidden && el.dataset.sig === sig) return;
  el.hidden = false; el.dataset.sig = sig;
  el.replaceChildren(h('div', { class: 'suggest-card' }, h('span', { class: 'sg-tag', text: 'SUGGESTED' }),
    h('span', { class: 'grow' }, h('span', { class: 't', text: sg.title }), sg.body ? h('span', { class: 's', text: sg.body }) : null),
    h('span', { class: 'acts' }, suggestButtons(sg))));
}
function suggestionsCard() {
  const list = S.suggestions || [];
  if (!list.length) return null;
  const rows = h('div', { class: 'rows' });
  for (const sg of list) {
    const note = sourceNote(sg.sources);
    rows.append(h('div', { class: 'row sug-row' },
      h('span', { class: 'grow' }, h('span', { class: 't', text: sg.title }), sg.body ? h('span', { class: 's', text: sg.body }) : null, note ? h('span', { class: 's why', text: note + ' · ' + ago(sg.at) }) : null),
      h('span', { class: 'acts keep' }, suggestButtons(sg))));
  }
  return h('div', { class: 'card' }, h('h2', null, 'Suggested for you', h('small', { text: list.length + (list.length === 1 ? ' idea' : ' ideas') })),
    h('div', { class: 'note', text: 'Start runs one as a background task. It can read, draft and write, but not send, pay or delete. Hide drops it for good.' }), rows);
}
async function loadSuggestions() {
  try { const d = await api('/api/suggestions'); S.suggestions = d.suggestions || []; S.suggestion = S.suggestions[0] || null; } catch (e) { if (e instanceof AuthError) return; }
  renderSuggest(); if (S.tab === 'agents') renderAgentsPage();
}


// ---------- taking over the browser, when the agent asks ----------
// The agent calls browser_handoff when a site needs a person: a sign-in, a code sent to a phone, a human check. A card
// says why with a button that opens the tab, and while the tab is open a bar stays on it with the way back: when the
// user taps "I'm done" the agent carries on at once, with no message to write.
const HANDOFF_STATE = { done: ['ok', 'You did it'], skipped: ['quiet', 'You skipped it'], replied: ['quiet', 'You answered in the chat'], expired: ['quiet', 'No longer waiting'] };
async function answerHandoff(m, action, btns) {
  btns.forEach((b) => { b.disabled = true; });
  try { await api('/api/handoff', { method: 'POST', body: { token: m.token, action } }); return true; }
  catch (e) { if (!(e instanceof AuthError)) toast(e.message); btns.forEach((b) => { b.disabled = false; }); return false; }
}
function openHandoffTab(m) { COMPUTER.want = m && m.url ? hostOf(m.url) : ''; openComputer('browser'); }
function handoffCard(m) {
  const pending = m.state === 'pending';
  const browserPage = !!m.url; // a page to take over; without one it is an action the user's rules say they do themselves
  const host = m.url ? hostOf(m.url) : '';
  const card = h('div', { class: 'ask handoff' + (pending ? '' : ' done') });
  card.append(h('div', { class: 'ask-head' }, h('span', { class: 'ask-icon' }, icon(browserPage ? 'eye' : 'shield')), h('span', { class: 'ask-title', text: browserPage ? 'Needs you in the browser' : 'Needs you' }), pending && h('span', { class: 'pill brass', text: 'WAITING' })));
  card.append(h('div', { class: 'ask-why', text: m.text + (host ? ' · ' + host : '') }));
  if (pending) {
    card.append(h('div', { class: 'note', text: browserPage ? 'Open the page, do it yourself, then say you are done. What you type there is not shown to the agent.' : 'Your rules say you do this kind of thing yourself. Do it, then tell the agent. Change the rule under Settings, Permissions.' }));
    const btns = [];
    const mk = (label, cls, fn) => { const b = h('button', { class: 'btn ' + cls, type: 'button', text: label, onclick: fn }); btns.push(b); return b; };
    card.append(h('div', { class: 'btn-row' },
      mk('Skip', '', () => answerHandoff(m, 'skip', btns)),
      browserPage ? mk('Open browser', 'primary', () => openHandoffTab(m)) : null,
      mk(browserPage ? 'I’m done' : 'I did it', browserPage ? '' : 'primary', async () => { if (await answerHandoff(m, 'done', btns)) { toast('Carrying on.'); } })));
  } else {
    const v = HANDOFF_STATE[m.state] || ['quiet', m.state];
    card.append(h('div', { class: 'verdict ' + v[0] }, icon(v[0] === 'ok' ? 'check' : 'info'), v[1]));
    if (m.state === 'done' && browserPage) card.append(h('div', { class: 'field-note', text: 'The sign-in stays in the agent’s browser, so it can use this site until the site ends it. To let it sign in again by itself, save the login under Settings, Connections.' }));
  }
  return card;
}
// The bar kept on the browser panel while the agent waits: where it is, and the one tap that sends the user back.
function handoffBar() {
  const m = pendingHandoffs().find((x) => x.url); // only a request about a page belongs on the browser panel
  if (!m) return null;
  const btns = [];
  const done = h('button', { class: 'btn primary', type: 'button', text: 'I’m done, continue', onclick: async () => { if (await answerHandoff(m, 'done', btns)) { closePanel(); location.hash = '#chat'; toast('Carrying on.'); } } });
  const skip = h('button', { class: 'btn', type: 'button', text: 'Skip', onclick: async () => { if (await answerHandoff(m, 'skip', btns)) { closePanel(); location.hash = '#chat'; } } });
  btns.push(done, skip);
  return h('div', { class: 'handoff-bar' }, h('span', { class: 'grow' }, h('b', { text: 'The agent is waiting for you' }), h('span', { class: 's', text: m.text })), skip, done);
}


// ---------- rules: what the agent may do without asking ----------
// One setting per kind of action. "Default" is how Talaria always behaved; the others are rules that apply to the next
// thing the agent does, at once, with no restart. "I'll do it myself" makes the agent ask you to do it instead of
// doing it, and wait.
const MODE_LABEL = { default: 'Default', allow: 'Just do it', ask: 'Ask me first', handoff: 'I’ll do it myself', deny: 'Never' };
const MODE_HELP = {
  default: 'How Talaria behaves without a rule: it asks for what is risky and does the rest.',
  allow: 'It does this without asking, every time, including when you are away.',
  ask: 'It asks you first, every time, and waits for your answer.',
  handoff: 'It does not do this. It asks you to, with what to do, and waits until you say you have.',
  deny: 'It is never allowed to do this, whoever asks.',
};
function rulesCard() {
  const r = S.rules;
  if (!r || !(r.categories || []).length) return null;
  const rows = h('div', { class: 'rows' });
  for (const c of r.categories) {
    const sel = h('select', { class: 'rule-select', 'aria-label': c.title });
    for (const m of r.modes) sel.append(h('option', { value: m, text: MODE_LABEL[m] || m }));
    if (c.mixed) { const o = h('option', { value: '', text: 'Mixed (set by hand)', disabled: '' }); sel.prepend(o); sel.value = ''; } else sel.value = c.mode;
    const help = !c.mixed && c.mode === 'default' ? null : h('span', { class: 's', text: c.mixed ? 'Its tools have different rules in the config file. Pick a mode to make them all the same.' : MODE_HELP[c.mode] });
    sel.addEventListener('change', async () => {
      const mode = sel.value;
      if (mode === 'allow' && c.risky && !confirm('"' + c.title + '" would happen without asking, even when you are away. Are you sure?')) { sel.value = c.mixed ? '' : c.mode; return; }
      sel.disabled = true;
      try {
        const d = await api('/api/rules', { method: 'POST', body: { category: c.id, mode } });
        S.rules = d.rules;
        toast(d.restart_needed ? 'Saved. It applies after Talaria restarts.' : 'Saved. It applies from the next thing the agent does.');
      } catch (e) { failed(e); }
      renderSettings();
    });
    rows.append(h('div', { class: 'row rule-row' }, h('span', { class: 'grow' }, h('span', { class: 't', text: c.title }), h('span', { class: 's', text: c.detail }), help), sel));
  }
  const other = Object.entries(r.other || {});
  return h('div', { class: 'card' }, h('h2', null, 'Rules for each kind of action'),
    h('div', { class: 'field-note', text: 'These apply to every chat, background task and scheduled job. "Never" and "I’ll do it myself" cannot be undone by the agent, and a rule you set here is kept even after a restart.' }), rows,
    other.length ? h('div', { class: 'field-note', text: 'Also set by hand in the config file: ' + other.map(([k, v]) => k + ' is ' + v).join('; ') + '.' }) : null);
}


// ---------- recipes: ready-made jobs ----------
// A recipe is a stored instruction with a time and a blank or two to fill in. Adding one makes an ordinary scheduled job
// (or a page watch), shown under Up next like any other, and what it will ask the agent is shown in full before it is
// added. It reads, drafts and writes pages, and cannot send, post, pay or delete: nobody is there to approve it.
async function loadRecipes() {
  try { S.recipes = await api('/api/recipes'); } catch (e) { if (!(e instanceof AuthError)) toast(e.message); }
  return S.recipes;
}
function recipesEntryCard() {
  const r = S.recipes;
  if (!r || !r.available) return null;
  const added = (r.recipes || []).filter((x) => x.added).length;
  return h('div', { class: 'card' }, h('h2', null, 'Recipes', h('small', { text: added ? added + ' set up' : (r.recipes || []).length + ' ready-made' })),
    h('div', { class: 'field-note', text: 'Ready-made jobs: an evening wrap-up, meeting prep, a receipts table, a price watch. Each is a scheduled job you can see, move and remove.' }),
    h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Browse recipes', onclick: openRecipes })));
}
async function openRecipes() {
  const body = openPanel('Recipes', 'Ready-made jobs you can add with a tap');
  body.className = 'panel-body recipes';
  body.replaceChildren(h('div', { class: 'skeleton' }));
  await loadRecipes();
  S.recipeGroup = S.recipeGroup || 'All';
  recipeList(body);
}
function recipeStatus(x) {
  if (x.added) return 'Set up' + (x.when ? ' · ' + x.days + ' at ' + x.added.at : '');
  if (!x.ready) return 'Needs ' + x.missing.join(' and ');
  return x.kind === 'watch' ? 'Watches a page' : x.days + ' at ' + x.when;
}
function recipeList(body) {
  const r = S.recipes;
  if (!r || !r.available) { body.replaceChildren(h('div', { class: 'card empty', text: 'Recipes are not set up here.' })); return; }
  const groups = ['All', ...(r.groups || [])];
  const chips = h('div', { class: 'chips', role: 'group', 'aria-label': 'Group' }, groups.map((g) =>
    h('button', { type: 'button', 'aria-pressed': g === S.recipeGroup ? 'true' : 'false', text: g, onclick: () => { S.recipeGroup = g; recipeList(body); } })));
  const rows = h('div', { class: 'rows' });
  for (const x of (r.recipes || []).filter((y) => S.recipeGroup === 'All' || y.group === S.recipeGroup)) {
    rows.append(h('button', { class: 'row recipe-row', type: 'button', onclick: () => recipeDetail(body, x.id) },
      h('span', { class: 'grow' }, h('span', { class: 't', text: x.title }), h('span', { class: 's', text: x.summary }), h('span', { class: 's recipe-status' + (x.added ? ' on' : x.ready ? '' : ' off'), text: recipeStatus(x) })),
      x.added ? h('span', { class: 'pill ok', text: 'ADDED' }) : icon('chev')));
  }
  body.replaceChildren(chips, rows, h('div', { class: 'field-note', text: 'A recipe runs by itself, with no one to approve anything, so it can read, draft and make pages but cannot send, post, pay or delete. You see what it will do before you add it.' }));
}
function recipeDetail(body, id, done) {
  const x = ((S.recipes || {}).recipes || []).find((y) => y.id === id);
  if (!x) { recipeList(body); return; }
  const values = { ...((x.added && x.added.values) || {}) }; // what was filled in when it was added, shown again
  const fields = (x.params || []).map((p) => {
    const input = h('input', { type: p.kind === 'number' ? 'text' : p.kind === 'url' ? 'url' : 'text', inputmode: p.kind === 'number' ? 'decimal' : null, placeholder: p.placeholder || '', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false' });
    input.value = values[p.id] || '';
    input.addEventListener('input', () => { values[p.id] = input.value; });
    return h('div', { class: 'field' }, h('label', { class: 'field-label', text: p.label }), input);
  });
  const at = x.kind === 'schedule' ? h('input', { type: 'time', value: (x.added && x.added.at) || x.when, step: '300' }) : null;
  const note = h('div', { class: 'recipe-note', hidden: '' });
  const say = (text, bad) => { note.hidden = false; note.className = 'recipe-note' + (bad ? ' bad' : ' ok'); note.textContent = text; };
  const send = async (action) => {
    const btns = [...body.querySelectorAll('button.act')]; btns.forEach((b) => { b.disabled = true; });
    try {
      const d = await api('/api/recipes', { method: 'POST', body: { action, id: x.id, values, at: at ? at.value : '' } });
      S.recipes = { ...S.recipes, recipes: d.recipes, groups: d.groups, available: d.available };
      if (action === 'remove') { toast('Removed.'); recipeList(body); return; }
      recipeDetail(body, x.id, d.message);
    } catch (e) { failed(e); say(e.message, true); btns.forEach((b) => { b.disabled = !x.ready; }); }
  };
  const act = (label, cls, action, always) => h('button', { class: 'btn act ' + cls, type: 'button', text: label, disabled: x.ready || always ? null : '', onclick: () => send(action) });
  const buttons = [x.added ? act('Save changes', 'primary', 'add') : act('Add', 'primary', 'add'),
    x.kind === 'schedule' ? act('Try it now', '', 'now') : null,
    x.added ? act('Remove', '', 'remove', true) : null];
  body.replaceChildren(
    h('button', { class: 'btn small', type: 'button', text: '‹ All recipes', onclick: () => recipeList(body) }),
    h('div', { class: 'card' }, h('h2', null, x.title, h('small', { text: x.group })), h('div', { class: 'field-note', text: x.summary }),
      x.ready ? null : h('div', { class: 'recipe-note bad', text: 'This needs ' + x.missing.join(' and ') + ' first.' }, ' ', h('a', { href: '#settings/setup', onclick: () => closePanel(), text: 'Open Setup' })),
      at ? h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Runs ' + x.days + ' at' }), at) : null,
      ...fields,
      h('details', { class: 'recipe-prompt' }, h('summary', { text: 'What it will do, in full' }), h('pre', { text: x.prompt })),
      done ? h('div', { class: 'recipe-note ok', text: done }) : null, note,
      h('div', { class: 'btn-row' }, ...buttons.filter(Boolean))));
}


// ---------- the model routine jobs use ----------
// Scheduled prompts (reminders, the morning brief, recipes) that name no model run on this one, so routine work uses a
// cheaper model than the chat does. Automatic picks a profile marked cheap, if there is one.
function routineCard(s) {
  const ps = (s.profiles || []).filter((p) => p.available);
  if (ps.length < 2) return null; // with one model there is nothing to choose between
  const sel = h('select', { class: 'rule-select', 'aria-label': 'Model for routine jobs' },
    h('option', { value: '', text: 'Automatic' }), h('option', { value: 'default', text: 'Same as the chat' }), ps.map((p) => h('option', { value: p.name, text: p.name + (p.model ? ' (' + p.model + ')' : '') })));
  sel.value = s.routine_profile || '';
  sel.addEventListener('change', async () => {
    sel.disabled = true;
    try { await api('/api/settings', { method: 'POST', body: { routine_profile: sel.value } }); toast('Saved. Routine jobs use it from their next run.'); }
    catch (e) { failed(e); }
    loadSettings();
  });
  const using = s.routine_using ? 'Routine jobs run on ' + s.routine_using + '.' : 'Routine jobs run on the same model as the chat.';
  return h('div', { class: 'card' }, h('h2', null, 'Routine jobs'),
    h('div', { class: 'field-note', text: 'Reminders, the morning brief and recipes run by themselves, and rarely need your strongest model. ' + using + ' A job that names its own model keeps it, and background tasks you start use the chat’s model.' }), sel);
}

// ---------- your own test questions ----------
// A few questions you really ask, and what a good answer must contain. Run on a model, they give a number (8 of 10) and a
// list of what it missed, so a new model can be tried before it is trusted with real work.
function testQuestionsCard(s) {
  const card = h('div', { class: 'card' }, h('h2', null, 'Your test questions'),
    h('div', { class: 'field-note', text: 'Write a few questions you actually ask, and what a good answer must contain. Run them on any model to see how it does before you trust it with real work. A run costs a few small requests.' }));
  const body = h('div');
  card.append(body);
  let timer = null;
  const load = async () => {
    let r;
    try { r = await api('/api/evals'); } catch (e) { failed(e); return; }
    clearTimeout(timer);
    if (r.running) timer = setTimeout(load, 2500);
    const post = async (b) => { try { await api('/api/evals', { method: 'POST', body: b }); } catch (e) { failed(e); } load(); };
    const list = h('div', { class: 'rows' });
    for (const c of r.cases) {
      const checks = [c.expect && c.expect.length ? 'must include ' + c.expect.join(', ') : '', c.avoid && c.avoid.length ? 'must not say ' + c.avoid.join(', ') : '', c.rubric ? 'judged: ' + c.rubric : ''].filter(Boolean).join(' · ');
      list.append(h('div', { class: 'row' }, h('span', { class: 'grow' }, h('span', { class: 't', text: c.prompt }), h('span', { class: 's', text: checks || 'nothing to check: shown, not scored' })),
        h('button', { class: 'btn small danger', type: 'button', text: 'Delete', onclick: () => post({ delete: c.id }) })));
    }
    const q = h('textarea', { rows: '2', maxlength: '2000', placeholder: 'A question you ask', 'aria-label': 'A question you ask' });
    const exp = h('input', { type: 'text', placeholder: 'The answer must include (commas between several)', 'aria-label': 'The answer must include' });
    const avoid = h('input', { type: 'text', placeholder: 'It must not say (optional)', 'aria-label': 'It must not say' });
    const split = (v) => v.split(/[,\n]/).map((x) => x.trim()).filter(Boolean);
    const add = h('button', { class: 'btn primary', type: 'button', text: 'Add question', onclick: () => { if (q.value.trim()) post({ add: { prompt: q.value, expect: split(exp.value), avoid: split(avoid.value) } }); } });
    const runs = h('div', { class: 'rows' });
    if (r.cases.length) {
      for (const p of r.profiles) {
        const last = r.runs.find((x) => x.profile === p);
        runs.append(h('div', { class: 'row' }, h('span', { class: 'grow' }, h('span', { class: 't', text: p }),
          h('span', { class: 's', text: last ? (last.counted ? last.passed + ' of ' + last.counted + ' · ' + (last.avgMs / 1000).toFixed(1) + 's on average' : 'ran, nothing to score') : 'not tested yet' })),
          last ? h('button', { class: 'btn small', type: 'button', text: 'Details', onclick: () => alert(last.results.map((x) => (x.unchecked ? '– ' : x.pass ? '✓ ' : '✗ ') + x.prompt + (x.missed && x.missed.length ? '\n    ' + x.missed.join('\n    ') : '')).join('\n\n')) }) : null,
          h('button', { class: 'btn small', type: 'button', text: 'Run', disabled: r.running ? '' : null, onclick: () => post({ run: p }) })));
      }
    }
    fill(body, 
      r.cases.length ? list : h('div', { class: 'field-note', text: 'No questions yet.' }),
      h('div', { class: 'field' }, q, exp, avoid),
      h('div', { class: 'btn-row' }, add),
      r.cases.length ? h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'How each model did' }), runs) : null,
      r.running ? h('div', { class: 'field-note', role: 'status', text: 'Testing ' + r.running + '… ' + r.done + ' of ' + r.total }) : null,
      r.failed ? h('div', { class: 'note', text: r.failed }) : null);
  };
  load();
  return card;
}

// ---------- search your own files and notes ----------
function docsCard() {
  const card = h('div', { class: 'card' }, h('h2', null, 'Search my files and notes'),
    h('div', { class: 'field-note', text: 'Talaria can search the files it keeps, its notes about you, and folders on this machine that you name, when you ask about them. It keeps a plain text index on disk (no memory cost) and only reads. Places that hold secrets are never indexed.' }));
  const body = h('div');
  card.append(body);
  const load = async () => {
    let r;
    try { r = await api('/api/docs'); } catch (e) { failed(e); return; }
    if (!r.enabled) { body.replaceChildren(h('div', { class: 'field-note', text: 'Search is switched off on this server.' })); return; }
    const save = async (b) => { try { await api('/api/docs', { method: 'POST', body: b }); } catch (e) { failed(e); } load(); };
    const input = h('input', { type: 'text', placeholder: '/home/you/Notes', 'aria-label': 'A folder on this machine', autocomplete: 'off' });
    const rows = h('div', { class: 'rows' });
    for (const f of r.folders) rows.append(h('div', { class: 'row' }, h('span', { class: 'grow', text: f }), h('button', { class: 'btn small danger', type: 'button', text: 'Remove', onclick: () => save({ folders: r.folders.filter((x) => x !== f) }) })));
    const st = r.status || {};
    body.replaceChildren(
      h('div', { class: 'field-note', text: (st.files || 0) + ' files kept · ' + (st.folders || 0) + ' in your folders · notes ' + (st.notes ? 'yes' : 'none yet') + (st.skipped ? ' · ' + st.skipped + ' left out' : '') }),
      st.error ? h('div', { class: 'note', text: st.error }) : null,
      r.folders.length ? rows : h('div', { class: 'field-note', text: 'No folders added.' }),
      h('div', { class: 'field' }, input,
        h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Add folder', onclick: () => { if (input.value.trim()) save({ folders: [...r.folders, input.value.trim()] }); } }),
          h('button', { class: 'btn', type: 'button', text: 'Look again now', onclick: () => save({ reindex: true }) }))));
  };
  load();
  return card;
}

// ---------- how a model is chosen for each message ----------
// The keyword rules always apply. Smart routing adds a small model that labels each message; learning counts how replies
// were received (thumbs, a retry, a correction, carrying on) and lets a clearly better model take over for that kind.
// ---------- what the models cost ----------
// Tokens by model, agent and kind of work, and dollars where the owner has said what a model costs. Prices are their
// own figures per profile (dollars for a million tokens); nothing here asks a service for them.
function usageCard() {
  const card = h('div', { class: 'card' }, h('h2', null, 'What the models cost'));
  const body = h('div');
  card.append(body);
  let days = 7;
  const money = (f) => (f === 0 ? '$0' : f < 0.01 ? 'under $0.01' : f < 10 ? '$' + f.toFixed(2) : '$' + Math.round(f));
  const toks = (n) => (n >= 1e6 ? (n / 1e6).toFixed(1) + 'M' : n >= 1e4 ? Math.round(n / 1e3) + 'k' : n >= 1e3 ? (n / 1e3).toFixed(1) + 'k' : String(n));
  const load = async () => {
    let r;
    try { r = await api('/api/usage?days=' + days); } catch (e) { failed(e); return; }
    if (!r.available) { card.remove(); return; }
    const rep = r.report;
    const seg = h('div', { class: 'seg inner', role: 'tablist' }, [[1, 'Today'], [7, 'Week'], [30, 'Month']].map(([d, label]) =>
      h('button', { type: 'button', role: 'tab', 'aria-selected': String(d === days), text: label, onclick: () => { days = d; load(); } })));
    const max = Math.max(1, ...rep.per_day.map((x) => x.tokens));
    // Heights are set on the element, not as a style attribute: the page's content security policy allows no inline styles.
    const bars = h('div', { class: 'usage-bars', role: 'img', 'aria-label': 'Tokens per day' }, rep.per_day.map((x) => {
      const bar = h('span', { class: 'usage-bar', title: x.date + ': ' + toks(x.tokens) + ' tokens' });
      bar.style.height = Math.max(2, Math.round(x.tokens / max * 100)) + '%';
      return bar;
    }));
    const table = (title, ls) => {
      if (!ls.length || (ls.length === 1 && ls[0].name === 'other')) return null;
      const rows = h('div', { class: 'rows' });
      for (const l of ls.slice(0, 6)) {
        rows.append(h('div', { class: 'row' }, h('span', { class: 'grow' }, h('span', { class: 't', text: l.name }),
          h('span', { class: 's', text: l.totals.calls + (l.totals.calls === 1 ? ' request · ' : ' requests · ') + toks(l.totals.in) + ' in · ' + toks(l.totals.out) + ' out' })),
          h('span', { class: 's', text: l.priced ? money(l.cost) : 'no price' })));
      }
      return h('div', { class: 'field' }, h('span', { class: 'field-label', text: title }), rows);
    };
    const price = h('div', { class: 'rows' });
    for (const p of r.prices) {
      const inp = h('input', { type: 'number', min: '0', step: 'any', inputmode: 'decimal', placeholder: 'in', 'aria-label': p.profile + ' dollars per million tokens in', value: p.price_in == null ? '' : String(p.price_in) });
      const out = h('input', { type: 'number', min: '0', step: 'any', inputmode: 'decimal', placeholder: 'out', 'aria-label': p.profile + ' dollars per million tokens out', value: p.price_out == null ? '' : String(p.price_out) });
      const num = (v) => (v.trim() === '' ? null : Number(v));
      price.append(h('div', { class: 'row' }, h('span', { class: 'grow' }, h('span', { class: 't', text: p.profile }), h('span', { class: 's', text: p.model || '' })), inp, out,
        h('button', { class: 'btn small', type: 'button', text: 'Save', onclick: async () => {
          try { await api('/api/usage', { method: 'POST', body: { profile: p.profile, price_in: num(inp.value), price_out: num(out.value) } }); } catch (e) { failed(e); }
          load();
        } })));
    }
    fill(body, 
      seg,
      spendBox(r.spend),
      parallelBox(r.parallel),
      h('div', { class: 'field-note', role: 'status', text: r.summary }),
      rep.total.totals.calls ? bars : null,
      table('By model', rep.by_model), table('By kind of work', rep.by_kind), table('By agent', rep.by_agent), table('By who asked', rep.by_source),
      h('details', null, h('summary', { text: 'What each model costs (dollars for a million tokens, in and out)' }),
        h('div', { class: 'field-note', text: "Your own figures, from the service's price list. Without them a model is counted in tokens only." }), price));
  };
  // parallelBox sets how much background work runs at once: more gets more done, and takes more memory and money.
  const parallelBox = (pl) => {
    if (!pl) return null;
    const pick = h('select', { class: 'rule-select', 'aria-label': 'Background work at once' },
      Array.from({ length: pl.max }, (_, i) => h('option', { value: String(i + 1), text: String(i + 1) + (i + 1 === pl.default ? ' (default)' : '') })));
    pick.value = String(pl.now);
    const note = h('div', { class: 'field-note', role: 'status' });
    pick.onchange = async () => {
      try {
        await api('/api/usage/parallel', { method: 'POST', body: { n: Number(pick.value) } });
        note.textContent = 'Saved: up to ' + pick.value + ' at once, from now on.';
      } catch (e) { failed(e); pick.value = String(pl.now); }
    };
    return h('div', null,
      h('label', { class: 'field' }, h('span', { class: 'field-label', text: 'Background work at once' }), pick),
      h('div', { class: 'field-note', text: "How many scheduled jobs, tasks and project cards (with staff planning, reports and chat answers) run at the same time. Each is a whole agent at work, so more gets more done at once but takes more memory and spends faster. A project runs no more than this, whatever it is set to." }),
      note);
  };
  // spendBox is where spending stands against the limits, and the two fields that set them.
  const spendBox = (sp) => {
    if (!sp) return null;
    const limitNote = (spent, limit) => (limit > 0 ? money(spent) + ' of ' + money(limit) : money(spent) + ', no limit');
    const field = (label, v) => h('input', { type: 'number', min: '0', step: 'any', inputmode: 'decimal', placeholder: 'No limit', 'aria-label': label, value: v > 0 ? String(v) : '' });
    const day = field('Dollars a day', sp.day_limit), month = field('Dollars a month', sp.month_limit);
    const num = (el) => (el.value.trim() === '' ? 0 : Number(el.value));
    const status = sp.paused
      ? h('div', { class: 'verdict bad', role: 'alert', text: 'Background work is paused: ' + sp.reason + '. It resumes ' + new Date(sp.until).toLocaleString([], { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }) + '. Your own chats still work.' })
      : null;
    const unpriced = (sp.unpriced || []).length
      ? h('div', { class: 'field-note', text: 'No price is set for ' + sp.unpriced.join(', ') + ', so it does not count toward the limit. Set one below.' })
      : null;
    const save = h('button', { class: 'btn primary', type: 'button', text: 'Save limits', onclick: async () => {
      try { await api('/api/usage/limits', { method: 'POST', body: { day: num(day), month: num(month) } }); } catch (e) { failed(e); }
      load();
    } });
    return h('div', null,
      h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Spending limit' }), status),
      h('label', { class: 'field' }, h('span', { class: 'field-label', text: 'A day · today ' + limitNote(sp.day, sp.day_limit) }), day),
      h('label', { class: 'field' }, h('span', { class: 'field-label', text: 'A month · this month ' + limitNote(sp.month, sp.month_limit) }), month),
      h('div', { class: 'field-note', text: 'In dollars, blank for none. Past a limit, scheduled jobs, tasks, goals and watches pause until the day or month ends; your own chats carry on. You get a notice at 80% and at the limit.' }),
      unpriced,
      h('div', { class: 'btn-row' }, save));
  };
  load();
  return card;
}

function routingCard(s) {
  if ((s.profiles || []).length < 2) return null;
  const card = h('div', { class: 'card' }, h('h2', null, 'How Talaria chooses a model'),
    h('div', { class: 'field-note', text: 'Each reply says which model wrote it and why. Thumbs and Try a stronger model teach it which model suits which kind of message.' }));
  const body = h('div');
  card.append(body);
  const load = async () => {
    let r;
    try { r = await api('/api/routing'); } catch (e) { failed(e); return; }
    const save = async (patch) => { try { await api('/api/routing', { method: 'POST', body: patch }); } catch (e) { failed(e); } load(); };
    const check = (label, note, on, key) => {
      const box = h('input', { type: 'checkbox', checked: on ? '' : null });
      box.checked = on;
      box.addEventListener('change', () => save({ [key]: box.checked }));
      return h('div', { class: 'field' }, h('label', { class: 'check' }, box, ' ' + label), h('div', { class: 'field-note', text: note }));
    };
    const sel = h('select', { class: 'rule-select', 'aria-label': 'Model that labels messages' },
      h('option', { value: '', text: 'Automatic (a cheap one)' }), r.profiles.map((n) => h('option', { value: n, text: n })));
    sel.value = r.profile || '';
    sel.addEventListener('change', () => save({ profile: sel.value }));
    const rows = h('div', { class: 'rows' });
    for (const x of r.rows) {
      rows.append(h('div', { class: 'row' }, h('span', { class: 'grow' },
        h('span', { class: 't', text: x.kind + ' → ' + x.profile }),
        h('span', { class: 's', text: [x.Up && x.Up + ' good', x.Down && x.Down + ' poor', x.Retry && x.Retry + ' sent back', x.Correction && x.Correction + ' corrected', x.Continue && x.Continue + ' carried on'].filter(Boolean).join(' · ') + ' · score ' + x.score.toFixed(2) }))));
    }
    const reset = h('button', { class: 'btn', type: 'button', text: 'Forget what it learned', onclick: () => { if (confirm('Forget how replies were received? The router goes back to its rules.')) save({ reset: true }); } });
    fill(body, 
      check('Smart routing', 'A small model labels each message when the keywords are not sure. It adds a wait of up to a couple of seconds before the first reply, and the rules take over if it is slow.', r.smart, 'smart'),
      r.smart ? h('div', { class: 'field' }, h('label', { class: 'field-label', text: 'Model that labels messages' }), sel) : null,
      check('Learn from how replies are received', 'Counts thumbs, retries, corrections and carrying on, and lets a model that has clearly done better on a kind of message take over for it.', r.learn, 'learn'),
      r.rows.length ? h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'What it has learned so far' }), rows, h('div', { class: 'btn-row' }, reset)) : h('div', { class: 'field-note', text: 'Nothing learned yet.' }));
  };
  load();
  return card;
}

// ---------- when a model is not working ----------
// An ordered list of the profiles tried when a model is down, out of credit, rate limited, or has a key the service
// refused. It applies to every model: a task given to any profile moves on to the next one down this list, and a model
// that just failed is left alone for a few minutes so the next request does not wait on it again.
function fallbackCard(s) {
  const all = (s.profiles || []);
  if (all.length < 2) return null; // a second model is what there is to fall back to
  const order = (s.fallback_order || []).filter((n) => all.some((p) => p.name === n));
  const save = async (next) => {
    try { await api('/api/settings', { method: 'POST', body: { fallback_order: next } }); toast('Saved. It applies from the next message.'); }
    catch (e) { failed(e); }
    loadSettings();
  };
  const rows = h('div', { class: 'rows' });
  order.forEach((n, i) => {
    const p = all.find((x) => x.name === n);
    rows.append(h('div', { class: 'row' },
      h('span', { class: 'grow' }, h('span', { class: 't', text: (i + 1) + '. ' + n }), h('span', { class: 's', text: (p.model || '') + (p.failing ? ' · not working now: ' + p.failing : '') })),
      h('button', { class: 'btn small', type: 'button', text: '↑', 'aria-label': 'Move ' + n + ' up', disabled: i === 0 ? '' : null, onclick: () => { const x = order.slice(); [x[i - 1], x[i]] = [x[i], x[i - 1]]; save(x); } }),
      h('button', { class: 'btn small', type: 'button', text: '↓', 'aria-label': 'Move ' + n + ' down', disabled: i === order.length - 1 ? '' : null, onclick: () => { const x = order.slice(); [x[i + 1], x[i]] = [x[i], x[i + 1]]; save(x); } }),
      h('button', { class: 'btn small', type: 'button', text: 'Take out', onclick: () => save(order.filter((y) => y !== n)) })));
  });
  const addable = all.filter((p) => !order.includes(p.name));
  const sel = h('select', { class: 'rule-select', 'aria-label': 'Add a fallback model' }, h('option', { value: '', text: 'Add a model…' }), addable.map((p) => h('option', { value: p.name, text: p.name + (p.model ? ' (' + p.model + ')' : '') })));
  sel.addEventListener('change', () => { if (sel.value) save([...order, sel.value]); });
  return h('div', { class: 'card' }, h('h2', null, 'If a model stops working'),
    h('div', { class: 'field-note', text: 'When a model is down, rate limited, out of credit, or its key is refused, Talaria moves on to the next one here, for chats, background tasks and scheduled jobs alike. A model that just failed is left alone for a few minutes. The agent is told which are failing, and which to use for what.' }),
    order.length ? rows : h('div', { class: 'field-note', text: 'No fallbacks yet: a model that stops working just fails.' }),
    addable.length ? sel : null);
}

// ---------- voice notes ----------
// The microphone button records, turns the recording into a small mono 16 kHz WAV in the browser (every speech service
// takes that, whatever the phone records in), and the server turns it into words with the speech service chosen in
// Settings, Voice. The words land in the message box to check, or are sent at once if you chose that. Nothing is
// stored: not on the phone, not on the server. With no speech service the button uses the browser's own dictation,
// where it has one, as before.
const VOICE = { cur: null, busy: false, wired: false };
const SpeechRec = window.SpeechRecognition || window.webkitSpeechRecognition;
function voiceServer() { return !!(S.voice && S.voice.available && navigator.mediaDevices && navigator.mediaDevices.getUserMedia && window.MediaRecorder && (window.AudioContext || window.webkitAudioContext)); }
async function loadVoice() {
  try { S.voice = await api('/api/voice'); } catch (e) { if (e instanceof AuthError) return; }
  try { S.speak = await api('/api/speak'); } catch (e) { if (e instanceof AuthError) return; }
  initMic();
}
function initMic() {
  const mic = $('#mic'); if (!mic) return;
  mic.hidden = !(voiceServer() || SpeechRec);
  mic.setAttribute('aria-label', voiceServer() ? 'Record a voice note' : 'Dictate');
  if (VOICE.wired) return;
  VOICE.wired = true;
  let dictating = null;
  mic.addEventListener('click', () => {
    if (voiceServer()) { if (VOICE.busy) return; if (VOICE.cur) stopVoice(); else startVoice(); return; }
    if (!SpeechRec) return;
    if (dictating) { dictating.stop(); return; }
    const rec = dictating = new SpeechRec(); rec.lang = navigator.language; rec.interimResults = false; rec.continuous = false;
    mic.classList.add('live');
    rec.onresult = (e) => { input.value = (input.value + ' ' + [...e.results].map((r) => r[0].transcript).join(' ')).trim(); autosize(); renderChrome(); };
    rec.onend = rec.onerror = () => { dictating = null; mic.classList.remove('live'); };
    try { rec.start(); } catch { dictating = null; mic.classList.remove('live'); }
  });
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && VOICE.cur) cancelVoice(); });
}
function voiceClock(ms) { const s = Math.floor(ms / 1000); return Math.floor(s / 60) + ':' + String(s % 60).padStart(2, '0'); }
function voiceBar(content) {
  const bar = $('#voicebar'); if (!bar) return;
  if (!content) { bar.hidden = true; bar.replaceChildren(); return; }
  bar.hidden = false; bar.replaceChildren(content);
}
async function startVoice() {
  let stream;
  try { stream = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true } }); }
  catch (e) { toast(e && e.name === 'NotAllowedError' ? 'The microphone is blocked. Allow it for this site in the browser or phone settings.' : 'No microphone could be opened.'); return; }
  const chunks = [];
  const rec = new MediaRecorder(stream);
  const cur = VOICE.cur = { rec, stream, chunks, t0: Date.now(), cancelled: false, timer: 0 };
  rec.ondataavailable = (e) => { if (e.data && e.data.size) chunks.push(e.data); };
  rec.onstop = () => finishVoice(cur);
  const label = h('span', { class: 'grow', text: 'Recording 0:00' });
  voiceBar(h('div', { class: 'voice-row' }, h('span', { class: 'rec-dot', 'aria-hidden': 'true' }), label,
    h('button', { class: 'btn small', type: 'button', text: 'Cancel', onclick: cancelVoice }), h('button', { class: 'btn small primary', type: 'button', text: 'Done', onclick: stopVoice })));
  const max = ((S.voice && S.voice.max_seconds) || 120) * 1000;
  cur.timer = setInterval(() => {
    const ms = Date.now() - cur.t0;
    label.textContent = 'Recording ' + voiceClock(ms) + ' of ' + voiceClock(max);
    if (ms >= max) { toast('That is the longest a voice note can be.'); stopVoice(); }
  }, 250);
  $('#mic').classList.add('live'); $('#mic').setAttribute('aria-label', 'Stop recording');
  rec.start();
}
function endRecording(cur) {
  clearInterval(cur.timer);
  for (const t of cur.stream.getTracks()) t.stop(); // the microphone is released the moment recording ends
  $('#mic').classList.remove('live'); $('#mic').setAttribute('aria-label', 'Record a voice note');
}
function stopVoice() { const cur = VOICE.cur; if (!cur || cur.rec.state === 'inactive') return; cur.rec.stop(); }
function cancelVoice() { const cur = VOICE.cur; if (!cur) return; cur.cancelled = true; if (cur.rec.state !== 'inactive') cur.rec.stop(); else finishVoice(cur); }
async function finishVoice(cur) {
  if (VOICE.cur !== cur) return;
  endRecording(cur);
  VOICE.cur = null;
  if (cur.cancelled) { voiceBar(null); return; }
  VOICE.busy = true;
  voiceBar(h('div', { class: 'voice-row' }, icon('spin'), h('span', { class: 'grow', text: 'Turning your voice into text…' })));
  try {
    if (!cur.chunks.length) { toast('Nothing was recorded. Check that the microphone is working.'); return; }
    const wav = await blobToWav(new Blob(cur.chunks, { type: cur.rec.mimeType || 'audio/webm' }));
    if (wav.seconds < 0.4) { toast('That was too short to hear.'); return; }
    if (wav.peak < 0.01) { toast('I did not hear anything. Check that the microphone is working.'); return; }
    const d = await api('/api/transcribe', { method: 'POST', raw: true, body: wav.blob });
    const text = (d.text || '').trim();
    if (!text) { toast('No words were heard.'); return; }
    input.value = (input.value + ' ' + text).trim(); autosize(); renderChrome(); input.focus();
    if (S.voice && S.voice.auto_send) $('#composer').requestSubmit();
  } catch (e) { if (!(e instanceof AuthError)) toast(e.message || 'The voice note could not be turned into text.'); }
  finally { VOICE.busy = false; voiceBar(null); }
}
// A recording in whatever the browser makes (webm, mp4) becomes mono 16-bit 16 kHz PCM in a WAV: small, and the one
// format every speech service reads. peak is how loud it got, 0 to 1, so silence is not sent anywhere.
async function blobToWav(blob) {
  const AC = window.AudioContext || window.webkitAudioContext, OAC = window.OfflineAudioContext || window.webkitOfflineAudioContext;
  const ctx = new AC();
  let buf;
  try { const ab = await blob.arrayBuffer(); buf = await new Promise((ok, no) => ctx.decodeAudioData(ab, ok, no)); }
  catch { throw new Error('This browser could not read the recording.'); }
  finally { ctx.close && ctx.close(); }
  const rate = 16000, off = new OAC(1, Math.max(1, Math.ceil(buf.duration * rate)), rate);
  const src = off.createBufferSource(); src.buffer = buf; src.connect(off.destination); src.start();
  const out = await off.startRendering();
  return encodeWav(out.getChannelData(0), rate);
}
function encodeWav(samples, rate) {
  const n = samples.length, view = new DataView(new ArrayBuffer(44 + n * 2));
  const str = (o, t) => { for (let i = 0; i < t.length; i++) view.setUint8(o + i, t.charCodeAt(i)); };
  str(0, 'RIFF'); view.setUint32(4, 36 + n * 2, true); str(8, 'WAVE'); str(12, 'fmt ');
  view.setUint32(16, 16, true); view.setUint16(20, 1, true); view.setUint16(22, 1, true); view.setUint32(24, rate, true);
  view.setUint32(28, rate * 2, true); view.setUint16(32, 2, true); view.setUint16(34, 16, true); str(36, 'data'); view.setUint32(40, n * 2, true);
  let peak = 0;
  for (let i = 0; i < n; i++) {
    const v = Math.max(-1, Math.min(1, samples[i]));
    peak = Math.max(peak, Math.abs(v));
    view.setInt16(44 + i * 2, v < 0 ? v * 0x8000 : v * 0x7fff, true);
  }
  return { blob: new Blob([view], { type: 'audio/wav' }), peak, seconds: n / rate };
}

// ---------- settings: voice ----------
async function saveVoice(body, done) {
  try { S.voice = await api('/api/voice', { method: 'POST', body }); if (done) toast(done); }
  catch (e) { failed(e); return false; }
  initMic(); renderSettings();
  return true;
}
function paneVoice() {
  const v = S.voice;
  if (!v) return [h('div', { class: 'card empty', text: 'Voice settings are not available here.' })];
  const presets = v.presets || [];
  const text = (id, label, value, ph, type) => h('div', { class: 'field' }, h('label', { class: 'field-label', for: id, text: label }), h('input', { id, type: type || 'text', value: value || '', placeholder: ph || '', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false' }));
  const status = v.available
    ? h('div', { class: 'verdict ok' }, icon('check'), 'On: ' + (v.provider === 'muse' ? 'Meta Muse' : 'speech service') + ', model ' + v.model + (v.has_key ? ' · key from ' + v.key_source : ''))
    : h('div', { class: 'note', text: SpeechRec ? 'Not set up. The microphone button uses your browser’s own dictation until you add a service.' : 'Not set up. Your browser has no dictation of its own, so the microphone button is hidden until you add a service.' });
  const pick = h('select', { id: 'voice-preset', class: 'rule-select', 'aria-label': 'Speech service' }, h('option', { value: '', text: 'Choose a service…' }), presets.map((p) => h('option', { value: p.id, text: p.label })));
  const note = h('div', { class: 'field-note', text: '' });
  const set = (id, val) => { const el = $('#' + id); if (el) el.value = val || ''; };
  pick.addEventListener('change', () => {
    const p = presets.find((x) => x.id === pick.value); if (!p) return;
    voiceProvider = p.provider; set('voice-base', p.base_url); set('voice-model', p.model); set('voice-keyenv', p.key_env);
    note.textContent = p.note || 'Your voice goes to this service, with your key. Talaria stores neither.';
  });
  let voiceProvider = v.provider;
  const auto = h('input', { type: 'checkbox', checked: !!v.auto_send });
  const read = () => ({
    provider: voiceProvider, base_url: $('#voice-base').value.trim(), model: $('#voice-model').value.trim(), api_key: $('#voice-key').value,
    api_key_env: $('#voice-keyenv').value.trim(), language: $('#voice-lang').value.trim(), vocabulary: $('#voice-vocab').value.trim(),
    auto_send: auto.checked, max_seconds: Number($('#voice-max').value) || 0,
  });
  const out = [h('div', { class: 'card' }, h('h2', null, 'Speech to text'), status,
    h('div', { class: 'field-note', text: 'Record a voice note with the microphone button and it is typed out for you. Talaria stores no audio and no words: the recording goes to the service you choose, with your key, and is dropped when it is done.' }),
    h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'voice-preset', text: 'Service' }), pick), note,
    text('voice-base', 'Address', v.base_url, 'https://…'), text('voice-model', 'Model', v.model, 'whisper-1'),
    text('voice-key', 'API key', '', v.has_key ? 'saved: leave blank to keep it' : 'paste it here', 'password'),
    text('voice-keyenv', 'Or the name of a variable that holds it', v.api_key_env, 'OPENAI_API_KEY'),
    text('voice-lang', 'Language (optional)', v.language, 'en  (Muse: English)'), text('voice-vocab', 'Names and terms to listen for (optional)', v.vocabulary, 'Talaria, Ayo, Lagos'),
    text('voice-max', 'Longest voice note, in seconds', String(v.max_seconds || 120), '120', 'number'),
    h('label', { class: 'opt' + (auto.checked ? ' on' : '') }, auto, h('span', { class: 'grow' }, h('b', { text: 'Send it as soon as it is typed out' }), h('span', { class: 's', text: 'Off by default: the words wait in the message box so you can check them first.' }))),
    h('div', { class: 'field-note', text: 'Save first, then Test: the test sends a second of silence to the saved service and checks that it answers.' }),
    h('div', { class: 'btn-row' },
      h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: () => saveVoice(read(), 'Saved. It applies to your next voice note.') }),
      h('button', { class: 'btn', type: 'button', text: 'Test', onclick: async (e) => {
        const b = e.currentTarget; b.disabled = true; b.textContent = 'Testing…';
        try { const r = await api('/api/voice/test', { method: 'POST', body: {} }); toast(r.ok ? 'It works.' : r.detail); const n = $('#voice-result'); n.textContent = r.detail; n.className = 'recipe-note ' + (r.ok ? 'ok' : 'bad'); n.hidden = false; }
        catch (err) { failed(err); }
        b.disabled = false; b.textContent = 'Test';
      } }),
      v.available || v.base_url ? h('button', { class: 'btn', type: 'button', text: 'Turn off', onclick: () => saveVoice({ disconnect: true }, 'Voice notes are off.') }) : null),
    h('div', { id: 'voice-result', class: 'recipe-note', hidden: '' }))];
  return [...out, paneSpeak()];
}

// ---------- reading a reply aloud ----------
// The speaker button under a reply reads it. With a speech service set up in Settings, Voice, the server makes the speech
// a piece at a time (a short first piece so sound starts quickly, the next one fetched while this one plays) and the page
// plays it. Without one the browser's own voices are used, the best one it has for your language, and nothing leaves the
// phone. Only one reply is read at a time; tapping the button again stops it. Nothing is kept: the sound is played from
// memory and let go.
const READ = { id: null, gen: 0, audio: null, url: '', btn: null, state: 'idle' };
function readMark(state) {
  READ.state = state;
  const b = READ.btn; if (!b) return;
  b.classList.toggle('loading', state === 'loading');
  b.classList.toggle('on', state !== 'idle');
  b.setAttribute('aria-pressed', state === 'idle' ? 'false' : 'true');
  b.setAttribute('aria-label', state === 'idle' ? 'Read this reply aloud' : 'Stop reading');
  b.replaceChildren(icon(state === 'idle' ? 'speaker' : state === 'loading' ? 'spin' : 'stop'), h('span', { text: state === 'idle' ? 'Read' : state === 'loading' ? 'Loading' : 'Stop' }));
}
function readStop() {
  READ.gen++;
  if (READ.audio) { READ.audio.pause(); READ.audio.removeAttribute('src'); }
  if (READ.url) { URL.revokeObjectURL(READ.url); READ.url = ''; }
  if (window.speechSynthesis) speechSynthesis.cancel();
  readMark('idle');
  READ.id = null; READ.btn = null;
}
function readButton(m) {
  const can = (S.speak && S.speak.available) || window.speechSynthesis;
  if (!can || !m.text) return document.createComment('');
  const b = h('button', { class: 'thumb read', type: 'button' });
  b.append(icon('speaker'), h('span', { text: 'Read' }));
  b.setAttribute('aria-label', 'Read this reply aloud'); b.setAttribute('aria-pressed', 'false');
  if (READ.id === m.id) { READ.btn = b; setTimeout(() => readMark(READ.state), 0); }
  b.addEventListener('click', () => {
    if (READ.id === m.id) { readStop(); return; }
    readStop();
    READ.id = m.id; READ.btn = b;
    const gen = READ.gen;
    readMark('loading');
    const done = (err) => { if (gen !== READ.gen) return; if (err && !(err instanceof AuthError)) toast(err.message || 'It could not be read aloud.'); readStop(); };
    if (S.speak && S.speak.available) {
      READ.audio = READ.audio || new Audio(); // made here, in the tap, so the browser lets the later pieces play
      readServer(m.text, gen).then(() => done(), done);
    } else readBrowser(m.text, gen, done);
  });
  return b;
}
async function speakPiece(text, part) {
  let r;
  try { r = await fetch('/api/speak/say', { method: 'POST', credentials: 'same-origin', headers: { 'X-Talaria': '1', 'Content-Type': 'application/json' }, body: JSON.stringify({ text, part }) }); }
  catch { throw new Error('You appear to be offline.'); }
  if (r.status === 401) { showLogin(); throw new AuthError(); }
  if (!r.ok) { let msg = 'It could not be read aloud.'; try { msg = (await r.json()).error || msg; } catch { /* generic */ } throw new Error(msg); }
  return { blob: await r.blob(), parts: Number(r.headers.get('X-Parts')) || 1 };
}
function playBlob(blob, gen) {
  return new Promise((resolve, reject) => {
    if (gen !== READ.gen) { resolve(); return; }
    if (READ.url) URL.revokeObjectURL(READ.url);
    READ.url = URL.createObjectURL(blob);
    const a = READ.audio;
    a.onended = () => resolve();
    a.onerror = () => reject(new Error('The sound could not be played.'));
    a.src = READ.url;
    a.play().then(() => { if (gen === READ.gen) readMark('playing'); }, (e) => reject(new Error(e && e.name === 'NotAllowedError' ? 'Your browser would not play sound: tap the button again.' : 'The sound could not be played.')));
  });
}
async function readServer(text, gen) {
  let total = 1;
  let next = speakPiece(text, 0);
  for (let i = 0; i < total; i++) {
    next.catch(() => {}); // an error is reported where it is awaited, not as an unhandled one
    const { blob, parts } = await next;
    if (gen !== READ.gen) return;
    total = parts;
    if (i + 1 < total) next = speakPiece(text, i + 1); // the next piece is made while this one plays
    await playBlob(blob, gen);
    if (gen !== READ.gen) return;
  }
}
// plainForSpeech is what the browser's voice is given: the reply without its markup.
function plainForSpeech(md) {
  return md.replace(/```[\s\S]*?(```|$)/g, '\nThere is some code here, shown on screen.\n')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/\[([^\]]+)\]\([^)]*\)/g, '$1').replace(/https?:\/\/\S+/g, 'a link')
    .replace(/^\s{0,3}#{1,6}\s+(.*)$/gm, '$1.').replace(/^\s*([-*+]|\d{1,3}[.)])\s+/gm, '').replace(/^\s*>+\s?/gm, '')
    .replace(/[`*_~|]/g, '').replace(/[ \t]+/g, ' ').trim();
}
// bestVoice picks the most natural voice the browser has in your language: the ones that say they are enhanced,
// natural, neural or premium come first, then the ones that are not a basic built-in robot.
function bestVoice() {
  const voices = speechSynthesis.getVoices(); if (!voices.length) return null;
  const lang = (navigator.language || 'en').toLowerCase();
  const score = (v) => {
    const l = v.lang.toLowerCase().replace('_', '-');
    let n = l === lang ? 40 : l.split('-')[0] === lang.split('-')[0] ? 25 : -100;
    if (/premium|enhanced|natural|neural|studio|wavenet/i.test(v.name)) n += 30;
    if (/google|samantha|daniel|karen|moira|serena|ava|zoe/i.test(v.name)) n += 8;
    if (!v.localService) n += 4;
    if (/compact|espeak/i.test(v.name)) n -= 20;
    return n;
  };
  return voices.slice().sort((a, b) => score(b) - score(a))[0];
}
function readBrowser(md, gen, done) {
  const text = plainForSpeech(md).slice(0, 6000);
  const sentences = text.match(/[^.!?\n]+[.!?]*["')\]]*|\n+/g) || [text];
  const pieces = []; let cur = '';
  for (const s of sentences) { // pieces of a few sentences: some browsers stop a long utterance part-way
    if ((cur + s).length > 220 && cur) { pieces.push(cur.trim()); cur = ''; }
    cur += s + ' ';
  }
  if (cur.trim()) pieces.push(cur.trim());
  if (!pieces.length) { done(new Error('There is nothing to read aloud in that.')); return; }
  speechSynthesis.cancel();
  const voice = bestVoice();
  pieces.forEach((t, i) => {
    const u = new SpeechSynthesisUtterance(t);
    if (voice) { u.voice = voice; u.lang = voice.lang; }
    if (i === 0) u.onstart = () => { if (gen === READ.gen) readMark('playing'); };
    u.onerror = (e) => { if (e.error !== 'interrupted' && e.error !== 'canceled') done(new Error('The browser could not read it aloud.')); };
    if (i === pieces.length - 1) u.onend = () => done();
    speechSynthesis.speak(u);
  });
}

// ---------- settings: spoken replies ----------
async function saveSpeak(body, done) {
  try { S.speak = await api('/api/speak', { method: 'POST', body }); if (done) toast(done); }
  catch (e) { failed(e); return false; }
  renderSettings(); renderChat();
  return true;
}
function paneSpeak() {
  const v = S.speak;
  if (!v) return h('div', { class: 'card empty', text: 'Spoken replies are not available here.' });
  const presets = v.presets || [];
  const text = (id, label, value, ph, type) => h('div', { class: 'field' }, h('label', { class: 'field-label', for: id, text: label }), h('input', { id, type: type || 'text', value: value || '', placeholder: ph || '', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false' }));
  const status = v.available
    ? h('div', { class: 'verdict ok' }, icon('check'), 'On: ' + v.model + ', voice ' + v.voice + (v.has_key ? ' · key from ' + v.key_source : ''))
    : h('div', { class: 'note', text: window.speechSynthesis ? 'Not set up. The Read button under a reply uses your browser’s own voices, which stay on this device.' : 'Not set up, and this browser has no voices of its own, so there is no Read button until you add a service.' });
  const pick = h('select', { id: 'speak-preset', class: 'rule-select', 'aria-label': 'Speech service' }, h('option', { value: '', text: 'Choose a service…' }), presets.map((p) => h('option', { value: p.id, text: p.label })));
  const note = h('div', { class: 'field-note', text: '' });
  const set = (id, val) => { const el = $('#' + id); if (el) el.value = val || ''; };
  pick.addEventListener('change', () => {
    const p = presets.find((x) => x.id === pick.value); if (!p) return;
    set('speak-base', p.base_url); set('speak-model', p.model); set('speak-voice', p.voice); set('speak-keyenv', p.key_env);
    note.textContent = p.note || '';
  });
  const read = () => ({ base_url: $('#speak-base').value.trim(), model: $('#speak-model').value.trim(), voice: $('#speak-voice').value.trim(), api_key: $('#speak-key').value, api_key_env: $('#speak-keyenv').value.trim() });
  return h('div', { class: 'card' }, h('h2', null, 'Read replies aloud'), status,
    h('div', { class: 'field-note', text: 'The Read button under a reply speaks it. Talaria stores no audio and no words: the text goes to the service you choose, with your key, a few sentences at a time, and is dropped when it is done. Code is not read out.' }),
    h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'speak-preset', text: 'Service' }), pick), note,
    text('speak-base', 'Address', v.base_url, 'https://…'), text('speak-model', 'Model', v.model, 'tts-1'), text('speak-voice', 'Voice', v.voice, 'alloy'),
    text('speak-key', 'API key', '', v.has_key ? 'saved: leave blank to keep it' : 'paste it here', 'password'),
    text('speak-keyenv', 'Or the name of a variable that holds it', v.api_key_env, 'OPENAI_API_KEY'),
    h('div', { class: 'field-note', text: 'Save first, then Test: the test has the service say a few words, which costs a fraction of a cent.' }),
    h('div', { class: 'btn-row' },
      h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: () => saveSpeak(read(), 'Saved. It applies to the next reply you read.') }),
      h('button', { class: 'btn', type: 'button', text: 'Test', onclick: async (e) => {
        const b = e.currentTarget; b.disabled = true; b.textContent = 'Testing…';
        try { const r = await api('/api/speak/test', { method: 'POST', body: {} }); toast(r.ok ? 'It works.' : r.detail); const n = $('#speak-result'); n.textContent = r.detail; n.className = 'recipe-note ' + (r.ok ? 'ok' : 'bad'); n.hidden = false; }
        catch (err) { failed(err); }
        b.disabled = false; b.textContent = 'Test';
      } }),
      v.available || v.base_url ? h('button', { class: 'btn', type: 'button', text: 'Turn off', onclick: () => saveSpeak({ disconnect: true }, 'The service is off. The browser’s own voices are used.') }) : null),
    h('div', { id: 'speak-result', class: 'recipe-note', hidden: '' }));
}

// ---------- board: work lined up for the agent, in columns ----------
// A card is a piece of work with a title, a few lines of detail and, if you like, the agent that should do it. Moving it
// to Ready starts it as a background task (when it has an agent); it sits in Running while the task works and lands in
// Review with what the task reported. Nothing starts by itself: only you, or the agent with your OK, move a card to Ready.
// draft is what is typed in the add box, kept across redraws: the screen refreshes itself while work is going on.
const BOARD = { on: false, project: '', cards: [], agents: [], waits: {}, holds: {}, maxAfter: 5, columns: ['backlog', 'ready', 'running', 'review', 'done'], main: 'main', draft: { title: '', agent: '' } };
const BOARD_NAMES = { backlog: 'Backlog', ready: 'Ready', running: 'Running', review: 'Review', done: 'Done' };
const BOARD_NOTE = {
  backlog: 'Ideas and to-dos. Nothing here does anything yet.',
  ready: 'Starts as a background task when it has an agent and there is room (three at a time).',
  running: 'Being worked on now.',
  review: 'Finished. Read what it reported, then mark it done or run it again.',
  done: 'Looked at and closed.',
};
function boardTake(d) {
  BOARD.on = !!d.available; BOARD.cards = d.cards || []; BOARD.agents = d.agents || []; BOARD.waits = d.waits || {}; BOARD.holds = d.holds || {};
  if (d.max_after) BOARD.maxAfter = d.max_after;
  if (d.columns) BOARD.columns = d.columns;
  if (d.main) BOARD.main = d.main;
}
// The board shown is the web conversation's own (project '') or a project's.
function boardURL(project) { return '/api/board' + (project ? '?project=' + encodeURIComponent(project) : ''); }
function useBoard(project) { if (BOARD.project !== project) { BOARD.project = project; BOARD.cards = []; BOARD.waits = {}; BOARD.holds = {}; } }
function boardShown() { return BOARD.project ? S.tab === 'projects' && S.sub === BOARD.project : S.tab === 'agents' && S.tasksView === 'board'; }
async function loadBoard() {
  const project = BOARD.project;
  try { const d = await api(boardURL(project)); if (BOARD.project === project) boardTake(d); } catch (e) { if (e instanceof AuthError) return; }
  if (boardShown()) drawLanes();
}
async function boardAct(body, done) {
  const project = BOARD.project;
  try {
    const d = await api('/api/board', { method: 'POST', body: project ? { ...body, project } : body });
    if (BOARD.project === project) boardTake(d);
    if (done) toast(done);
    if (boardShown()) drawLanes();
    if (project && S.tab === 'projects') refreshProjectSummary();
    return d;
  } catch (e) { failed(e); return null; }
}
function boardAgentLabel(a) { return !a ? 'No agent yet' : a === BOARD.main ? 'Talaria' : a; }
function boardAgentSelect(value) {
  const sel = h('select', { class: 'rule-select', 'aria-label': 'Who does it' },
    h('option', { value: '', text: 'Pick later' }), h('option', { value: BOARD.main, text: 'Talaria (no saved agent)' }),
    BOARD.agents.map((n) => h('option', { value: n, text: n })));
  sel.value = BOARD.agents.includes(value) || value === BOARD.main ? value : '';
  return sel;
}
// The cards c runs after, as they are on the board now.
function boardBefore(c) { return (c.after || []).map((id) => BOARD.cards.find((o) => o.id === id)).filter(Boolean); }
// Which cards c may be set to run after: any other card except those that already run after c, which would be a loop.
function boardAfterChoices(c) {
  const later = new Set();
  if (c && c.id) {
    let grew = true; later.add(c.id);
    while (grew) { grew = false; for (const o of BOARD.cards) if (!later.has(o.id) && (o.after || []).some((id) => later.has(id))) { later.add(o.id); grew = true; } }
  }
  const chosen = new Set((c && c.after) || []);
  return BOARD.cards.filter((o) => !later.has(o.id) && (o.column !== 'done' || chosen.has(o.id)));
}
function boardLine(text, n) { const s = String(text || '').replace(/\s+/g, ' ').trim(); return s.length > n ? s.slice(0, n - 1) + '…' : s; }

function boardCard(c) {
  const chips = [h('span', { class: 'kchip' + (c.agent ? '' : ' quiet'), text: boardAgentLabel(c.agent) })];
  if (c.proposed) chips.push(h('span', { class: 'kchip warn', title: 'Part of a plan waiting for your approval: approve it on the project’s Today, or Start it', text: 'proposed' }));
  if (c.by) chips.push(h('span', { class: 'kchip quiet', title: c.from ? 'Handed on by ' + c.by + ' from another card' : 'Planned for them by ' + c.by + ', the lead', text: 'from ' + c.by }));
  if (c.allow_risky) chips.push(h('span', { class: 'kchip warn', title: 'Its task may use tools that normally ask you first', text: 'may act freely' }));
  if (c.allow_handoff) chips.push(h('span', { class: 'kchip', title: 'Work its agent hands on starts by itself', text: 'may hand on' }));
  if (c.by && c.from) chips.push(h('span', { class: 'kchip', title: 'Handed on by ' + c.by, text: 'from ' + c.by }));
  if (c.status) chips.push(h('span', { class: 'kchip ' + (c.status === 'failed' || c.status === 'blocked' ? 'bad' : 'quiet'), text: { failed: 'failed', cancelled: 'stopped', lost: 'lost', blocked: 'blocked' }[c.status] || c.status }));
  const before = boardBefore(c);
  if (before.length) chips.push(h('span', { class: 'kchip quiet', title: 'Runs after ' + before.map((o) => '“' + o.title + '”').join(', ') + ', and is handed what they reported', text: 'after ' + (before.length === 1 ? boardLine(before[0].title, 28) : before.length + ' cards') }));
  const btn = (label, onclick, cls) => h('button', { class: 'btn small' + (cls ? ' ' + cls : ''), type: 'button', text: label, onclick });
  const acts = [];
  const start = () => (c.agent ? boardAct({ action: 'move', id: c.id, column: 'ready' }, 'Started: it runs as a background task.') : openCardForm(c, 'Pick who should do this, then start it.'));
  if (c.column === 'backlog') acts.push(btn('Start', start, 'primary'));
  if (c.column === 'ready') acts.push(btn('Back', () => boardAct({ action: 'move', id: c.id, column: 'backlog' })));
  if (c.column === 'running') {
    acts.push(btn('Stop', () => boardAct({ action: 'stop', id: c.id }, 'Stopping it.')));
    if (c.job && RUNS.on) acts.push(btn('Watch', () => openRun(c.job)));
  }
  if (c.column === 'review') {
    acts.push(btn('Done', () => boardAct({ action: 'move', id: c.id, column: 'done' }), 'primary'), btn('Run again', () => boardAct({ action: 'move', id: c.id, column: 'ready' }, 'Started again.')));
  }
  if (c.column === 'done') acts.push(btn('Run again', () => boardAct({ action: 'move', id: c.id, column: 'ready' }, 'Started again.')));
  const waits = BOARD.waits[c.id] || [];
  const note = c.column === 'ready' && !c.agent ? 'Waiting for you to pick who does it.' : c.column === 'ready' && waits.length ? 'Waits for ' + waits.map((t) => '“' + boardLine(t, 40) + '”').join(', ') + ' to finish.' : c.column === 'ready' && BOARD.holds[c.id] ? 'Not started: ' + BOARD.holds[c.id] + '.' : c.column === 'running' ? 'Working…' : (c.column === 'review' || c.column === 'done') && c.result ? boardLine(c.result, 160) : '';
  return h('div', { class: 'kcard ' + c.column + (c.status === 'failed' ? ' failed' : '') },
    h('button', { type: 'button', class: 'ktitle', title: 'Open', onclick: () => openCardForm(c) }, c.title),
    h('div', { class: 'kchips' }, chips),
    note ? h('div', { class: 'knote', text: note }) : null,
    h('div', { class: 'acts' }, acts));
}
function drawLanes() {
  const box = document.getElementById('board-lanes');
  if (!box) return;
  const lanes = BOARD.columns.map((col) => {
    const cards = BOARD.cards.filter((c) => c.column === col);
    const empty = BOARD.project && col === 'ready' ? 'Starts as a background task when it has an agent and the project has room.' : BOARD_NOTE[col] || '';
    const body = cards.length ? cards.map(boardCard) : [h('div', { class: 'kempty', text: empty })];
    return h('section', { class: 'lane ' + col, 'aria-label': BOARD_NAMES[col] || col }, h('h3', null, BOARD_NAMES[col] || col, h('small', { text: cards.length ? String(cards.length) : '' })), body);
  });
  keepScroll(box, () => box.replaceChildren(...lanes));
}
function boardPage() {
  if (!BOARD.on) return [h('div', { class: 'card' }, h('h2', null, 'Board'), h('div', { class: 'empty', text: 'The board is not set up on this server.' }))];
  const typing = document.activeElement && document.activeElement.getAttribute && document.activeElement.getAttribute('aria-label') === 'New card';
  const title = h('input', { type: 'text', maxlength: '120', placeholder: 'Add a card: what needs doing?', autocomplete: 'off', 'aria-label': 'New card' });
  const who = boardAgentSelect(BOARD.draft.agent);
  title.value = BOARD.draft.title;
  title.addEventListener('input', () => { BOARD.draft.title = title.value; });
  who.addEventListener('change', () => { BOARD.draft.agent = who.value; });
  const add = async () => {
    if (!title.value.trim()) { toast('Write what the card is for.'); return; }
    const d = await boardAct({ action: 'add', title: title.value, agent: who.value }, 'Added to the backlog.');
    if (d) { title.value = ''; BOARD.draft.title = ''; title.focus(); }
  };
  title.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); add(); } });
  const form = h('div', { class: 'card board-card' }, h('h2', null, 'Board', h('small', { text: 'work lined up for your agents' })),
    h('div', { class: 'board-add' }, title, who, h('button', { class: 'btn primary', type: 'button', text: 'Add', onclick: add })),
    h('div', { class: 'field-note', text: 'A card in Ready with an agent starts by itself, as a background task. Like any task it cannot ask you anything, so what needs your approval is refused unless you allow it on the card.' }));
  if (typing) setTimeout(() => { title.focus(); title.setSelectionRange(title.value.length, title.value.length); }, 0); // a redraw does not take the keyboard away
  return [form, h('div', { class: 'board', id: 'board-lanes' })];
}
function openCardForm(c, hint) {
  const body = openPanel(c.title, (BOARD_NAMES[c.column] || c.column) + (c.status ? ' · ' + c.status : ''));
  const running = c.column === 'running';
  const title = h('input', { type: 'text', maxlength: '120', autocomplete: 'off' });
  const text = h('textarea', { maxlength: '4000', rows: '6', placeholder: 'The detail. The task has no memory of any chat, so say everything it needs: names, places, what a good answer looks like.' });
  const who = boardAgentSelect(c.agent);
  const risky = h('input', { type: 'checkbox' });
  const handoff = h('input', { type: 'checkbox' });
  title.value = c.title; text.value = c.body || ''; risky.checked = !!c.allow_risky; handoff.checked = !!c.allow_handoff;
  const picks = new Set(c.after || []);
  const choices = boardAfterChoices(c);
  const afterBoxes = choices.map((o) => {
    const box = h('input', { type: 'checkbox' });
    box.checked = picks.has(o.id); box.disabled = running;
    box.addEventListener('change', () => {
      if (box.checked && picks.size >= BOARD.maxAfter) { box.checked = false; toast('A card can run after at most ' + BOARD.maxAfter + ' others.'); return; }
      if (box.checked) picks.add(o.id); else picks.delete(o.id);
    });
    return h('label', { class: 'check' }, box, ' ' + o.title, h('small', { text: ' · ' + (BOARD_NAMES[o.column] || o.column) + ' · ' + boardAgentLabel(o.agent) }));
  });
  if (running) for (const el of [title, text, who, risky, handoff]) el.disabled = true;
  const edits = () => ({ id: c.id, title: title.value, body: text.value, agent: who.value, allow_risky: risky.checked, allow_handoff: handoff.checked, after: [...picks] });
  const save = async (after) => {
    const d = await boardAct({ action: 'edit', ...edits() });
    if (d && after) after(); else if (d) { toast('Saved.'); closePanel(); }
  };
  const acts = [];
  if (!running) acts.push(h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: () => save() }));
  if (c.column === 'backlog' || c.column === 'review' || c.column === 'done') {
    acts.push(h('button', { class: 'btn', type: 'button', text: c.column === 'backlog' ? 'Save and start' : 'Save and run again', onclick: () => {
      if (!who.value) { toast('Pick who should do this first.'); who.focus(); return; }
      save(async () => { if (await boardAct({ action: 'move', id: c.id, column: 'ready' }, 'Started: it runs as a background task.')) closePanel(); });
    } }));
  }
  if (c.column === 'ready') acts.push(h('button', { class: 'btn', type: 'button', text: 'Back to backlog', onclick: async () => { if (await boardAct({ action: 'move', id: c.id, column: 'backlog' })) closePanel(); } }));
  if (running) {
    acts.push(h('button', { class: 'btn', type: 'button', text: 'Stop it', onclick: async () => { if (await boardAct({ action: 'stop', id: c.id }, 'Stopping it.')) closePanel(); } }));
    if (c.job && RUNS.on) acts.push(h('button', { class: 'btn', type: 'button', text: 'Watch it work', onclick: () => openRun(c.job) }));
  } else {
    const rm = h('button', { class: 'btn', type: 'button', text: 'Remove' });
    let armed = false;
    rm.addEventListener('click', async () => {
      if (!armed) { armed = true; rm.textContent = 'Tap again to remove'; setTimeout(() => { armed = false; rm.textContent = 'Remove'; }, 4000); return; }
      if (await boardAct({ action: 'remove', id: c.id }, 'Removed.')) closePanel();
    });
    acts.push(rm);
  }
  if (c.job && RUNS.on && !running && (c.column === 'review' || c.column === 'done')) acts.push(h('button', { class: 'btn', type: 'button', text: 'See what it did', onclick: () => openRun(c.job) }));
  const out = [h('div', { class: 'card chan-form' },
    hint ? h('div', { class: 'note', text: hint }) : null,
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Title' }), title),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Detail' }), text),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Who does it' }), who),
    h('label', { class: 'check' }, risky, ' Let its task use tools that normally ask you first (send, change, delete). It cannot ask you while it works.'),
    h('label', { class: 'check' }, handoff, ' Let its agent hand follow-up work to other agents that starts by itself. Otherwise what it hands on waits in the backlog for you. What is handed on never may act freely.'),
    afterBoxes.length ? h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Runs after' }),
      h('div', { class: 'field-note', text: 'It waits until these have finished, and its task is handed what they reported. If one of them fails, it does not start. Starting this card also starts those still in the backlog.' }),
      h('div', { class: 'after-list' }, afterBoxes)) : null,
    running ? h('div', { class: 'field-note', text: 'It is running, so this is read-only. Stop it to change the card.' }) : null,
    h('div', { class: 'btn-row' }, acts))];
  if ((c.column === 'review' || c.column === 'done') && c.result) out.push(h('div', { class: 'card' }, h('h2', null, c.status === 'failed' ? 'What went wrong' : 'What it reported'), h('div', { class: 'run-result' }, markdown(c.result))));
  body.replaceChildren(...out);
  if (!running) title.focus();
}
// A light refresh while a card is working or waiting for room, so it moves across the board by itself.
setInterval(() => {
  if (boardShown() && !document.hidden && BOARD.cards.some((c) => c.column === 'running' || c.column === 'ready')) loadBoard();
}, 4000);

// ---------- projects ----------
// A project is work kept apart (one startup, say): its own brief, board, folder and daily budget. The list is
// #projects; one project is #projects/<id>, with its board drawn by the board code above.
const PROJ = { views: {}, on: false, list: [], max: 10, maxRunning: 3, maxBrief: 4000, maxSpend: 1000, page: null, draft: { name: '', brief: '', spend: '', template: '' }, proposal: null, proposing: '', templates: [] };
const PROJ_STATUS = { active: 'Active', paused: 'Paused', archived: 'Archived' };
function projTake(d) {
  PROJ.on = !!d.available; PROJ.list = d.projects || [];
  if (d.max_projects) PROJ.max = d.max_projects;
  if (d.max_running) PROJ.maxRunning = d.max_running;
  if (d.max_brief) PROJ.maxBrief = d.max_brief;
  if (d.max_spend_per_day) PROJ.maxSpend = d.max_spend_per_day;
  if (d.templates) PROJ.templates = d.templates;
}
function money(n) { return '$' + (Number(n) || 0).toFixed(2); }
// #projects/<project> is a project's page, #projects/<project>/<staff id> one staff member's.
function projId() { return (S.sub || '').split('/')[0]; }
function staffId() { return (S.sub || '').split('/')[1] || ''; }
function projPath() { const a = staffId(); return '/api/projects/' + encodeURIComponent(projId()) + (a ? '?days=14&agent=' + encodeURIComponent(a) : ''); }
async function loadProjects() {
  const body = $('#projects-body');
  if (!body.children.length) body.replaceChildren(h('div', { class: 'skeleton' }));
  try { projTake(await api('/api/projects')); } catch (e) { if (e instanceof AuthError) return; failed(e); }
  if (S.sub) {
    const sub = S.sub;
    useBoard(projId());
    try {
      const [page] = await Promise.all([api(projPath()), loadBoard()]);
      if (S.sub === sub) PROJ.page = page;
    } catch (e) { if (e instanceof AuthError) return; PROJ.page = null; toast(e.message); }
  }
  renderProjects();
}
async function refreshProjectSummary() {
  if (!S.sub) return;
  const sub = S.sub;
  try {
    const [list, page] = await Promise.all([api('/api/projects'), api(projPath())]);
    projTake(list); if (S.sub === sub) { PROJ.page = page; renderProjects(); }
  } catch (e) { if (e instanceof AuthError) return; }
}
async function projectAct(body, done) {
  try { const d = await api('/api/projects', { method: 'POST', body }); projTake(d); if (done) toast(done); return d; }
  catch (e) { failed(e); return null; }
}
function renderProjects() {
  if (S.tab !== 'projects') return;
  const body = $('#projects-body');
  const out = !S.sub ? projectsList() : staffId() ? staffPage() : projectPage();
  keepScroll(body, () => body.replaceChildren(...out));
  if (S.sub && !staffId() && PROJ.page) drawLanes();
}
function projectsList() {
  if (!PROJ.on) return [h('div', { class: 'card' }, h('h2', null, 'Projects'), h('div', { class: 'empty', text: 'Projects are not set up on this server.' }))];
  const open = PROJ.list.filter((p) => p.status !== 'archived'), shelved = PROJ.list.filter((p) => p.status === 'archived');
  const out = [];
  const rows = (list) => h('div', { class: 'rows' }, list.map((p) => h('a', { class: 'row proj-row', href: '#projects/' + encodeURIComponent(p.id) },
    h('span', { class: 'grow' }, h('span', { class: 't', text: p.name }),
      h('span', { class: 's', text: money(p.spent_today) + ' of ' + money(p.spend_per_day) + ' today · ' + p.cards + (p.cards === 1 ? ' card' : ' cards') + (p.running_now ? ' · ' + p.running_now + ' running' : '') + projWaits(p).map((w) => ' · ' + w).join('') })),
    h('span', { class: 'pill ' + (p.status === 'active' ? 'ok' : 'quiet'), text: PROJ_STATUS[p.status] || p.status }))));
  out.push(h('div', { class: 'card' }, h('h2', null, 'Your projects', h('small', { text: open.length + ' of ' + PROJ.max })),
    open.length ? rows(open) : h('div', { class: 'empty', text: 'No projects yet. Make one here, or ask in the chat: “make a project for my shoe shop, $5 a day”.' })));
  if (open.length > 1) out.unshift(overviewCard(open));
  if (open.length) out.push(newProjectCard(open.length)); else out.unshift(newProjectCard(open.length));
  if (shelved.length) out.push(h('div', { class: 'card' }, h('h2', null, 'Archived'), rows(shelved)));
  return out;
}
// projWaits is what a project has waiting for the person.
function projWaits(p) {
  const w = [];
  if (p.needs_you) w.push(p.needs_you + ' to allow');
  if (p.proposed) w.push(p.proposed + (p.proposed === 1 ? ' planned card' : ' planned cards'));
  if (p.questions) w.push(p.questions + (p.questions === 1 ? ' question' : ' questions'));
  if (p.waiting) w.push(p.waiting + ' to review');
  return w;
}
// overviewCard is every open project on one screen: how it stands, what it spends and what waits for you.
function overviewCard(open) {
  const sum = (k) => open.reduce((n, p) => n + (Number(p[k]) || 0), 0);
  const waits = projWaits;
  const row = (p) => {
    const w = waits(p), over = p.spent_today >= p.spend_per_day;
    return h('a', { class: 'ov-row', href: '#projects/' + encodeURIComponent(p.id) },
      h('span', { class: 'ov-name' }, h('span', { class: 't', text: p.name }), h('span', { class: 'pill ' + (p.status === 'active' ? 'ok' : 'quiet'), text: PROJ_STATUS[p.status] || p.status })),
      h('span', { class: 'ov-cell' + (over ? ' warn' : ''), 'data-l': 'Today', text: money(p.spent_today) + ' / ' + money(p.spend_per_day) }),
      h('span', { class: 'ov-cell', 'data-l': 'Month', text: money(p.spent_month) }),
      h('span', { class: 'ov-cell', 'data-l': 'Staff', text: p.staff + (p.running_now ? ' · ' + p.running_now + ' running' : '') }),
      h('span', { class: 'ov-cell ov-waits' + (w.length ? ' on' : ''), text: w.length ? w.join(' · ') : 'Nothing waiting' }));
  };
  const asks = sum('needs_you') + sum('proposed') + sum('questions');
  return h('div', { class: 'card' }, h('h2', null, 'Overview', h('small', { text: asks ? asks + ' waiting for you' : 'nothing waiting for you' })),
    h('div', { class: 'ov' },
      h('div', { class: 'ov-row ov-headrow' }, h('span', { class: 'ov-name', text: 'Project' }), h('span', { class: 'ov-cell', text: 'Today' }),
        h('span', { class: 'ov-cell', text: 'This month' }), h('span', { class: 'ov-cell', text: 'Staff' }), h('span', { class: 'ov-cell ov-waits', text: 'Waiting for you' })),
      open.map(row),
      h('div', { class: 'ov-row ov-total' }, h('span', { class: 'ov-name', text: 'All' }), h('span', { class: 'ov-cell', 'data-l': 'Today', text: money(sum('spent_today')) + ' / ' + money(sum('spend_per_day')) }),
        h('span', { class: 'ov-cell', 'data-l': 'Month', text: money(sum('spent_month')) }), h('span', { class: 'ov-cell', 'data-l': 'Staff', text: String(sum('staff')) }), h('span', { class: 'ov-cell ov-waits' }))));
}
// templateBlanks are the parts of a template's brief still to fill in.
function templateBlanks(t, brief) { return t ? (t.brief.match(/\[[^\]]+\]/g) || []).filter((b) => brief.includes(b)) : []; }
async function importProject(file) {
  if (!file) return;
  let e;
  try { e = JSON.parse(await file.text()); } catch { toast('That file is not a project export.'); return; }
  try {
    const d = await api('/api/projects/import', { method: 'POST', body: e });
    projTake(d);
    toast(['Imported, paused. Read its brief and staff instructions before you resume it: they steer its staff.', ...(d.notes || [])].join(' '));
    location.hash = '#projects/' + encodeURIComponent(d.project);
  } catch (err) { failed(err); }
}
function newProjectCard(open) {
  const name = h('input', { type: 'text', maxlength: '60', placeholder: 'Name, e.g. Acme Shoes', autocomplete: 'off', 'aria-label': 'Project name' });
  const spend = h('input', { type: 'number', min: '0.01', step: '0.01', max: String(PROJ.maxSpend), placeholder: 'e.g. 5', 'aria-label': 'Daily limit in dollars' });
  const brief = h('textarea', { rows: '4', maxlength: String(PROJ.maxBrief), placeholder: 'What it is, its goals, and what is off-limits. Every task on the project is given this.' });
  name.value = PROJ.draft.name; brief.value = PROJ.draft.brief; spend.value = PROJ.draft.spend;
  name.addEventListener('input', () => { PROJ.draft.name = name.value; });
  brief.addEventListener('input', () => { PROJ.draft.brief = brief.value; });
  spend.addEventListener('input', () => { PROJ.draft.spend = spend.value; });
  const tmplOf = (id) => PROJ.templates.find((t) => t.id === id);
  const tmpl = h('select', { class: 'rule-select', 'aria-label': 'Start from' }, h('option', { value: '', text: 'A blank project' }),
    PROJ.templates.map((t) => h('option', { value: t.id, text: t.name })));
  tmpl.value = PROJ.draft.template;
  const about = h('div', { class: 'field-note' });
  const showAbout = () => {
    const t = tmplOf(tmpl.value);
    about.textContent = t ? t.about + ' Staff to hire, which you can change first: ' + t.staff.map((x) => x.name + ' (' + x.role + ')').join(', ') + '. Fill in the parts of the brief in [square brackets].' : '';
    about.hidden = !t;
  };
  tmpl.addEventListener('change', () => {
    const was = tmplOf(PROJ.draft.template), t = tmplOf(tmpl.value);
    if (!brief.value.trim() || (was && brief.value === was.brief)) { brief.value = t ? t.brief : ''; PROJ.draft.brief = brief.value; }
    PROJ.draft.template = tmpl.value; showAbout();
  });
  showAbout();
  const make = async () => {
    if (!name.value.trim()) { toast('Give the project a name.'); name.focus(); return; }
    const limit = parseFloat(spend.value);
    if (!(limit > 0)) { toast('Set a daily limit: its work runs while nobody watches.'); spend.focus(); return; }
    const t = tmplOf(tmpl.value), blanks = templateBlanks(t, brief.value);
    if (blanks.length) { toast('Fill in ' + blanks[0] + ' in the brief: every task is given it.'); brief.focus(); return; }
    const d = await projectAct({ action: 'add', name: name.value, brief: brief.value, spend_per_day: limit }, 'Project made.');
    if (!d) return;
    PROJ.draft = { name: '', brief: '', spend: '', template: '' };
    if (t) { // the template's staff, as a proposal to change or hire
      try {
        const p = await api('/api/projects', { method: 'POST', body: { id: d.project, action: 'propose_staff', template: t.id } });
        PROJ.proposal = { project: d.project, items: (p.proposal || []).map((x) => ({ ...x, on: true })) }; PROJ.views[d.project] = 'team';
      } catch (e) { failed(e); }
    }
    location.hash = '#projects/' + encodeURIComponent(d.project);
  };
  const full = open >= PROJ.max;
  if (full) for (const el of [name, spend, brief, tmpl]) el.disabled = true;
  const file = h('input', { type: 'file', accept: '.json,application/json', hidden: true });
  file.addEventListener('change', () => { importProject(file.files[0]); file.value = ''; });
  return h('div', { class: 'card' }, h('h2', null, 'New project'),
    PROJ.templates.length ? h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Start from' }), tmpl, about) : null,
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Name' }), name),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Daily spending limit ($)' }), spend),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Brief' }), brief),
    full ? h('div', { class: 'field-note', text: 'You have ' + PROJ.max + ' open projects, the most there can be. Archive one to make another.' }) : null,
    h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Make project', disabled: full, onclick: make }),
      h('button', { class: 'btn', type: 'button', text: 'Import from a file…', disabled: full, title: 'A project exported from Talaria: its brief, staff, notes and journal', onclick: () => file.click() }), file));
}
function projectPage() {
  const back = h('a', { class: 'btn small', href: '#projects', text: '‹ All projects' });
  const pg = PROJ.page;
  if (!pg || !pg.project) return [h('div', { class: 'btn-row' }, back), h('div', { class: 'card empty', text: 'That project was not found.' })];
  const p = pg.project;
  const act = (body, done) => projectAct({ id: p.id, ...body }, done).then((d) => { if (d) refreshProjectSummary(); return d; });
  const acts = [];
  if (p.status === 'active') acts.push(h('button', { class: 'btn', type: 'button', text: 'Pause', onclick: () => act({ action: 'update', status: 'paused' }, 'Paused: nothing new starts; what is running finishes.') }));
  if (p.status === 'paused') acts.push(h('button', { class: 'btn primary', type: 'button', text: 'Resume', onclick: () => act({ action: 'update', status: 'active' }, 'Resumed.') }));
  acts.push(h('a', { class: 'btn', href: '/api/projects/' + encodeURIComponent(p.id) + '/export', download: '', title: 'Its brief, settings, staff, notes and journal, to move or share it. Not its board or files.', text: 'Export' }));
  if (p.status !== 'archived') acts.push(h('button', { class: 'btn', type: 'button', text: 'Archive', onclick: () => act({ action: 'update', status: 'archived' }, 'Archived.') }));
  else {
    acts.push(h('button', { class: 'btn primary', type: 'button', text: 'Restore', onclick: () => act({ action: 'update', status: 'paused' }, 'Restored, paused. Resume it when you are ready.') }));
    const rm = h('button', { class: 'btn', type: 'button', text: 'Delete' });
    let armed = false;
    rm.addEventListener('click', async () => {
      if (!armed) { armed = true; rm.textContent = 'Tap again: its board goes too'; setTimeout(() => { armed = false; rm.textContent = 'Delete'; }, 4000); return; }
      if (await projectAct({ action: 'delete', id: p.id }, 'Deleted. Its folder is left on disk.')) location.hash = '#projects';
    });
    acts.push(rm);
  }
  const over = p.spent_today >= p.spend_per_day;
  const head = h('div', { class: 'card proj-head proj-top' },
    h('div', { class: 'proj-title' }, h('h2', null, p.name), h('span', { class: 'pill ' + (p.status === 'active' ? 'ok' : 'brass'), text: PROJ_STATUS[p.status] || p.status }),
      h('div', { class: 'proj-acts' }, acts)),
    h('div', { class: 'proj-stats' },
      h('div', null, h('b', { text: money(p.spent_today) }), h('span', { text: 'of ' + money(p.spend_per_day) + ' today · ' + money(p.spent_month) + ' this month' })),
      h('div', null, h('b', { text: String(p.running_now) }), h('span', { text: 'running of ' + p.running + ' at once' })),
      h('div', null, h('b', { text: String(p.waiting) }), h('span', { text: 'to review' }))),
    over ? h('div', { class: 'note', text: 'It has used today’s limit, so its cards wait until tomorrow (or until you raise the limit).' }) : null,
    p.status === 'paused' ? h('div', { class: 'note', text: 'Paused: its cards stay where they are until you resume it.' }) : null,
    h('div', { class: 'field-note', text: 'Files: ' + pg.folder + ' of wherever its tasks run.' }));
  // The brief and the settings.
  const brief = h('textarea', { rows: '6', maxlength: String(PROJ.maxBrief) });
  brief.value = p.brief || '';
  const name = h('input', { type: 'text', maxlength: '60', autocomplete: 'off' }); name.value = p.name;
  const spend = h('input', { type: 'number', min: '0.01', step: '0.01', max: String(PROJ.maxSpend) }); spend.value = String(p.spend_per_day);
  const running = h('select', { class: 'rule-select' }, Array.from({ length: Math.max(PROJ.maxRunning, p.running || 1) }, (_, i) => h('option', { value: String(i + 1), text: String(i + 1) })));
  running.value = String(p.running);
  const hrs = p.hours && p.hours.start ? p.hours : { start: '09:00', end: '17:00', weekends: true };
  const hStart = h('input', { type: 'time', 'aria-label': 'Day starts' }); hStart.value = hrs.start;
  const hEnd = h('input', { type: 'time', 'aria-label': 'Day ends' }); hEnd.value = hrs.end;
  const hWeek = h('input', { type: 'checkbox' }); hWeek.checked = !!hrs.weekends;
  const auto = h('input', { type: 'checkbox' }); auto.checked = !!p.auto_plan;
  const save = () => act({ action: 'update', name: name.value, brief: brief.value, spend_per_day: parseFloat(spend.value), running: parseInt(running.value, 10),
    hours: { start: hStart.value, end: hEnd.value, weekends: hWeek.checked }, auto_plan: auto.checked }, 'Saved.');
  const about = h('div', { class: 'card' }, h('h2', null, 'Brief and settings'),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Name' }), name),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Brief' }), h('div', { class: 'field-note', text: 'Every task on this project is given it, so say what it is, its goals and what is off-limits.' }), brief),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Daily spending limit ($)' }), spend),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Tasks at once' }), running),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Working hours' }),
      h('div', { class: 'staff-grid' }, hStart, hEnd),
      h('div', { class: 'field-note', text: 'Each of its staff plans at the start and reports at the end; their cards run only within these hours (a staff member can have its own).' })),
    h('label', { class: 'check' }, hWeek, ' Weekends are working days'),
    h('label', { class: 'check' }, auto, ' Start plans by themselves, without waiting for my approval'),
    h('div', { class: 'btn-row' }, h('button', { class: 'btn primary', type: 'button', text: 'Save', onclick: save })));
  const feed = h('div', { class: 'card' }, h('h2', null, 'What its work reported'));
  if (!(pg.feed || []).length) feed.append(h('div', { class: 'empty', text: 'Nothing yet. When a card’s task finishes, what it reported shows here and on the card.' }));
  else feed.append(h('div', { class: 'rows' }, pg.feed.map((e) => h('div', { class: 'feed-row' }, h('span', { class: 'when', text: fmtWhen(new Date(e.at)) }), h('div', { class: 'run-result' }, markdown(boardLine(e.text, 600)))))));
  // The page is in tabs, as on the phone: what waits for you stays above them, whichever is open.
  const view = projView(p.id);
  const qs = (pg.questions || []).length, team = (pg.team || []).length;
  const tabs = [['chat', 'Chat'], ['today', 'Today', qs], ['board', 'Board', p.waiting], ['team', 'Team', team], ['journal', 'Journal'], ['brief', 'Brief']];
  const bar = h('div', { class: 'proj-tabs', role: 'tablist', 'aria-label': 'Project' }, tabs.map(([id, label, n]) =>
    h('button', { type: 'button', role: 'tab', 'aria-selected': view === id ? 'true' : 'false', onclick: () => { PROJ.views[p.id] = id; renderProjects(); } },
      label, n ? h('small', { text: String(n) }) : null)));
  const proposal = PROJ.proposal && PROJ.proposal.project === p.id ? [proposalCard(pg)] : [];
  const notes = () => notesCard(pg, '', pg.notes, pg.max_notes, 'Project notes', 'What the whole team is given at the start of every session. They add to it with note_project; you can change it.');
  const panes = {
    chat: () => [chatCard(pg)],
    today: () => { const t = todayCards(pg); return t.length ? t : [h('div', { class: 'card empty', text: 'Nobody has planned today yet. Each staff member plans at the start of its working hours.' })]; },
    board: () => boardPage(),
    team: () => [...proposal, teamCard(pg)],
    journal: () => [journalCard(pg), feed, ...needsYouCards(pg, 'past'), notes()],
    brief: () => [about],
  };
  return [h('div', { class: 'proj-back' }, back), head, ...needsYouCards(pg, 'open'), bar, ...(panes[view] || panes.chat)()];
}
// projView is the tab a project's page shows; it is kept while the app is open.
function projView(id) { return PROJ.views[id] || 'chat'; }
// ---------- a project's chat ----------
// The project's journal as a conversation: its staff's plans, results and reports as they happen, with what you write
// to one of them or to everyone, and their answers. The card is built once per project and kept, so a refresh of the
// page does not lose what is being typed or where the log is scrolled to.
const CHAT = { project: '', el: null, log: null, last: 0, staff: [], pending: [], status: '', work: true, to: '', timer: 0, busy: false, entries: [] };
function chatCard(pg) {
  const p = pg.project;
  if (CHAT.project === p.id && CHAT.el) { chatComposer(); return CHAT.el; }
  clearTimeout(CHAT.timer);
  Object.assign(CHAT, { project: p.id, last: 0, entries: [], staff: [], pending: [], status: p.status, to: '' });
  CHAT.log = h('div', { class: 'chat-log', role: 'log', 'aria-live': 'polite' });
  CHAT.wait = h('div', { class: 'chat-wait muted' });
  CHAT.compose = h('div', { class: 'chat-compose' });
  const work = h('input', { type: 'checkbox' }); work.checked = CHAT.work;
  work.addEventListener('change', () => { CHAT.work = work.checked; chatDraw(true); });
  CHAT.el = h('div', { class: 'card proj-head proj-chat' },
    h('div', { class: 'chat-top' }, h('h2', null, 'Chat', h('small', { text: 'with the team, and what they are doing' })), h('label', { class: 'check small' }, work, ' Work updates')),
    CHAT.log, CHAT.wait, CHAT.compose);
  chatComposer();
  chatPoll(true);
  return CHAT.el;
}
function chatComposer() {
  const live = CHAT.staff.filter((a) => !a.paused);
  if (!CHAT.staff.length) { CHAT.compose.replaceChildren(h('div', { class: 'field-note', text: 'Hire staff to chat with them: their updates show here as they work.' })); return; }
  if (CHAT.compose.querySelector('textarea')) { // keep what is being typed; only the choice of who may change
    const sel = CHAT.compose.querySelector('select');
    const want = [''].concat(live.map((a) => a.id)).join(',');
    if (sel && sel.dataset.ids === want) return;
  }
  const to = h('select', { class: 'rule-select', 'aria-label': 'To' }, h('option', { value: '', text: 'Everyone' }), live.map((a) => h('option', { value: a.id, text: a.name + (a.role ? ' · ' + a.role : '') })));
  to.dataset.ids = [''].concat(live.map((a) => a.id)).join(',');
  to.value = live.some((a) => a.id === CHAT.to) ? CHAT.to : '';
  to.addEventListener('change', () => { CHAT.to = to.value; });
  const old = CHAT.compose.querySelector('textarea');
  const box = h('textarea', { rows: '2', maxlength: '2000', placeholder: 'Ask how it is going, or what to do next… (@name writes to one of them)', 'aria-label': 'Message' });
  if (old) box.value = old.value;
  const send = h('button', { class: 'btn primary', type: 'button', text: 'Send' });
  const go = async () => {
    let text = box.value.trim(), agent = to.value;
    const m = text.match(/^@(\S+)\s+([\s\S]+)$/); // "@Kai how is it going?" writes to Kai
    if (m) { const a = live.find((x) => x.name.toLowerCase() === m[1].toLowerCase()); if (a) { agent = a.id; text = m[2].trim(); } }
    if (!text || CHAT.busy) { box.focus(); return; }
    CHAT.busy = true; send.disabled = true;
    try {
      const d = await api('/api/projects', { method: 'POST', body: { action: 'chat', id: CHAT.project, agent, text } });
      box.value = ''; chatTake(d);
    } catch (e) { failed(e); }
    CHAT.busy = false; send.disabled = false; box.focus();
  };
  send.addEventListener('click', go);
  box.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); go(); } });
  // On a phone the keyboard takes half the screen: keep the box and the newest messages above it.
  box.addEventListener('focus', () => setTimeout(() => { CHAT.compose.scrollIntoView({ block: 'end', behavior: 'smooth' }); CHAT.log.scrollTop = CHAT.log.scrollHeight; }, 350));
  CHAT.compose.replaceChildren(h('div', { class: 'chat-to' }, h('span', { class: 'muted', text: 'To' }), to), h('div', { class: 'send-box' }, box, send));
}
// A work update (a plan, what a card came to, a report, a question): a card of its own beside the staff member's face,
// its kind as a coloured tag, long ones folded to a few lines that open on a tap.
const WORK_TONE = { result: 'ok', approved: 'ok', action: 'brass', question: 'brass', declined: 'bad', plan: 'info', report: 'info', handoff: 'info' };
function chatWork(e, when) {
  const long = e.text.length > 280;
  const text = h('div', { class: 'chat-text' }, markdown(long ? e.text.slice(0, 279).trimEnd() + '…' : e.text));
  const body = h('div', { class: 'chat-msg work' },
    h('div', { class: 'chat-who' }, h('span', { class: 'pill ' + (WORK_TONE[e.kind] || ''), text: ENTRY_KIND[e.kind] || e.kind }), ' ' + (e.who || 'You') + ' · ' + when), text);
  if (long) {
    let open = false;
    const more = h('button', { type: 'button', class: 'link-btn', text: 'Show all' });
    more.addEventListener('click', () => { open = !open; text.replaceChildren(markdown(open ? e.text : e.text.slice(0, 279).trimEnd() + '…')); more.textContent = open ? 'Show less' : 'Show all'; });
    body.append(more);
  }
  return h('div', { class: 'chat-row' }, e.agent ? agentFace(e.agent, e.who, 32) : h('span', { class: 'chat-face-gap' }), body);
}
function chatTake(d) {
  if (!d) return;
  CHAT.staff = d.staff || []; CHAT.pending = d.pending || []; CHAT.status = d.status || CHAT.status;
  const fresh = (d.entries || []).filter((e) => e.id > CHAT.last);
  if (fresh.length) { CHAT.entries = CHAT.entries.concat(fresh).slice(-200); CHAT.last = fresh[fresh.length - 1].id; }
  chatComposer();
  chatDraw(fresh.length > 0);
}
function chatDraw(changed) {
  const atEnd = CHAT.log.scrollHeight - CHAT.log.scrollTop - CHAT.log.clientHeight < 60;
  if (changed) {
    const shown = CHAT.entries.filter((e) => CHAT.work || e.kind === 'chat' || e.kind === 'answer');
    const rows = [];
    let day = '';
    for (const e of shown) {
      if (e.day !== day) { day = e.day; rows.push(h('div', { class: 'chat-day', text: new Date(e.day + 'T12:00').toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long' }) })); }
      const when = fmtTime(new Date(e.at));
      if (e.kind === 'chat') rows.push(h('div', { class: 'chat-msg me' }, h('div', { class: 'chat-who', text: (e.who || 'You') + ' · ' + when }), h('div', { class: 'chat-text', text: e.text })));
      else if (e.kind === 'answer') rows.push(h('div', { class: 'chat-row' }, agentFace(e.agent || e.who, e.who, 32),
        h('div', { class: 'chat-msg them' }, h('div', { class: 'chat-who', text: e.who + ' · ' + when }), h('div', { class: 'chat-text' }, markdown(e.text)))));
      else rows.push(chatWork(e, when));
    }
    if (!rows.length) rows.push(h('div', { class: 'empty', text: CHAT.work ? 'Nothing yet. Write to one of the staff or to everyone. Their plans, results and reports show here as they happen.' : 'No messages yet.' }));
    CHAT.log.replaceChildren(...rows);
    if (atEnd || CHAT.first !== CHAT.project) { CHAT.log.scrollTop = CHAT.log.scrollHeight; CHAT.first = CHAT.project; }
  }
  const names = (l) => l.length < 2 ? l.join('') : l.slice(0, -1).join(', ') + ' and ' + l[l.length - 1];
  const answering = CHAT.pending.filter((x) => x.state === 'answering').map((x) => x.name), queued = CHAT.pending.filter((x) => x.state !== 'answering').map((x) => x.name);
  const parts = [];
  if (answering.length) parts.push(names(answering) + (answering.length > 1 ? ' are' : ' is') + ' answering…');
  if (queued.length) parts.push(CHAT.status === 'active' ? names(queued) + ' will answer when there is room.' : names(queued) + ' will answer once the project is active again (it is ' + CHAT.status + ').');
  CHAT.wait.textContent = parts.join(' ');
}
async function chatPoll(now) {
  clearTimeout(CHAT.timer);
  const project = CHAT.project;
  const visible = S.tab === 'projects' && projId() === project && !staffId() && CHAT.el && CHAT.el.isConnected;
  if ((now || visible) && !document.hidden) {
    try { const d = await api('/api/projects/' + encodeURIComponent(project) + '/chat?after=' + CHAT.last); if (CHAT.project === project) chatTake(d); }
    catch (e) { if (e instanceof AuthError) return; }
  }
  if (CHAT.project === project) CHAT.timer = setTimeout(() => chatPoll(false), CHAT.pending.length ? 3000 : 12000);
}
document.addEventListener('visibilitychange', () => { if (!document.hidden && CHAT.project) chatPoll(false); });

// Keep an open project's figures fresh while its cards work.
setInterval(() => {
  if (S.tab !== 'projects' || !S.sub || document.hidden) return;
  const busy = BOARD.project === projId() && BOARD.cards.some((c) => c.column === 'running' || c.column === 'ready');
  const planning = PROJ.page && (PROJ.page.today || []).some((t) => t.status === 'working' || (t.plan && t.plan.status === 'drafting'));
  if (busy || planning) refreshProjectSummary();
}, 8000);

// ---------- a project's staff ----------
// Staff are agents on one project's payroll: each has a role and a model, does the cards it is given on the project's
// board, and is hired only from a roster the person has seen. A proposal hires nobody until Hire is pressed.
function staffModel(pg, prof) { const ms = pg.models || []; return prof ? ms.find((m) => m.name === prof) : (ms.find((m) => !m.no_tools) || ms[0]); }
function staffCost(pg, list) {
  let total = 0, known = true;
  for (const a of list) { const m = staffModel(pg, a.profile); if (!m || !m.priced) { known = false; continue; } total += m.session * (pg.sessions_per_day || 3); }
  return { total, known };
}
function costLine(c, limit) {
  const lim = ' Its limit stays ' + money(limit) + ' a day.';
  return c.known ? 'About ' + money(c.total) + ' a day if each works a few sessions.' + lim : 'A model it uses has no price, so the cost cannot be estimated.' + lim;
}
function staffAccess(a) { return (a.read_only ? 'looks only' : 'can act, asking as usual') + ((a.scopes || []).length ? ' · ' + a.scopes.join(', ') : ''); }
async function teamAct(body, done) {
  const id = PROJ.page && PROJ.page.project && PROJ.page.project.id;
  if (!id) return null;
  try {
    const d = await api('/api/projects', { method: 'POST', body: { id, ...body } });
    if (PROJ.page && PROJ.page.project.id === id) Object.assign(PROJ.page, { team: d.team, models: d.models, team_cost: d.team_cost, team_cost_known: d.team_cost_known, project: d.project || PROJ.page.project,
      today: d.today, questions: d.questions, journal: d.journal, messages: d.messages, day: d.day, actions: d.actions, notes: d.notes });
    if (done) toast(done);
    renderProjects();
    if (staffId()) refreshProjectSummary(); // a staff member's page has its own notes and messages
    else loadBoard().then(() => renderProjects()); // the board's list of who can do a card has changed
    return d;
  } catch (e) { failed(e); return null; }
}
async function proposeStaff() {
  const pg = PROJ.page; if (!pg) return;
  const id = pg.project.id;
  PROJ.proposing = id; renderProjects();
  try {
    const d = await api('/api/projects', { method: 'POST', body: { id, action: 'propose_staff' } });
    PROJ.proposal = { project: id, items: (d.proposal || []).map((x) => ({ ...x, on: true })) }; PROJ.views[id] = 'team';
  } catch (e) { failed(e); }
  PROJ.proposing = ''; renderProjects();
}
function teamCard(pg) {
  const team = pg.team || [], room = (pg.max_team || 8) - team.length, p = pg.project;
  const card = h('div', { class: 'card proj-head' }, h('h2', null, 'Team', h('small', { text: team.length + ' of ' + (pg.max_team || 8) })));
  if (!team.length) card.append(h('div', { class: 'field-note', text: 'Nobody works here yet. Staff are agents kept to this project: each has a role and a model, and does the cards it is given. You see the roster, and change it, before anyone is hired.' }));
  else {
    card.append(h('div', { class: 'rows' }, team.map((a) => {
      const m = staffModel(pg, a.profile);
      const rm = h('button', { class: 'btn small', type: 'button', text: 'Let go' });
      let armed = false;
      rm.addEventListener('click', () => {
        if (!armed) { armed = true; rm.textContent = 'Tap again'; setTimeout(() => { armed = false; rm.textContent = 'Let go'; }, 4000); return; }
        teamAct({ action: 'let_go', agent: a.id }, a.name + ' has left the project.');
      });
      return h('div', { class: 'row staff-row' }, agentFace(a.id, a.name, 36),
        h('span', { class: 'grow' }, h('span', { class: 't', text: a.name + ' · ' + a.role }),
          h('span', { class: 's', text: (m ? m.name : 'the chat’s model') + ' · ' + staffAccess(a) })),
        a.paused ? h('span', { class: 'pill quiet', text: 'Paused' }) : null,
        p.lead === a.id ? h('span', { class: 'pill brass', title: 'Plans first, and may plan cards for the others', text: 'Lead' }) : null,
        h('span', { class: 'btn-row' },
          h('button', { class: 'btn small', type: 'button', text: 'Edit', onclick: () => openStaffForm(pg, a) }),
          h('button', { class: 'btn small', type: 'button', text: p.lead === a.id ? 'No lead' : 'Make lead', title: 'A lead plans first each day and may plan cards for the others, which wait for your approval in their plans',
            onclick: () => teamAct({ action: 'set_lead', agent: p.lead === a.id ? '' : a.id }, p.lead === a.id ? 'Nobody leads now.' : a.name + ' leads: they plan first, and may plan cards for the others.') }),
          h('button', { class: 'btn small', type: 'button', text: a.paused ? 'Resume' : 'Pause', onclick: () => teamAct({ action: 'pause_staff', agent: a.id, paused: !a.paused }, a.paused ? a.name + ' is back at work.' : a.name + ' is paused: their cards wait in Ready.') }),
          rm));
    })));
    card.append(h('div', { class: 'field-note', text: costLine({ total: pg.team_cost || 0, known: pg.team_cost_known !== false }, p.spend_per_day) }));
  }
  const acts = [];
  if (room > 0 && pg.can_propose) {
    const busy = PROJ.proposing === p.id;
    acts.push(h('button', { class: 'btn' + (team.length ? '' : ' primary'), type: 'button', disabled: busy, text: busy ? 'Thinking about who it needs…' : team.length ? 'Propose more staff' : 'Employ the staff this needs', onclick: proposeStaff }));
  }
  if (room > 0) acts.push(h('button', { class: 'btn', type: 'button', text: team.length ? 'Hire one more' : 'Hire one yourself', onclick: () => openStaffForm(pg, null) }));
  if (acts.length) card.append(h('div', { class: 'btn-row' }, acts));
  return card;
}
function proposalCard(pg) {
  const prop = PROJ.proposal, models = pg.models || [];
  const card = h('div', { class: 'card proj-head' }, h('h2', null, 'Proposed staff', h('small', { text: 'nobody is hired yet' })));
  const est = h('div', { class: 'field-note' });
  const hireBtn = h('button', { class: 'btn primary', type: 'button' });
  const refresh = () => {
    const on = prop.items.filter((x) => x.on);
    est.textContent = costLine(staffCost(pg, on), pg.project.spend_per_day);
    hireBtn.textContent = on.length ? 'Hire ' + on.length : 'Tick someone to hire';
    hireBtn.disabled = !on.length;
  };
  card.append(h('div', { class: 'field-note', text: 'Untick anyone it does not need, and change what you like. The model is picked by how demanding the work is: routine roles get the cheapest, demanding ones the strongest.' }));
  for (const x of prop.items) {
    const tick = h('input', { type: 'checkbox' }); tick.checked = x.on;
    const role = h('input', { type: 'text', maxlength: String(pg.max_role || 40), 'aria-label': 'Role' }); role.value = x.role;
    const name = h('input', { type: 'text', maxlength: '30', 'aria-label': 'Name' }); name.value = x.name;
    const how = h('textarea', { rows: '3', maxlength: String(pg.max_instructions || 1500), 'aria-label': 'What they do' }); how.value = x.instructions;
    const model = h('select', { class: 'rule-select', 'aria-label': 'Model' }, models.map((m) => h('option', { value: m.name, text: m.name + (m.no_tools ? ' · no tools (the phone\u2019s model)' : '') + (m.priced && !m.no_tools ? ' · about ' + money(m.session) + ' a session' : '') })));
    model.value = x.profile || ((models.find((m) => !m.no_tools) || models[0] || {}).name || ''); // never the phone's model unless chosen
    const look = h('input', { type: 'checkbox' }); look.checked = !!x.read_only;
    const box = h('div', { class: 'staff-prop' + (x.on ? '' : ' off') });
    tick.addEventListener('change', () => { x.on = tick.checked; box.classList.toggle('off', !x.on); refresh(); });
    role.addEventListener('input', () => { x.role = role.value; });
    name.addEventListener('input', () => { x.name = name.value; });
    how.addEventListener('input', () => { x.instructions = how.value; });
    model.addEventListener('change', () => { x.profile = model.value; refresh(); });
    look.addEventListener('change', () => { x.read_only = look.checked; });
    box.append(h('label', { class: 'check' }, tick, h('b', { text: ' Hire' })),
      h('div', { class: 'staff-grid' }, h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Role' }), role), h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Name' }), name)),
      h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'What they do' }), how),
      models.length > 1 ? h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Model' }), model) : null,
      h('label', { class: 'check' }, look, ' Looks only'),
      (x.scopes || []).length ? h('div', { class: 'field-note', text: 'Tool areas: ' + x.scopes.join(', ') }) : null);
    card.append(box);
  }
  hireBtn.addEventListener('click', async () => {
    const staff = prop.items.filter((x) => x.on).map(({ on, ...x }) => x);
    hireBtn.disabled = true;
    const d = await teamAct({ action: 'hire', staff }, 'Hired ' + staff.length + '. Give them cards on the board below.');
    if (d) PROJ.proposal = null; else hireBtn.disabled = false;
    renderProjects();
  });
  refresh();
  card.append(est, h('div', { class: 'btn-row' }, hireBtn, h('button', { class: 'btn', type: 'button', text: 'Discard', onclick: () => { PROJ.proposal = null; renderProjects(); } })));
  return card;
}
function openStaffForm(pg, a) {
  const body = openPanel(a ? a.name + ', ' + a.role : 'Hire one', pg.project.name);
  const models = pg.models || [];
  const role = h('input', { type: 'text', maxlength: String(pg.max_role || 40), placeholder: 'e.g. Marketer', autocomplete: 'off' });
  const name = h('input', { type: 'text', maxlength: '30', placeholder: 'e.g. Mia', autocomplete: 'off' });
  const how = h('textarea', { rows: '6', maxlength: String(pg.max_instructions || 1500), placeholder: 'What they do on this project and how. Every task they do is also given the project’s brief.' });
  const model = h('select', { class: 'rule-select', 'aria-label': 'Model' }, models.map((m) => h('option', { value: m.name, text: m.name + (m.no_tools ? ' · no tools (the phone\u2019s model)' : '') + (m.priced && !m.no_tools ? ' · about ' + money(m.session) + ' a session' : '') })));
  const look = h('input', { type: 'checkbox' });
  const ownHours = h('input', { type: 'checkbox' });
  const oStart = h('input', { type: 'time', 'aria-label': 'Their day starts' }), oEnd = h('input', { type: 'time', 'aria-label': 'Their day ends' }), oWeek = h('input', { type: 'checkbox' });
  const ph = pg.project.hours && pg.project.hours.start ? pg.project.hours : { start: '09:00', end: '17:00', weekends: true };
  const oh = a && a.hours ? a.hours : ph;
  ownHours.checked = !!(a && a.hours); oStart.value = oh.start; oEnd.value = oh.end; oWeek.checked = !!oh.weekends;
  const hoursBox = h('div', { class: 'field', hidden: !ownHours.checked }, h('div', { class: 'staff-grid' }, oStart, oEnd), h('label', { class: 'check' }, oWeek, ' Weekends'));
  ownHours.addEventListener('change', () => { hoursBox.hidden = !ownHours.checked; });
  const scopes = (pg.scope_groups || []).map((g) => { const c = h('input', { type: 'checkbox', value: g }); return { g, c, label: h('label', { class: 'check' }, c, ' ' + g) }; });
  const usual = (models.find((m) => !m.no_tools) || models[0] || {}).name || ''; // the phone's model only when chosen
  model.value = usual;
  if (a) { role.value = a.role; name.value = a.name; how.value = a.instructions; model.value = a.profile || usual; look.checked = !!a.read_only; for (const x of scopes) x.c.checked = (a.scopes || []).includes(x.g); }
  const save = h('button', { class: 'btn primary', type: 'button', text: a ? 'Save' : 'Hire' });
  save.addEventListener('click', async () => {
    const member = { role: role.value, name: name.value, instructions: how.value, profile: model.value, read_only: look.checked, scopes: scopes.filter((x) => x.c.checked).map((x) => x.g),
      hours: ownHours.checked ? { start: oStart.value, end: oEnd.value, weekends: oWeek.checked } : null };
    save.disabled = true;
    const d = a ? await teamAct({ action: 'update_staff', agent: a.id, member }, 'Saved.') : await teamAct({ action: 'hire', staff: [{ ...member, weight: 'routine' }] }, 'Hired ' + member.name + '.');
    if (d) closePanel(); else save.disabled = false;
  });
  body.replaceChildren(h('div', { class: 'card chan-form' },
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Role' }), role),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Name' }), name),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'What they do' }), how),
    models.length > 1 ? h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Model' }), model) : null,
    scopes.length ? h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Tool areas they may use (none ticked = all)' }), h('div', null, scopes.map((x) => x.label))) : null,
    h('label', { class: 'check' }, look, ' Looks only: reads and searches; nothing that asks for approval is open to them'),
    h('label', { class: 'check' }, ownHours, ' Their own working hours (otherwise the project’s, ' + ph.start + '–' + ph.end + ')'), hoursBox,
    h('div', { class: 'field-note', text: 'They work inside the same safety rules as the rest of Talaria, and only on this project’s cards.' }),
    h('div', { class: 'btn-row' }, save)));
  (a ? how : role).focus();
}

// ---------- a project's day ----------
// Today: each staff member's plan (approve or decline it), and a word to one of them or to everyone. Their questions
// wait with a reply box; the journal keeps what happened, day by day.
const PLAN_STATE = { drafting: 'Planning its day…', waiting: 'Plan waiting for you', approved: 'Plan approved', declined: 'Plan declined', idle: 'Nothing planned today' };
const ENTRY_KIND = { plan: 'Plan', approved: 'Approved', declined: 'Declined', result: 'Card', report: 'Report', instruction: 'Instruction', question: 'Question', reply: 'Your answer', handoff: 'Handed on', action: 'Needs you', chat: 'Chat', answer: 'Answer' };
function sendBox(label, placeholder, send) {
  const box = h('textarea', { rows: '2', maxlength: '2000', placeholder, 'aria-label': label });
  const btn = h('button', { class: 'btn small', type: 'button', text: 'Send' });
  btn.addEventListener('click', async () => {
    if (!box.value.trim()) { box.focus(); return; }
    btn.disabled = true;
    if (await send(box.value)) box.value = '';
    btn.disabled = false;
  });
  return h('div', { class: 'send-box' }, box, btn);
}
const STAFF_STATE = { working: 'Working', waiting: 'Plan waiting for you', idle: 'Idle', off: 'Off now', paused: 'Paused' };
function staffHref(pg, id) { return '#projects/' + encodeURIComponent(pg.project.id) + '/' + encodeURIComponent(id); }
// A staff member's state now: what it is working on (with Watch), or that its plan waits, or that it is idle or off.
function staffStatus(t) {
  const tone = t.status === 'waiting' ? 'brass' : t.status === 'working' ? 'ok' : 'quiet';
  const out = [h('span', { class: 'pill ' + tone, text: STAFF_STATE[t.status] || t.status })];
  if (t.running) {
    out.push(h('span', { class: 'muted', text: ' on “' + boardLine(t.running.title, 60) + '”' }));
    if (t.running.job && RUNS.on) out.push(h('button', { class: 'btn small', type: 'button', text: 'Watch', onclick: () => openRun(t.running.job) }));
  }
  return out;
}
// The cards of a plan that waits: each can be changed, moved up or down, given to someone else, or taken out.
function planCardRows(pg, t) {
  return h('ol', { class: 'day-cards' }, t.proposed.map((c, i) => h('li', null,
    h('div', null, h('b', { text: c.title }), c.body ? h('span', { class: 'muted', text: ' — ' + boardLine(c.body, 160) }) : null),
    h('div', { class: 'btn-row tight' },
      h('button', { class: 'btn small', type: 'button', text: '↑', title: 'Earlier', disabled: i === 0, onclick: () => teamAct({ action: 'plan_card_move', card: c.id, dir: 'up' }) }),
      h('button', { class: 'btn small', type: 'button', text: '↓', title: 'Later', disabled: i === t.proposed.length - 1, onclick: () => teamAct({ action: 'plan_card_move', card: c.id, dir: 'down' }) }),
      h('button', { class: 'btn small', type: 'button', text: 'Change', onclick: () => openPlanCard(pg, t, c) }),
      h('button', { class: 'btn small', type: 'button', text: 'Take out', onclick: () => teamAct({ action: 'plan_card_remove', card: c.id }, 'Taken out of the plan.') })))));
}
function openPlanCard(pg, t, c) {
  const body = openPanel('Change a planned card', t.name + '’s plan');
  const title = h('input', { type: 'text', maxlength: '120', autocomplete: 'off' }); title.value = c.title;
  const detail = h('textarea', { rows: '6', maxlength: '4000' }); detail.value = c.body || '';
  const who = h('select', { class: 'rule-select', 'aria-label': 'Who does it' }, (pg.team || []).map((a) => h('option', { value: a.name, text: a.name + ' · ' + a.role })));
  who.value = c.agent;
  const note = h('textarea', { rows: '2', maxlength: '2000', placeholder: 'Optional: a word to them about this card, read at their next session' });
  const save = h('button', { class: 'btn primary', type: 'button', text: 'Save' });
  save.addEventListener('click', async () => {
    save.disabled = true;
    const d = await teamAct({ action: 'plan_card', card: c.id, title: title.value, body: detail.value, who: who.value }, 'Changed.');
    const to = (pg.team || []).find((a) => a.name === who.value);
    if (d && note.value.trim() && to) await teamAct({ action: 'instruct', agent: to.id, text: 'About “' + title.value.trim() + '”: ' + note.value.trim() });
    if (d) closePanel(); else save.disabled = false;
  });
  body.append(
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Title' }), title),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'What to do' }), h('div', { class: 'field-note', text: 'A fresh session does it, remembering nothing else, so say everything it needs.' }), detail),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'Who does it' }), who),
    h('div', { class: 'field' }, h('span', { class: 'field-label', text: 'A word to them' }), note),
    h('div', { class: 'btn-row' }, save));
}
function approveRow(pg, t) {
  const decline = h('button', { class: 'btn small', type: 'button', text: 'Decline' });
  decline.addEventListener('click', () => {
    const why = prompt('Tell ' + t.name + ' why (optional): it reads this before planning again.');
    if (why === null) return;
    teamAct({ action: 'decline_plan', agent: t.agent, day: pg.day, why }, 'Declined.');
  });
  const n = (t.proposed || []).length;
  return h('div', { class: 'btn-row' },
    h('button', { class: 'btn small primary', type: 'button', text: n ? 'Approve ' + n : 'Approve', onclick: () => teamAct({ action: 'approve_plan', agent: t.agent, day: pg.day }, n ? 'Approved: its cards are in Ready.' : 'Approved.') }),
    t.plan && t.plan.status === 'waiting' ? decline : null);
}
function todayRow(pg, t, linked) {
  const plan = t.plan;
  const name = linked ? h('a', { href: staffHref(pg, t.agent) }, h('b', { text: t.name })) : h('b', { text: t.name });
  const row = h('div', { class: 'day-row' },
    h('div', { class: 'day-head' }, name, h('span', { class: 'muted', text: ' · ' + t.role + ' · ' + t.hours }), h('span', { class: 'day-state' }, ...staffStatus(t))));
  if (plan) row.append(h('div', { class: 'day-why' }, h('span', { class: 'muted', text: (PLAN_STATE[plan.status] || plan.status) + (plan.why ? ': ' : '') }), plan.why || ''));
  else if (t.working && t.status !== 'paused') row.append(h('div', { class: 'day-why muted', text: 'It plans its day soon.' }));
  if ((t.proposed || []).length) row.append(planCardRows(pg, t));
  if ((t.proposed || []).length || (plan && plan.status === 'waiting')) row.append(approveRow(pg, t));
  row.append(sendBox('Tell ' + t.name, 'Tell ' + t.name + '… (read at the start of their next session)', (text) => teamAct({ action: 'instruct', agent: t.agent, text }, 'Sent to ' + t.name + '.')));
  return row;
}
function todayCards(pg) {
  const today = pg.today || [];
  if (!today.length) return [];
  const card = h('div', { class: 'card proj-head' }, h('h2', null, 'Today', h('small', { text: pg.day || '' })));
  for (const t of today) card.append(todayRow(pg, t, true));
  card.append(h('div', { class: 'day-row' }, h('b', { text: 'The whole team' }),
    sendBox('Tell the whole team', 'Tell everyone… (each reads it at the start of their next session)', (text) => teamAct({ action: 'instruct', text }, 'Sent to the team.'))));
  const out = [card];
  const qs = pg.questions || [];
  if (qs.length) {
    out.push(h('div', { class: 'card proj-head' }, h('h2', null, 'Questions for you', h('small', { text: String(qs.length) })),
      qs.map((q) => h('div', { class: 'day-row' }, h('div', null, h('b', { text: q.who + ': ' }), q.text), h('span', { class: 'muted', text: fmtWhen(new Date(q.at)) }),
        sendBox('Answer ' + q.who, 'Your answer to ' + q.who + '…', (text) => teamAct({ action: 'reply', question: q.id, text }, 'Answered.'))))));
  }
  return out;
}
// Notes you can change: the project's (agent '') or one staff member's own.
function notesCard(pg, agent, text, max, title, about) {
  const box = h('textarea', { rows: '6', maxlength: String(max || 16384), 'aria-label': title, placeholder: 'Nothing yet.' }); box.value = text || '';
  const save = h('button', { class: 'btn small', type: 'button', text: 'Save' });
  save.addEventListener('click', async () => { save.disabled = true; await teamAct({ action: 'set_notes', agent, text: box.value }, 'Saved.'); save.disabled = false; });
  return h('div', { class: 'card proj-head' }, h('h2', null, title), h('div', { class: 'field-note', text: about }), box, h('div', { class: 'btn-row' }, save));
}
// One staff member's page: its day, what it wants to do next, what waits for its next plan, its notes, what you told
// it and its journal.
function staffPage() {
  const pg = PROJ.page;
  const pid = projId(), aid = staffId();
  const back = h('a', { class: 'btn small', href: '#projects/' + encodeURIComponent(pid), text: '‹ ' + (pg && pg.project ? pg.project.name : 'Project') });
  const t = pg && (pg.today || []).find((x) => x.agent === aid);
  const a = pg && (pg.team || []).find((x) => x.id === aid);
  if (!t || !a) return [h('div', { class: 'btn-row' }, back), h('div', { class: 'card empty', text: 'They are not on this project’s staff.' })];
  const day = h('div', { class: 'card proj-head' }, h('h2', { class: 'with-face' }, agentFace(a.id, a.name, 34), a.name, h('small', { text: a.role })), todayRow(pg, t, false));
  const next = h('div', { class: 'card proj-head' }, h('h2', null, 'Wants to do next'));
  if (!t.next.length) next.append(h('div', { class: 'empty', text: 'Its next report says. Until then, you can add things to its next plan below.' }));
  else next.append(h('div', { class: 'rows' }, t.next.map((x) => h('div', { class: 'staff-row' }, h('span', { class: 'grow', text: x }),
    h('button', { class: 'btn small', type: 'button', text: 'Add to next plan', disabled: t.wishes.some((w) => w.text === x), onclick: () => teamAct({ action: 'wish', agent: aid, text: x }, 'Its next plan is given it.') })))));
  const wishes = h('div', { class: 'card proj-head' }, h('h2', null, 'For its next plan', h('small', { text: String(t.wishes.length) })),
    h('div', { class: 'field-note', text: 'Given to it when it next plans its day; each becomes a card, or it says why not.' }));
  if (t.wishes.length) wishes.append(h('div', { class: 'rows' }, t.wishes.map((w) => h('div', { class: 'staff-row' }, h('span', { class: 'grow', text: w.text }),
    h('button', { class: 'btn small', type: 'button', text: 'Remove', onclick: () => teamAct({ action: 'drop_wish', agent: aid, wish: w.id }) })))));
  wishes.append(sendBox('Add to its next plan', 'Something to put in its next plan…', (text) => teamAct({ action: 'wish', agent: aid, text }, 'Added to its next plan.')));
  const told = h('div', { class: 'card proj-head' }, h('h2', null, 'What you told it'));
  const msgs = pg.told || [];
  if (!msgs.length) told.append(h('div', { class: 'empty', text: 'Nothing yet.' }));
  else told.append(h('div', { class: 'rows' }, msgs.map((m) => h('div', { class: 'feed-row' },
    h('span', { class: 'when', text: fmtWhen(new Date(m.at)) + (m.team ? ' · to everyone' : '') + ' · ' + (m.read ? 'read' : 'not read yet') }),
    h('div', { class: 'run-result journal-text', text: m.text })))));
  return [h('div', { class: 'btn-row' }, back), day, next, wishes,
    notesCard(pg, aid, pg.own_notes, pg.max_own_notes, 'Its working notes', 'Given to it at the start of every session. It adds to them with note_mine; you can change them.'),
    told, journalCard(pg, '14 days')];
}
// Needs you: what staff wanted to do that needs your approval. Each was kept exactly as asked; allowing it runs that
// call as it is, later, without asking a model again.
const ACTION_STATE = { allowed: 'Allowed: starts when there is room', running: 'Running now', done: 'Done', failed: 'Failed', refused: 'Not allowed', expired: 'Not answered in a week' };
const POST_EDIT = {};
// part is 'open' (waiting for you, or allowed and not run yet: shown above the tabs, only when there is any) or 'past'
// (how earlier ones ended, in the Journal tab, one line each until opened).
function needsYouCards(pg, part) {
  const acts = pg.actions || [];
  const open = acts.filter((a) => a.status === 'pending'), moving = acts.filter((a) => a.status === 'allowed' || a.status === 'running'), past = acts.filter((a) => !['pending', 'allowed', 'running'].includes(a.status));
  if (part === 'past') {
    if (!past.length) return [];
    return [h('div', { class: 'card proj-head' }, h('h2', null, 'Earlier requests', h('small', { text: 'what you allowed or not, and how it went' })),
      h('div', { class: 'rows' }, past.slice(0, 10).map((a) => h('details', { class: 'req-row' },
        h('summary', null, h('span', { class: 'req-state ' + (a.status === 'done' ? 'ok' : a.status === 'failed' ? 'bad' : '') , text: ACTION_STATE[a.status] || a.status }),
          h('span', { class: 'req-what', text: a.who + ' · ' + (a.tool === 'social_post' ? 'a post' : a.tool) + ': ' + boardLine(a.shown, 90) }),
          h('span', { class: 'when', text: a.settled ? fmtWhen(new Date(a.settled)) : '' })),
        h('pre', { class: 'action-shown', text: a.shown + (a.result ? '\n\n' + boardLine(a.result, 600) : '') })))))];
  }
  if (!open.length && !moving.length) return [];
  const card = h('div', { class: 'card proj-head needs-you' }, h('h2', null, 'Needs you', h('small', { text: open.length ? open.length + ' waiting' : 'allowed, waiting for room' })));
  if (open.length) card.append(h('div', { class: 'field-note', text: 'Your staff wanted to do these, which need your OK. Each is kept exactly as asked: allowing it does just that, as shown.' }));
  for (const a of open) {
    const refuse = h('button', { class: 'btn small', type: 'button', text: 'Don’t allow' });
    refuse.addEventListener('click', () => {
      const why = prompt('Tell ' + a.who + ' why (optional):');
      if (why === null) return;
      teamAct({ action: 'refuse_action', action_id: a.id, why }, 'Not allowed: ' + a.who + ' is told.');
    });
    // A post can be edited before it is allowed: it goes out as you leave it here.
    let post = null, orig = '';
    if (a.tool === 'social_post') {
      orig = a.post || '';
      post = h('textarea', { class: 'post-edit', rows: Math.min(12, Math.max(3, orig.split('\n').length + 1)), 'aria-label': 'The post' });
      post.value = POST_EDIT[a.id] ?? orig; // what you have typed so far outlives the page being drawn again
      post.addEventListener('input', () => { POST_EDIT[a.id] = post.value; });
    }
    const head = post ? (a.shown || '').split('\n')[0] : '';
    card.append(h('div', { class: 'day-row' },
      h('div', { class: 'day-head' }, h('b', { text: a.who }), h('span', { class: 'muted', text: ' · ' + (post ? 'a post' : a.tool) + ' · ' + fmtWhen(new Date(a.at)) })),
      a.flagged ? h('div', { class: 'note', text: 'Asked after reading outside content (a page, a mail or another agent’s work): check it was not steered.' }) : null,
      post ? h('div', { class: 'field-note', text: head + ' You can change it here first: it goes out exactly as you leave it.' }) : h('pre', { class: 'action-shown', text: a.shown }),
      post,
      post && a.post_add ? h('div', { class: 'muted', text: 'Then, on a line of its own: ' + a.post_add }) : null,
      post && a.post_image ? h('div', { class: 'muted', text: ((a.shown || '').split('\n').find(l => l.startsWith('With the picture:')) || 'With a picture') + ' (it goes with the post as it is)' }) : null,
      post && a.post_image ? h('img', { class: 'post-pic', src: '/api/files/' + encodeURIComponent(a.post_image), alt: 'the picture that goes with the post' }) : null,
      a.why ? h('div', { class: 'muted', text: a.why }) : null,
      h('div', { class: 'btn-row' },
        h('button', { class: 'btn small primary', type: 'button', text: post ? 'Allow and post' : 'Allow', onclick: () => {
          const body = { action: 'allow_action', action_id: a.id };
          if (post && post.value.trim() !== orig.trim()) {
            if (!post.value.trim()) { toast('The post is empty.'); return; }
            body.text = post.value;
          }
          teamAct(body, post ? 'Allowed: it is posted as soon as the project has room.' : 'Allowed: it runs as soon as the project has room.');
        } }),
        refuse)));
  }
  for (const a of moving) {
    card.append(h('div', { class: 'feed-row' }, h('span', { class: 'when', text: a.who + ' · ' + (ACTION_STATE[a.status] || a.status) + (a.settled ? ' · ' + fmtWhen(new Date(a.settled)) : '') }),
      h('div', { class: 'run-result journal-text', text: a.tool + ': ' + boardLine(a.shown, 200) + (a.result ? '\n' + boardLine(a.result, 300) : '') })));
  }
  return [card];
}
function journalCard(pg, span) {
  const card = h('div', { class: 'card proj-head' }, h('h2', null, 'Journal', h('small', { text: span || 'last few days' })));
  const entries = pg.journal || [];
  if (!entries.length) { card.append(h('div', { class: 'empty', text: 'Nothing yet. Plans, what each card came to, reports and your instructions are kept here, day by day, for 90 days.' })); return card; }
  let day = '';
  const rows = h('div', { class: 'rows' });
  for (const e of entries) {
    if (e.day !== day) { day = e.day; rows.append(h('div', { class: 'journal-day', text: new Date(e.day + 'T12:00').toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long' }) })); }
    rows.append(h('div', { class: 'feed-row' },
      h('span', { class: 'when', text: fmtTime(new Date(e.at)) + ' · ' + (e.who || 'you') + ' · ' + (ENTRY_KIND[e.kind] || e.kind) }),
      h('div', { class: 'run-result journal-text', text: e.text.length > 900 ? e.text.slice(0, 899) + '…' : e.text })));
  }
  card.append(rows);
  return card;
}
