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
const row = (title, sub, ...rest) => el('div', { className: 'row' }, el('div', { className: 'text' }, el('b', { textContent: title }),
  [sub].flat().filter(Boolean).map(s => (s instanceof Node ? s : el('small', { textContent: s })))), ...rest);
// a word as well as a color: bad, warn or ok
const tag = (kind, text) => el('span', { className: 'tag ' + kind, textContent: text });
const tagged = (kind, text, r) => { r.prepend(tag(kind, text)); return r; };
const list = (rows, empty) => el('div', { className: 'list' }, rows.length ? rows : row(empty || 'Nothing here yet'));
const tools = (...kids) => el('div', { className: 'tools' }, ...kids);
const back = (label, run) => el('div', { className: 'tools back' }, button(label, run));
let toastTimer;
function toast(text, seconds = 3.5) {
  $('toast').hidden = false;
  $('toast').textContent = text;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { $('toast').hidden = true; }, seconds * 1000);
}
const clock = t => new Date(t).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
function when(t) {
  if (!t) return 'never';
  const d = new Date(t), now = new Date();
  const days = Math.round((new Date(now).setHours(0, 0, 0, 0) - new Date(d).setHours(0, 0, 0, 0)) / 864e5);
  const day = { 0: 'today', 1: 'yesterday', '-1': 'tomorrow' }[days] ||
    d.toLocaleDateString([], { day: 'numeric', month: 'short', year: d.getFullYear() === now.getFullYear() ? undefined : 'numeric' });
  return `${day}, ${clock(d)}`;
}
const size = n => (n == null ? '' : n >= 1e12 ? (n / 1e12).toFixed(1) + ' TB' : n >= 1e9 ? (n / 1e9).toFixed(1) + ' GB' : n >= 1e6 || !n ? Math.round(n / 1e6) + ' MB' : Math.ceil(n / 1e3) + ' kB');
const capital = text => text[0].toUpperCase() + text.slice(1);
const count = (n, one, many) => `${n} ${n === 1 ? one : many || one + 's'}`;
const names3 = list => new Intl.ListFormat('en').format(list);

function failed(err) { if (err.status === 401) signOut(); else toast(err.message, 8); }

// a button that runs something once at a time and says what went wrong
function button(label, onclick, kind) {
  const b = el('button', { className: 'btn' + (kind ? ' ' + kind : ''), type: 'button', textContent: label });
  b.onclick = async () => {
    b.disabled = true;
    try { await onclick(); } catch (err) { failed(err); }
    b.disabled = false;
  };
  return b;
}
const danger = (label, question, run) => button(label, async () => { if (confirm(question)) await run(); }, 'danger');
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
const input = (label, value, type) => el('input', { type: type || 'text', value: value ?? '', ariaLabel: label, placeholder: label });
const amount = (label, value, min = 0, max = '') => el('input', { type: 'number', value: value ?? '', ariaLabel: label, min, max, required: true });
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
    if (!control.reportValidity()) return;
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

async function call(url, options = {}, auth = token) {
  const headers = { 'Content-Type': 'application/json', apikey: server ? server.supabase_anon_key : '', ...options.headers };
  if (auth) headers.Authorization = 'Bearer ' + auth;
  const res = await fetch(url, { ...options, headers });
  const body = await res.json().catch(() => null);
  if (!res.ok) throw Object.assign(new Error((body && (body.error || body.msg || body.message)) || 'request failed'), { status: res.status, code: body && body.code });
  return body;
}
const send = (url, body, method, headers) => call(url, { method: method || (body ? 'POST' : 'GET'), body: body ? JSON.stringify(body) : undefined, headers });
const authCall = (path, body, method = 'POST') => send(server.auth_url + path, body, method);
const api = (path, body, method) => send('/api/v1' + path, body, method);
const rpc = (name, args) => send(server.supabase_url + '/rest/v1/rpc/' + name, args || {});
const rest = (path, body, method, headers) => send(server.supabase_url + '/rest/v1/' + path, body, method, headers);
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
  window.scrollTo(0, 0);
  if (heading && document.activeElement === document.body) heading.focus({ preventScroll: true });
}
function go(p) { page = p; return render(); }

