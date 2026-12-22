'use strict';
// Signs in with an emailed code and a second factor, then talks only to this server.
let server = null;
let token = sessionStorage.getItem('token');
let page = 'Overview';
const PAGES = ['Overview', 'Members', 'Books', 'Jobs'];
const $ = id => document.getElementById(id);

// all text goes through textContent, so nothing from the server is ever read as markup
function el(tag, props, ...kids) {
  const e = Object.assign(document.createElement(tag), props || {});
  e.append(...kids.filter(k => k !== null && k !== undefined));
  return e;
}
const row = (title, sub, ...rest) => el('div', { className: 'row' }, el('div', {}, el('b', { textContent: title }), el('small', { textContent: sub || '' })), ...rest);
const list = (...rows) => el('div', { className: 'list' }, ...rows);
const button = (label, onclick, main) => el('button', { className: main ? 'btn main' : 'btn', type: 'button', textContent: label, onclick });
const toast = t => { $('toast').textContent = t; $('toast').hidden = false; setTimeout(() => { $('toast').hidden = true; }, 2500); };

async function call(url, options = {}, auth = token) {
  const headers = { 'Content-Type': 'application/json', apikey: server ? server.supabase_anon_key : '' };
  if (auth) headers.Authorization = 'Bearer ' + auth;
  const res = await fetch(url, { ...options, headers });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw Object.assign(new Error(body.error || body.msg || 'request failed'), { status: res.status });
  return body;
}
const authCall = (path, body, method = 'POST') => call(server.auth_url + path, { method, body: body ? JSON.stringify(body) : undefined });
const api = (path, body, method) => call('/api/v1' + path, { method: method || (body ? 'POST' : 'GET'), body: body ? JSON.stringify(body) : undefined });

function show(...nodes) { $('main').replaceChildren(...nodes); }
function form(title, note, fields, label, submit) {
  const problem = el('p', { className: 'bad' });
  const inputs = fields.map(f => el('input', { placeholder: f.label, ariaLabel: f.label, type: f.type || 'text', autocomplete: f.auto || 'off', required: true }));
  const f = el('form', {}, el('h1', { textContent: title }), el('p', { textContent: note }), ...inputs,
    el('button', { className: 'btn main', textContent: label }), problem);
  f.onsubmit = async e => {
    e.preventDefault();
    try { await submit(inputs.map(i => i.value.trim())); } catch (err) { problem.textContent = err.message; }
  };
  $('nav').hidden = true;
  show(f);
}
function keep(t) { token = t; sessionStorage.setItem('token', t); }
function signOut() { token = null; sessionStorage.removeItem('token'); askEmail(); }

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

