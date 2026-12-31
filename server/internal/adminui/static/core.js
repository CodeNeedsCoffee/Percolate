'use strict';
// Signs in with an emailed code and a second factor. Data comes from the database's admin
// functions; this server only does what needs its service key or its disk.
let server = null;
let token = sessionStorage.getItem('token');
let page = 'Overview';
const pages = {};
const $ = id => document.getElementById(id);

// all text goes through textContent, so nothing from the server is ever read as markup
function el(tag, props, ...kids) {
  const e = Object.assign(document.createElement(tag), props || {});
  e.append(...kids.flat(Infinity).filter(k => k !== null && k !== undefined && k !== false));
  return e;
}
const h1 = text => el('h1', { textContent: text, tabIndex: -1 });
const h2 = text => el('h2', { textContent: text });
const note = text => el('p', { className: 'soft', textContent: text });
const row = (title, sub, ...rest) => {
  const acts = rest.flat().filter(Boolean); // several controls stay together when a narrow screen wraps them
  return el('div', { className: 'row' }, el('div', { className: 'text' }, el('b', { textContent: title }),
    [sub].flat().filter(Boolean).map(s => (s instanceof Node ? s : el('small', { textContent: s })))),
  acts.length > 1 ? el('div', { className: 'acts' }, acts) : acts);
};
// a word as well as a color: bad, warn or ok
const tag = (kind, text) => el('span', { className: 'tag ' + kind, textContent: text });
const tagged = (kind, text, r) => { r.prepend(tag(kind, text)); return r; };
const list = (rows, empty) => el('div', { className: 'list' }, rows.length ? rows : row(empty || 'Nothing here yet'));
// a row of fields and what to do with them; Enter in a field presses the first button
const tools = (...kids) => {
  const t = el('div', { className: 'tools' }, ...kids);
  t.onkeydown = e => {
    const first = t.querySelector('button.btn');
    if (e.key !== 'Enter' || e.target.tagName !== 'INPUT' || e.target.type === 'checkbox' || e.target.type === 'file' || !first) return;
    e.preventDefault();
    first.click();
  };
  return t;
};
const back = (label, run) => el('div', { className: 'tools back' }, button(label, async () => {
  if (history.state && history.state.sub) return history.back(); // popstate asks and redraws
  if (await leave()) await run();
}));
let toastTimer;
function toast(text, seconds = 3.5) {
  $('toast').hidden = false;
  $('toast').textContent = text;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { $('toast').hidden = true; }, seconds * 1000);
}
// the server works in UTC: say what that is where the reader is
const nightly = h => {
  const d = new Date();
  d.setUTCHours(h, 0, 0, 0);
  return `${h}:00 UTC (${clock(d)} your time)`;
};
const clock = t => new Date(t).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
function when(t) {
  if (!t) return 'never';
  const d = new Date(t), now = new Date();
  const days = Math.round((new Date(now).setHours(0, 0, 0, 0) - new Date(d).setHours(0, 0, 0, 0)) / 864e5);
  const day = { 0: 'today', 1: 'yesterday', '-1': 'tomorrow' }[days] ||
    d.toLocaleDateString([], { day: 'numeric', month: 'short', year: d.getFullYear() === now.getFullYear() ? undefined : 'numeric' });
  return `${day}, ${clock(d)}`;
}
const size = n => (n == null ? '' : n >= 1e12 ? +(n / 1e12).toFixed(1) + ' TB' : n >= 1e9 ? +(n / 1e9).toFixed(1) + ' GB' : n >= 1e6 || !n ? Math.round(n / 1e6) + ' MB' : Math.ceil(n / 1e3) + ' kB');
const capital = text => text[0].toUpperCase() + text.slice(1);
const day = t => new Date(t + 'T00:00').toLocaleDateString([], { day: 'numeric', month: 'short', year: 'numeric' });
const first8 = found => (found.length > 8 ? note('The first 8. Type more of the title to see others.') : '');
const count = (n, one, many) => `${n} ${n === 1 ? one : many || one + 's'}`;
const names3 = list => new Intl.ListFormat('en').format(list);

