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
const h1 = text => el('h1', { textContent: text });
const h2 = text => el('h2', { textContent: text });
const note = text => el('p', { textContent: text });
const row = (title, sub, ...rest) => el('div', { className: 'row' }, el('div', {}, el('b', { textContent: title }), el('small', { textContent: sub || '' })), ...rest);
const list = (rows, empty) => el('div', { className: 'list' }, rows.length ? rows : row(empty || 'Nothing here yet', ''));
const tools = (...kids) => el('div', { className: 'tools' }, ...kids);
const toast = t => { $('toast').textContent = t; $('toast').hidden = false; setTimeout(() => { $('toast').hidden = true; }, 3500); };
const when = t => (t ? new Date(t).toLocaleString() : 'never');
const size = n => (n == null ? '' : n >= 1e9 ? (n / 1e9).toFixed(1) + ' GB' : Math.round(n / 1e6) + ' MB');

// a button that runs something once at a time and says what went wrong
function button(label, onclick, kind) {
  const b = el('button', { className: 'btn' + (kind ? ' ' + kind : ''), type: 'button', textContent: label });
  b.onclick = async () => {
    b.disabled = true;
    try { await onclick(); } catch (err) { if (err.status === 401) signOut(); else toast(err.message); }
    b.disabled = false;
  };
  return b;
}
const danger = (label, question, run) => button(label, async () => { if (confirm(question)) await run(); }, 'danger');
const input = (label, value, type) => el('input', { type: type || 'text', value: value ?? '', ariaLabel: label, placeholder: label });
const field = (label, control) => el('label', { className: 'field' }, el('span', { textContent: label }), control);
const check = (label, checked) => { const box = el('input', { type: 'checkbox', checked: !!checked }); return { box, label: el('label', {}, box, label) }; };
const select = (label, options, value) => {
  const s = el('select', { ariaLabel: label }, options.map(([v, t]) => el('option', { value: v, textContent: t })));
  s.value = value ?? '';
  return s;
};

async function call(url, options = {}, auth = token) {
  const headers = { 'Content-Type': 'application/json', apikey: server ? server.supabase_anon_key : '', ...options.headers };
  if (auth) headers.Authorization = 'Bearer ' + auth;
  const res = await fetch(url, { ...options, headers });
  const body = await res.json().catch(() => null);
  if (!res.ok) throw Object.assign(new Error((body && (body.error || body.msg || body.message)) || 'request failed'), { status: res.status });
  return body;
}
const send = (url, body, method, headers) => call(url, { method: method || (body ? 'POST' : 'GET'), body: body ? JSON.stringify(body) : undefined, headers });
const authCall = (path, body, method = 'POST') => send(server.auth_url + path, body, method);
const api = (path, body, method) => send('/api/v1' + path, body, method);
const rpc = (name, args) => send(server.supabase_url + '/rest/v1/rpc/' + name, args || {});
const rest = (path, body, method, headers) => send(server.supabase_url + '/rest/v1/' + path, body, method, headers);
const me = () => JSON.parse(atob(token.split('.')[1].replace(/-/g, '+').replace(/_/g, '/')));

function show(...nodes) { $('main').replaceChildren(...nodes.flat(Infinity).filter(Boolean)); }
function go(p) { page = p; render(); }

async function render() {
  try {
    const content = await pages[page]();
    $('nav').hidden = false;
    $('nav').replaceChildren(el('strong', { textContent: 'Percolate' }),
      ...Object.keys(pages).map(p => el('button', { type: 'button', textContent: p, ariaCurrent: p === page ? 'page' : null, onclick: () => go(p) })),
      el('button', { type: 'button', textContent: 'Sign out', onclick: signOut }));
    show(content);
    window.scrollTo(0, 0);
  } catch (err) {
    if (err.status === 401) signOut();
    else if (err.status === 403 && token && me().aal !== 'aal2') secondFactor().catch(signOut);
    else if (err.status === 403 && token) notAdmin();
    else show(h1('Couldn’t load'), note(err.message), button('Try again', render, 'main'));
  }
}