const pages = {
  async Overview() {
    const o = await api('/admin/overview');
    const gb = n => (n / 1e9).toFixed(0) + ' GB';
    const attention = [];
    if (o.failed_jobs) attention.push(row(o.failed_jobs + ' failed jobs', 'In the last week', button('Open', () => go('Jobs'))));
    if (o.duplicates) attention.push(row(o.duplicates + ' files stored twice', 'Same content in two places'));
    if (o.open_reports) attention.push(row(o.open_reports + ' open reports', 'Waiting for review'));
    return [el('h1', { textContent: 'Overview' }), el('h2', { textContent: 'Needs your attention' }),
      list(...(attention.length ? attention : [row('Nothing needs you right now', 'New problems show up here.')])),
      el('h2', { textContent: 'Right now' }),
      list(row(`${o.streams.active} of ${o.streams.limit} streams in use`, ''),
        o.disk ? row(`Disk: ${gb(o.disk.total_bytes - o.disk.free_bytes)} of ${gb(o.disk.total_bytes)} used`, '') : null,
        row(`Books: ${o.books}, members: ${o.members}`, ''),
        row('Last backup', o.last_backup ? new Date(o.last_backup).toLocaleString() : 'None yet', button('Back up now', () => queue('backup'))),
        row('Folders', 'Relink books you moved by hand', button('Scan now', () => queue('scan'))))];
  },
  async Members() {
    const { members } = await api('/admin/members');
    const rows = members.map(m => {
      if (m.admin) return row(m.display_name, '@' + m.username + ', admin');
      const up = el('input', { type: 'checkbox', checked: m.can_upload });
      const share = el('input', { type: 'checkbox', checked: m.can_share });
      const invites = el('input', { type: 'number', min: 0, value: m.invite_limit, ariaLabel: 'Invites for ' + m.display_name });
      const sees = el('input', { type: 'checkbox', checked: m.sees_my_books });
      const save = async () => {
        await api('/admin/members/' + m.id, { can_upload: up.checked, can_share: share.checked, invite_limit: Number(invites.value) || 0, sees_my_books: sees.checked }, 'PUT');
        toast('Saved');
      };
      return row(m.display_name, '@' + m.username + (m.child ? ', child' : ''), el('label', {}, up, ' Upload'), el('label', {}, share, ' Share'), el('label', {}, sees, ' Sees my books'), invites, button('Save', save));
    });
    const out = el('p');
    const invite = button('Create invite', async () => {
      const { code } = await api('/admin/invites', {});
      out.textContent = `Invite code (shown once, works once, 7 days): ${code}`;
    }, true);
    return [el('h1', { textContent: 'Members' }), list(...rows), el('p', {}, invite), out];
  },
  async Books() {
    const files = el('input', { type: 'file', multiple: true, accept: '.m4b,.m4a,.mp3,.flac,.epub,.pdf,.cbz,.cbr', ariaLabel: 'Files of one book' });
    const title = el('input', { placeholder: 'Title (optional)', ariaLabel: 'Title' });
    const status = el('p', { role: 'status' });
    const send = button('Upload as one book', async () => {
      // parts play in name order, so 2 comes before 10
      const chosen = [...files.files].sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
      if (!chosen.length) return;
      send.disabled = true;
      try {
        let book = '';
        for (const [i, file] of chosen.entries()) {
          const made = await upload(file, { title: title.value.trim(), book_id: book },
            percent => { status.textContent = `${file.name}: ${percent}% (${i + 1} of ${chosen.length})`; });
          book = book || made;
        }
        status.textContent = 'Added. Members see it once you share your books with them.';
        files.value = title.value = '';
      } catch (err) {
        status.textContent = err.message;
      }
      send.disabled = false;
    }, true);
    return [el('h1', { textContent: 'Books' }), el('p', { textContent: 'Choose every file of one book. Keep this page open while it uploads.' }),
      el('p', {}, files), el('p', {}, title, ' ', send), status];
  },
  async Jobs() {
    const o = await api('/admin/overview');
    return [el('h1', { textContent: 'Jobs' }), list(...(o.jobs.length
      ? o.jobs.map(j => row(`${j.kind}: ${j.status}`, j.error || new Date(j.created_at).toLocaleString()))
      : [row('No jobs yet', '')]))];
  },
};

// sends one file in pieces and returns the id of the book it ended up in
async function upload(file, about, progress) {
  const { id } = await api('/uploads', { name: file.name, size: file.size, ...about });
  const piece = 8 * 1024 * 1024;
  for (let at = 0; ; at += piece) {
    progress(Math.round(100 * at / file.size));
    const res = await fetch('/api/v1/uploads/' + id, {
      method: 'PATCH', body: file.slice(at, at + piece),
      headers: { Authorization: 'Bearer ' + token, 'Upload-Offset': String(at) },
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(body.error || 'upload failed');
    if (res.status === 201) return body.book_id;
  }
}

async function queue(kind) { await api('/admin/jobs', { kind }); toast('Started'); }
function go(p) { page = p; render(); }

async function render() {
  try {
    const content = await pages[page]();
    $('nav').hidden = false;
    $('nav').replaceChildren(el('strong', { textContent: 'Percolate' }),
      ...PAGES.map(p => el('button', { type: 'button', textContent: p, ariaCurrent: p === page ? 'page' : null, onclick: () => go(p) })),
      el('button', { type: 'button', textContent: 'Sign out', onclick: signOut }));
    show(...content);
  } catch (err) {
    if (err.status === 401) signOut();
    else if (err.status === 403 && token) secondFactor().catch(signOut);
    else show(el('h1', { textContent: 'Couldn’t load' }), el('p', { textContent: err.message }), button('Try again', render, true));
  }
}

(async () => {
  server = await call('/api/v1/server', {}, null);
  if (token) await render();
  else askEmail();
})();