function failed(err) {
  if (err.status === 401) signOut('Your sign-in ended. Sign in again to carry on.');
  else toast(err.message, 8);
}

// a button that runs something once at a time and says what went wrong
function button(label, onclick, kind) {
  const b = el('button', { className: 'btn' + (kind ? ' ' + kind : ''), type: 'button', textContent: label });
  b.onclick = async () => {
    b.disabled = true;
    try { await onclick(); } catch (err) { failed(err); }
    b.disabled = false;
    if (b.isConnected && document.activeElement === document.body) b.focus();
  };
  return b;
}

// asks in a dialog of the page's own. Gives back true, or the text when there is a field; null if they back out
function ask(question, text, label, kind, asked) {
  const d = $('ask');
  const no = el('button', { className: 'btn', type: 'button', textContent: label.startsWith('Cancel') ? 'Keep it' : 'Cancel', onclick: () => d.close('') });
  const yes = el('button', { className: 'btn main' + (kind === 'danger' ? ' danger' : ''), textContent: label });
  const f = el('form', { method: 'dialog' }, el('h2', { id: 'ask-title', textContent: question }), text ? note(text) : null,
    asked ? field(asked.ariaLabel, asked) : null, el('div', { className: 'answers' }, no, yes));
  f.onsubmit = e => {
    e.preventDefault();
    if (!asked || valid(asked)) d.close('yes');
  };
  d.replaceChildren(f);
  d.returnValue = '';
  d.showModal();
  (asked || (kind === 'danger' ? no : yes)).focus();
  if (asked) asked.select();
  return new Promise(resolve => {
    d.onclose = () => resolve(d.returnValue !== 'yes' ? null : asked ? asked.value.trim() : true);
  });
}
const danger = (label, question, run, text, verb) => button(label, async () => { if (await ask(question, text, verb || label, 'danger')) await run(); }, 'danger');
const careful = (label, question, run, text, verb) => button(label, async () => { if (await ask(question, text, verb || label)) await run(); });

// checks fields and marks the first that isn't right
function valid(...controls) {
  for (const c of controls) {
    const empty = c.required && !c.value.trim();
    if (!empty && c.checkValidity()) continue;
    const { min, max, ariaLabel: what } = c;
    const problem = empty ? `Fill in “${what}” first.` : c.type === 'email' ? 'Write a whole email address, like name@example.com.'
      : c.type !== 'number' ? `“${what}” isn’t filled in right.` : min && max ? `“${what}” has to be a whole number from ${min} to ${max}.` : `“${what}” has to be a number${min ? ', ' + min + ' or more' : ''}.`;
    c.ariaInvalid = 'true';
    c.addEventListener('input', () => { c.ariaInvalid = null; }, { once: true });
    c.focus();
    toast(problem, 8);
    return false;
  }
  return true;
}
const needed = control => Object.assign(control, { required: true });
// something already chosen, that a press takes away again
function chip(text, run) {
  const b = button('', run, 'chip');
  b.ariaLabel = 'Remove ' + text;
  const x = document.createElementNS('http://www.w3.org/2000/svg', 'svg'), path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
  x.setAttribute('viewBox', '0 0 10 10');
  path.setAttribute('d', 'M1 1l8 8M9 1L1 9');
  x.append(path);
  b.append(text, x);
  return b;
}
const input = (label, value, type) => el('input', { type: type || 'text', value: value ?? '', ariaLabel: label });
const amount = (label, value, min = 0, max = '') => el('input', { type: 'number', value: value ?? '', ariaLabel: label, min, max, required: true });
const optional = (label, value, min, max) => el('input', { type: 'number', value: value ?? '', ariaLabel: label, min, max });
const field = (label, control) => el('label', { className: 'field' }, el('span', { textContent: label }), control);
const check = (label, checked) => { const box = el('input', { type: 'checkbox', checked: !!checked }); return { box, label: el('label', {}, box, label) }; };
const box = (label, checked, disabled) => el('input', { type: 'checkbox', checked: !!checked, disabled: !!disabled, ariaLabel: label });
const select = (label, options, value) => {
  const s = el('select', { ariaLabel: label }, options.map(([v, t]) => el('option', { value: v, textContent: t })));
  if (value != null) s.value = value; // otherwise the first one
  return s;
};