function form(title, text, fields, label, submit) {
  const problem = el('p', { className: 'bad' });
  const inputs = fields.map(f => el('input', { placeholder: f.label, ariaLabel: f.label, type: f.type || 'text', autocomplete: f.auto || 'off', required: true }));
  const f = el('form', {}, h1(title), note(text), inputs, el('button', { className: 'btn main', textContent: label }), problem);
  f.onsubmit = async e => {
    e.preventDefault();
    try { await submit(inputs.map(i => i.value.trim())); } catch (err) { problem.textContent = err.message; }
  };
  $('nav').hidden = true;
  show(f);
}
function keep(t) { token = t; sessionStorage.setItem('token', t); }
function signOut() { token = null; sessionStorage.removeItem('token'); askEmail(); }
function notAdmin() {
  $('nav').hidden = true;
  show(h1('You’re not an admin'), note('This page is only for the people who run this server. Everything else is in the Steeped app.'),
    button('Sign out', signOut, 'main'));
}

function askEmail() {
  form('Percolate admin', 'We’ll email you a code.', [{ label: 'Email', type: 'email', auto: 'email' }], 'Send code', async ([email]) => {
    await call(server.auth_url + '/otp', { method: 'POST', body: JSON.stringify({ email, create_user: false }) }, null);
    form('Check your email', 'Enter the code we sent.', [{ label: 'Code', auto: 'one-time-code' }], 'Sign in', async ([code]) => {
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
    form('Second step', 'Enter the code from your authenticator app.', [{ label: '6-digit code', auto: 'one-time-code' }], 'Continue', ([c]) => verify(factor.id, c));
    return;
  }
  const made = await authCall('/factors', { factor_type: 'totp', friendly_name: 'admin ' + Date.now() });
  form('Protect your account', 'Add this key to an authenticator app, then enter its code: ' + made.totp.secret,
    [{ label: '6-digit code', auto: 'one-time-code' }], 'Turn on', ([c]) => verify(made.id, c));
}

async function queue(kind) { await api('/admin/jobs', { kind }); toast('Started'); }

pages.Overview = async () => {
  const [o, backups] = await Promise.all([api('/admin/overview'), api('/admin/backups').catch(() => null)]);
  const attention = [];
  if (backups) {
    const last = backups.backups[0];
    if (!last || Date.now() - new Date(last.at) > 48 * 3600 * 1000) {
      attention.push(row(last ? 'The last backup is old' : 'There is no backup yet', last ? when(last.at) : '', button('Back up now', () => queue('backup'))));
    }
  } else {
    attention.push(row('Backups are off', 'Set a backup folder and key in the server’s settings.'));
  }
  const scan = o.jobs.find(j => j.kind === 'scan' && j.status === 'done');
  const missing = scan && scan.detail && scan.detail.missing;
  if (missing && missing.length !== 0) attention.push(row('Files are missing', (missing.length || missing) + ' in the last scan', button('Scan again', () => queue('scan'))));
  if (o.failed_jobs) attention.push(row(o.failed_jobs + ' failed jobs', 'In the last week', button('Open', () => go('Server'))));
  if (o.duplicates) attention.push(row(o.duplicates + ' files stored twice', 'Same content in two places', button('Open', () => go('Books'))));
  if (o.open_reports) attention.push(row(o.open_reports + ' open reports', 'Waiting for review', button('Open', () => go('Reports'))));
  return [h1('Overview'), h2('Needs your attention'), list(attention, 'Nothing needs you right now'),
    h2('Right now'),
    list([row(`${o.streams.active} of ${o.streams.limit} streams in use`, '', button('Open', () => go('Server'))),
      o.disk ? row(`Disk: ${size(o.disk.total_bytes - o.disk.free_bytes)} of ${size(o.disk.total_bytes)} used`, '') : null,
      row(`Books: ${o.books}, members: ${o.members}`, '')].filter(Boolean))];
};
