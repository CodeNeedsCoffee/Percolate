'use strict';
// ---------- catch up from Audiobookshelf ----------
let importTimer;
let checkedKey = ''; // held only in this tab, between checking and importing
function watchImport() {
  if (page !== 'Import' || shown !== 'Import' || !token) return;
  if (document.hidden || $('ask').open) importTimer = setTimeout(watchImport, 3000);
  else render(true);
}

const imports = o => o.jobs.filter(j => j.kind === 'import' && j.detail && j.detail.source === 'audiobookshelf');
function importResult(j) {
  const d = j.detail;
  if (j.status === 'running') return 'Working on it';
  if (d.people == null) return capital(j.error || 'It did not finish');
  return [`${d.matched} of ${count(d.people, 'person', 'people')} matched`,
    `${d.sessions} of ${count(d.sessions_all, 'listening entry', 'listening entries')}`,
    `${d.places} of ${count(d.places_all, 'saved place')}`,
    count(d.written, 'change') + (d.dry_run ? ' to make' : '')].join(', ');
}

pages.Import = async () => {
  const o = await overview();
  const past = imports(o), latest = past[0], running = latest && latest.status === 'running';
  const d = (latest && latest.detail) || {};
  const address = needed(input('Audiobookshelf address', d.url || '', 'url'));
  const me = needed(input('Your username there', d.me || ''));
  const key = needed(input('Admin API key', checkedKey, 'password'));
  key.autocomplete = 'off';
  const make = check('Make accounts for people who have none', d.create_accounts !== false);
  const run = dry => async () => {
    if (!valid(address, me, key)) return;
    if (!dry && !await ask('Import for real?', 'Listening and saved places are copied in. Nothing newer here is replaced, and Audiobookshelf is only read.', 'Import')) return;
    await api('/admin/import/audiobookshelf', { url: address.value.trim(), token: key.value.trim(), me: me.value.trim(), dry_run: dry, create_accounts: make.box.checked });
    checkedKey = dry ? key.value.trim() : '';
    toast(dry ? 'Checking. Nothing will be kept.' : 'Importing.');
    await render();
  };
  const start = tools(field('Audiobookshelf address', address), field('Your username there', me), field('Admin API key', key),
    make.label,
    button('Check first', run(true), 'main'), button('Import', run(false)));
  clearTimeout(importTimer);
  if (running) importTimer = setTimeout(watchImport, 3000);

  const lines = running || !latest ? [] : [
    d.new_accounts ? row(d.dry_run ? 'Accounts that would be made' : 'Accounts made', d.new_accounts.join(', ')) : null,
    d.unmatched ? row('No account here, so not brought over', d.unmatched.join(', ')) : null,
    d.failed ? tagged('bad', 'Failed', row('Not moved', d.failed.join('; '))) : null,
  ].filter(Boolean);
  const state = j => j.status === 'running' ? ['ok', 'Running'] : j.status === 'failed' ? ['bad', 'Failed'] : j.detail.dry_run ? ['warn', 'Check only'] : ['ok', 'Imported'];
  return [h1('Import'), note('Bring listening and saved places over from Audiobookshelf. Run it again whenever people have been listening there. The server never keeps the key.'),
    running ? list([tagged('ok', 'Running', row(d.dry_run ? 'Checking' : 'Importing', 'This can take a minute or two'))]) : start,
    lines.length ? [h2(d.dry_run ? 'What the check found' : 'Who was affected'), list(lines)] : null,
    h2('Runs'), list(past.map(j => tagged(...state(j), row(when(j.created_at), importResult(j)))), 'No imports yet')];
};