// saves a control as soon as it changes, one save at a time, and puts it back if that fails
let saving = Promise.resolve();
function live(control, save) {
  const key = control.type === 'checkbox' ? 'checked' : 'value';
  let last = control[key];
  control.onchange = () => {
    if (!valid(control)) return;
    const now = control[key];
    saving = saving.then(async () => {
      try {
        await save(now);
        last = now;
        toast('Saved');
      } catch (err) {
        control[key] = last;
        failed(err);
      }
    });
  };
  return control;
}

// turns the services' own error text into something to act on
const PROBLEMS = {
  otp_expired: 'That code is wrong or too old. Check the newest email, or start over for a new code.',
  mfa_verification_failed: 'That code didn’t match. Wait for the next one in your app and try it.',
  otp_disabled: 'No account uses that address. Check the spelling, or use the one you signed up with.',
  over_email_send_rate_limit: 'A code was just sent. Wait a minute before asking for another.',
};
function explain(status, body) {
  const raw = (body && (body.error || body.msg || body.message)) || '';
  if (body && PROBLEMS[body.error_code]) return PROBLEMS[body.error_code];
  if (status === 429) return 'Too many tries. Wait a few minutes, then try again.';
  if (/duplicate key/.test(raw)) return 'That’s already there.';
  if (/row-level security|permission denied/.test(raw)) return 'You’re not allowed to do that.';
  if (/violates|invalid input|out of range/.test(raw)) return 'The server can’t accept one of those values. Check them and try again.';
  if (!raw) return status >= 500 ? 'The server had a problem. Try again, or look at the warnings under Server.' : 'That didn’t work. Try again.';
  return capital(raw) + (/[.!?]$/.test(raw) ? '' : '.');
}
async function reach(url, options) {
  try { return await fetch(url, options); } catch { throw new Error('Couldn’t reach the server. Check your connection, then try again.'); }
}
async function call(url, options = {}, auth = token) {
  if (auth && auth === token) { await fresh(); auth = token; }
  const headers = { 'Content-Type': 'application/json', apikey: server ? server.supabase_anon_key : '', ...options.headers };
  if (auth) headers.Authorization = 'Bearer ' + auth;
  const res = await reach(url, { ...options, headers });
  const body = await res.json().catch(() => null);
  if (!res.ok) throw Object.assign(new Error(explain(res.status, body)), { status: res.status, code: body && body.code });
  return body;
}
const send = (url, body, method, headers) => call(url, { method: method || (body ? 'POST' : 'GET'), body: body ? JSON.stringify(body) : undefined, headers });
const authCall = (path, body, method = 'POST') => send(server.auth_url + path, body, method);
// a root account works nowhere but here, so the database and the server are told where this is
const HERE = { 'X-Percolate-Page': 'admin' };
const api = (path, body, method) => send('/api/v1' + path, body, method, HERE);
const rpc = (name, args) => send(server.supabase_url + '/rest/v1/rpc/' + name, args || {}, 'POST', HERE);
const rest = (path, body, method, headers) => send(server.supabase_url + '/rest/v1/' + path, body, method, { ...HERE, ...headers });
const me = () => JSON.parse(atob(token.split('.')[1].replace(/-/g, '+').replace(/_/g, '/')));