const SECTIONS = ['Overview', 'Members', 'Books', 'Sharing', 'Jobs', 'Duplicates', 'Reports', 'Backups', 'Updates', 'Server', 'Settings'];
let counts = {};
function drawNav() {
  const nav = $('nav');
  if (!nav.childElementCount) {
    nav.append(el('strong', { textContent: 'Percolate' }),
      ...SECTIONS.map(p => el('button', { type: 'button', id: 'nav-' + p, onclick: () => go(p) }, p, el('small'))),
      el('button', { type: 'button', className: 'out', textContent: 'Sign out', onclick: signOut }));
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

let turn = 0;
async function render() {
  const mine = ++turn, asked = page;
  if (!$('nav').hidden) { drawNav(); $('main').ariaBusy = 'true'; }
  try {
    const content = await pages[asked]();
    if (mine !== turn) return; // they have gone somewhere else since
    drawNav();
    show(asked, content);
    // everything else that could have changed the numbers
    if (asked !== 'Overview' && asked !== 'Jobs') overview().then(() => { if (token) drawNav(); }, () => {});
  } catch (err) {
    if (mine !== turn) return;
    if (err.status === 401) signOut();
    else if (err.status === 403 && token && me().aal !== 'aal2') secondFactor().catch(signOut);
    else if (err.status === 403 && token) notAdmin();
    else show('error', h1('Couldn’t load'), note(err.message), button('Try again', render, 'main'));
  }
}

const brand = () => el('p', { className: 'brand', textContent: 'Percolate' });
function form(title, text, fields, label, submit, extra) {
  const problem = el('p', { className: 'bad', role: 'alert' });
  const inputs = fields.map(f => el('input', { type: f.type || 'text', inputMode: f.mode || '', autocomplete: f.auto || 'off', required: true }));
  const go = el('button', { className: 'btn main', textContent: label });
  const f = el('form', {}, h1(title), note(text), extra, fields.map((x, i) => field(x.label, inputs[i])), go, problem);
  f.onsubmit = async e => {
    e.preventDefault();
    go.disabled = true;
    problem.textContent = '';
    try { await submit(inputs.map(i => i.value.trim())); } catch (err) { problem.textContent = err.message; }
    go.disabled = false;
  };
  $('nav').hidden = true;
  show(title, brand(), f);
  inputs[0].focus();
}
function keep(t) { token = t; sessionStorage.setItem('token', t); }
function signOut() { turn++; counts = {}; page = 'Overview'; token = null; sessionStorage.removeItem('token'); askEmail(); }
function notAdmin() {
  $('nav').hidden = true;
  show('not admin', brand(), h1('You’re not an admin'), note('This page is only for the people who run this server. Everything else is in the Steeped app.'),
    button('Sign out', signOut, 'main'));
}

function askEmail() {
  form('Percolate admin', 'We’ll email you a code.', [{ label: 'Email', type: 'email', auto: 'email' }], 'Send code', async ([email]) => {
    await call(server.auth_url + '/otp', { method: 'POST', body: JSON.stringify({ email, create_user: false }) }, null);
    form('Check your email', 'Enter the code we sent.', [{ label: 'Code', auto: 'one-time-code', mode: 'numeric' }], 'Sign in', async ([code]) => {
      const s = await call(server.auth_url + '/verify', { method: 'POST', body: JSON.stringify({ type: 'email', email, token: code }) }, null);
      keep(s.access_token);
      await secondFactor();
    });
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
    keep(s.access_token);
    await render();
  };
  if (factor) {
    form('Second step', 'Enter the code from your authenticator app.', [{ label: '6-digit code', auto: 'one-time-code', mode: 'numeric' }], 'Continue', ([c]) => verify(factor.id, c));
    return;
  }
  const made = await authCall('/factors', { factor_type: 'totp', friendly_name: 'admin ' + Date.now() });
  form('Protect your account', 'Add this key to an authenticator app, then enter the code it shows.',
    [{ label: '6-digit code', auto: 'one-time-code', mode: 'numeric' }], 'Turn on', ([c]) => verify(made.id, c),
    el('p', { className: 'code', textContent: made.totp.secret }));
}

async function queue(kind) { await api('/admin/jobs', { kind }); toast('Started'); }