// key names what is on screen: coming to something new starts at its top, redrawing it doesn't
let shown = '';
function show(key, ...nodes) {
  $('main').replaceChildren(...nodes.flat(Infinity).filter(Boolean));
  $('main').ariaBusy = 'false';
  $('main').className = $('nav').hidden ? 'door' : '';
  const heading = $('main').querySelector('h1');
  if (heading) document.title = $('nav').hidden ? 'Percolate admin' : heading.textContent + ' · Percolate admin';
  if (key === shown) return;
  shown = key;
  if (SUB.test(key) && !(history.state && history.state.sub)) history.pushState({ sub: true }, '', '#' + page + '/open');
  here = location.hash;
  window.scrollTo(0, 0);
  if (heading && document.activeElement === document.body) heading.focus({ preventScroll: true });
}
// set while something typed hasn't been saved: a function that says whether it still differs
let unsaved = null;
async function leave() {
  if (unsaved && unsaved() && !await ask('Leave without saving?', 'What you changed here will be lost.', 'Leave', 'danger')) return false;
  unsaved = null;
  return true;
}
addEventListener('beforeunload', e => { if (unsaved && unsaved()) e.preventDefault(); });

async function go(p) {
  if (!await leave()) return;
  page = p;
  if (location.hash !== '#' + p) history.pushState(null, '', '#' + p);
  return render();
}
// a book, member or collection opened from a section: Back closes it and stays on the page
const SUB = /^(book|member|collection) /;
let here = '';
addEventListener('popstate', async () => {
  if (!token || $('nav').hidden) return;
  if (!await leave()) return history.pushState({ sub: true }, '', here);
  page = fromAddress();
  render();
});
const fromAddress = () => SECTIONS.find(s => '#' + s === location.hash.split('/')[0]) || 'Overview';

const SECTIONS = ['Overview', 'Members', 'Books', 'Wishes', 'Sharing', 'Import', 'Jobs', 'Duplicates', 'Reports', 'Backups', 'Updates', 'Server', 'Settings'];
let counts = {};
function drawNav() {
  const nav = $('nav');
  if (!nav.childElementCount) {
    nav.append(el('strong', { textContent: 'Percolate' }),
      ...SECTIONS.map(p => el('button', { type: 'button', id: 'nav-' + p, onclick: () => go(p) }, p, el('small'))),
      el('button', { type: 'button', className: 'out', textContent: 'Sign out', onclick: leaveForGood }));
  }
  const was = nav.hidden;
  nav.hidden = false;
  for (const p of SECTIONS) {
    const b = $('nav-' + p), n = counts[p] || 0;
    if (n || b.lastChild.textContent) b.lastChild.textContent = n || '';
    b.ariaLabel = n ? `${p}, ${n} waiting` : null;
    if (p === page && (was || b.ariaCurrent !== 'page')) b.scrollIntoView({ block: 'nearest', inline: 'center' });
    b.ariaCurrent = p === page ? 'page' : null;
  }
}
// the numbers beside the sections come from here
async function overview() {
  const o = await api('/admin/overview');
  counts = { Jobs: o.failed_jobs, Duplicates: o.duplicates, Reports: o.open_reports };
  return o;
}

// who is listening changes by itself, so the pages that say so look again
let liveTimer;
function keepCurrent(asked) {
  clearTimeout(liveTimer);
  if (asked !== 'Overview' && asked !== 'Server') return;
  const look = () => {
    if (page !== asked || shown !== asked || !token) return;
    if (document.hidden || $('ask').open) liveTimer = setTimeout(look, 10000);
    else render(true);
  };
  liveTimer = setTimeout(look, 10000);
}

let turn = 0;
async function render(quietly) {
  unsaved = null;
  const mine = ++turn, asked = page;
  if (!shown) { // nothing yet: the shape of a page
    const bar = () => el('div', { className: 'row ghost' }, el('i'));
    $('nav').hidden = false;
    drawNav();
    $('main').replaceChildren(h1(asked), el('p', { className: 'soft', role: 'status', textContent: 'Loading…' }), el('div', { className: 'list', ariaHidden: 'true' }, bar(), bar(), bar()));
  }
  if (!$('nav').hidden) { drawNav(); if (quietly !== true) $('main').ariaBusy = 'true'; }
  try {
    const content = await pages[asked]();
    if (mine !== turn) return; // they have gone somewhere else since
    drawNav();
    show(asked, content);
    keepCurrent(asked);
    // everything else that could have changed the numbers
    if (asked !== 'Overview' && asked !== 'Jobs') overview().then(() => { if (token) drawNav(); }, () => {});
  } catch (err) {
    if (mine !== turn) return;
    if (err.status === 401) failed(err);
    else if (err.status === 403 && token && me().aal !== 'aal2') secondFactor().catch(failedDoor);
    else if (err.status === 403 && token) notAdmin();
    else show('error', h1('Couldn’t load ' + asked), note(err.message), button('Try again', render, 'main'));
  }
}

async function leaveForGood() {
  if (!await leave()) return;
  // ends this sign-in on the server too; signing out here mustn't wait for it
  authCall('/logout?scope=local').catch(() => {});
  signOut();
}

const brand = () => el('p', { className: 'brand', textContent: 'Percolate' });
function form(title, text, fields, label, submit, extra, leave) {
  const problem = el('p', { className: 'bad', role: 'alert' });
  const inputs = fields.map(f => el('input', { type: f.type || 'text', inputMode: f.mode || '', autocomplete: f.auto || 'off', required: true }));
  const go = el('button', { className: 'btn main', textContent: label });
  const f = el('form', { noValidate: true }, h1(title), note(text), extra, fields.map((x, i) => field(x.label, inputs[i])), problem, go, leave);
  f.onsubmit = async e => {
    e.preventDefault();
    const wrong = inputs.find(i => !i.value.trim() || !i.checkValidity());
    if (wrong) {
      problem.textContent = wrong.type === 'email' ? 'Write a whole email address, like name@example.com.' : 'Type the code first.';
      return wrong.focus();
    }
    go.disabled = true;
    problem.textContent = '';
    try { await submit(inputs.map(i => i.value.trim())); } catch (err) { problem.textContent = err.message; }
    go.disabled = false;
  };
  $('nav').hidden = true;
  show(title, brand(), f);
  inputs[0].focus();
}
// The sign-in lasts an hour and is renewed while the page is open, so typed work isn't lost.
function keep(s) {
  token = s.access_token;
  sessionStorage.setItem('token', token);
  if (s.refresh_token) sessionStorage.setItem('refresh', s.refresh_token);
  renewLater();
}
let renewing = null, renewTimer;
const left = () => (token ? me().exp * 1000 - Date.now() : 0);
function renewLater() {
  clearTimeout(renewTimer);
  if (token) renewTimer = setTimeout(fresh, Math.max(30e3, left() - 5 * 60e3));
}
// renews if the sign-in is about to end; a failure is left for the request itself to report
function fresh() {
  const again = sessionStorage.getItem('refresh');
  if (!server || !token || !again || left() > 5 * 60e3) return Promise.resolve();
  renewing = renewing || call(server.auth_url + '/token?grant_type=refresh_token', { method: 'POST', body: JSON.stringify({ refresh_token: again }) }, null)
    .then(s => { if (token) keep(s); }, renewLater).finally(() => { renewing = null; });
  return renewing;
}
// a sleeping laptop misses the timer
document.addEventListener('visibilitychange', () => { if (!document.hidden) fresh(); });
function signOut(why) {
  turn++;
  clearTimeout(renewTimer);
  clearCovers();
  unsaved = null;
  counts = {};
  page = 'Overview';
  history.replaceState(null, '', location.pathname);
  token = null;
  sessionStorage.removeItem('token');
  sessionStorage.removeItem('refresh');
  checkedKey = ''; // from import.js
  if ($('ask').open) $('ask').close('');
  askEmail(typeof why === 'string' ? why : '');
}
// the second step itself couldn't start
function failedDoor(err) {
  if (err.status === 401) return failed(err);
  $('nav').hidden = true;
  show('stuck', brand(), h1('Couldn’t load'), note(err.message), button('Try again', render, 'main'), button('Sign out', () => signOut()));
}
function notAdmin() {
  $('nav').hidden = true;
  show('not admin', brand(), h1('You’re not an admin'), note('This page is only for the people who run this server. Everything else is in the Steeped app.'),
    button('Sign out', () => signOut(), 'main'));
}

function askEmail(why) {
  form('Percolate admin', why || 'We’ll email you a code.', [{ label: 'Email', type: 'email', auto: 'email' }], 'Send code', async ([email]) => {
    await call(server.auth_url + '/otp', { method: 'POST', body: JSON.stringify({ email, create_user: false }) }, null);
    form('Check your email', `Enter the code we sent to ${email}.`, [{ label: 'Code', auto: 'one-time-code', mode: 'numeric' }], 'Sign in', async ([code]) => {
      const s = await call(server.auth_url + '/verify', { method: 'POST', body: JSON.stringify({ type: 'email', email, token: code }) }, null);
      keep(s);
      await secondFactor();
    }, null, button('Start over', () => signOut()));
  });
}

async function secondFactor() {
  // don't ask someone who isn't an admin to set anything up
  if (!await rpc('admin_check')) return notAdmin();
  const user = await authCall('/user', null, 'GET');
  const factor = (user.factors || []).find(f => f.status === 'verified');
  const verify = async (id, code) => {
    const c = await authCall(`/factors/${id}/challenge`);
    const s = await authCall(`/factors/${id}/verify`, { challenge_id: c.id, code });
    keep(s);
    await render();
  };
  if (factor) {
    form('Second step', 'Enter the code from your authenticator app.', [{ label: '6-digit code', auto: 'one-time-code', mode: 'numeric' }], 'Continue', ([c]) => verify(factor.id, c),
      note('Lost your authenticator? Another admin can reset it, or use a recovery code in the app.'), button('Sign out', () => signOut()));
    return;
  }
  const made = await authCall('/factors', { factor_type: 'totp', friendly_name: 'admin ' + Date.now() });
  form('Protect your account', 'Admins need a second step. Scan this with an authenticator app, or type in the key, then enter the code it shows.',
    [{ label: '6-digit code', auto: 'one-time-code', mode: 'numeric' }], 'Turn on', ([c]) => verify(made.id, c),
    [made.totp.qr_code ? el('img', { className: 'qr', alt: 'QR code for the key below', src: made.totp.qr_code.startsWith('<') ? 'data:image/svg+xml,' + encodeURIComponent(made.totp.qr_code) : made.totp.qr_code }) : null,
      el('p', { className: 'code', textContent: made.totp.secret })], button('Sign out', () => signOut()));
}

const covers = new Map();
function clearCovers(id) {
  for (const [key, url] of covers) {
    if (id && key !== id) continue;
    url.then(u => u && URL.revokeObjectURL(u));
    covers.delete(key);
  }
}
function cover(b, className = 'cover') {
  const img = el('img', { className, alt: '' });
  if (!b.cover) return img;
  if (!covers.has(b.id)) {
    covers.set(b.id, fresh().then(() => fetch(`/api/v1/admin/books/${b.id}/cover`, { headers: { ...HERE, Authorization: 'Bearer ' + token } }))
      .then(r => (r.ok ? r.blob() : null)).then(x => x && URL.createObjectURL(x)).catch(() => null));
  }
  covers.get(b.id).then(u => { if (u) img.src = u; });
  return img;
}

async function queue(kind) { await api('/admin/jobs', { kind }); toast('Added to the queue. It starts within a minute.'); }
