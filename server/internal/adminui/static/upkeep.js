'use strict';
const after = run => async () => { await run(); await render(); };

// ---------- jobs ----------
const JOBS = { scan: 'Folder scan', backup: 'Backup', convert: 'Comic conversion', import: 'Import', metadata: 'Book details' };
const jobName = j => (JOBS[j.kind] || j.kind) + (j.detail && j.detail.plugin ? ': ' + j.detail.plugin : '');
function jobResult(j) {
  const d = j.detail || {};
  if (j.kind === 'scan') return [d.checked != null && count(d.checked, 'file') + ' checked', d.moved && count(Array.isArray(d.moved) ? d.moved.length : d.moved, 'file') + ' moved', missingIn(j) && count(missingIn(j), 'book') + ' with missing files'].filter(Boolean).join(', ');
  if (j.kind === 'backup') return d.books_copied == null ? '' : count(d.books_copied, 'new file') + ' copied' + (d.books_missing ? `, ${count(d.books_missing, 'file')} without a copy` : '');
  if (j.kind === 'import' && d.source === 'audiobookshelf') return d.people == null ? '' : importResult(j);
  if (j.kind === 'convert') return d.converted == null ? '' : count(d.converted, 'file') + ' converted';
  return '';
}

let jobsTimer;
function watchJobs() {
  if (page !== 'Jobs' || shown !== 'Jobs' || !token) return;
  if (document.hidden || $('ask').open) jobsTimer = setTimeout(watchJobs, 4000);
  else render(true);
}

pages.Jobs = async () => {
  const [o, settings] = await Promise.all([overview(), rpc('admin_settings')]);
  const cancelled = j => j.status === 'failed' && j.error === 'cancelled';
  const recent = j => Date.now() - new Date(j.created_at) < 7 * 864e5;
  const dismissed = j => !!(j.detail && j.detail.dismissed);
  const failures = o.jobs.filter(j => j.status === 'failed' && !cancelled(j) && !dismissed(j) && recent(j));
  const waiting = o.jobs.filter(j => j.status === 'queued' || j.status === 'running');
  const finished = o.jobs.filter(j => !failures.includes(j) && !waiting.includes(j));
  const lost = missingIn(newestScan(o)) ? [...new Set([newestScan(o).detail.missing].flat())] : [];
  const found = lost.length ? await rpc('admin_books_by_id', { p_ids: lost.slice(0, 50) }) : [];
  // keep looking while something is waiting or running
  clearTimeout(jobsTimer);
  if (waiting.length) jobsTimer = setTimeout(watchJobs, 4000);
  return [h1('Jobs'), note('Scans, conversions, backups and imports.'),
    h2('Failed'), list(failures.map(j => tagged('bad', 'Failed', row(jobName(j), [capital(j.error || 'no reason given'), 'Started ' + when(j.created_at)],
      // an import's key isn't kept, so it is started again from its own page
      [j.detail && j.detail.source === 'audiobookshelf' ? button('Open', () => go('Import')) : button('Retry', after(() => rpc('admin_job', { p_job: j.id, p_action: 'retry' }))),
        button('Dismiss', after(() => rpc('admin_job', { p_job: j.id, p_action: 'dismiss' })))]))), 'Nothing failed this week'),
    lost.length ? [h2('Books with missing files'), note('The last scan couldn’t find their files. Put them back, or delete the book.'),
      list([...found.map(b => row(b.title, [b.owner || 'shared catalog', b.folders.length ? 'Folder: ' + b.folders.join(', ') : '', b.deleted_at ? 'Deleted' : ''],
        button('Edit', () => editBook(b)))), lost.length > found.length ? row(count(lost.length - found.length, 'other book'), lost.length > 50 ? 'Not listed here' : 'Removed since the scan') : null].filter(Boolean))] : null,
    h2('Waiting'), list(waiting.map(j => (j.status === 'running'
      ? tagged('ok', 'Running', row(jobName(j), 'Started ' + when(j.created_at)))
      : tagged('warn', 'Queued', row(jobName(j), 'Added ' + when(j.created_at), button('Cancel', after(() => rpc('admin_job', { p_job: j.id, p_action: 'cancel' }))))))), 'Nothing is waiting'),
    h2('Start now'), list([
      row('Scan folders', 'Finds files that moved or went missing', button('Scan now', after(() => queue('scan')))),
      row('Convert comics', `CBR files phones can’t open. Also runs nightly after ${nightly(settings.nightly_hour)}`, button('Convert now', after(() => queue('convert')))),
    ]),
    h2('Finished'), list(finished.map(j => tagged(cancelled(j) ? 'soft' : j.status === 'failed' ? 'bad' : 'ok', cancelled(j) ? 'Cancelled' : j.status === 'failed' ? 'Failed' : 'Done',
      row(jobName(j), [jobResult(j) || (cancelled(j) || !j.error ? '' : capital(j.error)), when(j.created_at)].filter(Boolean).join(', ')))), 'No jobs yet')];
};

// ---------- the same file stored twice ----------
pages.Duplicates = async () => {
  const [sets, shared] = await Promise.all([rpc('admin_duplicates'), rpc('admin_shared_files')]);
  const folder = path => path.split('/').slice(0, -1).join('/') || path;
  const parts = sets.map((copies, n) => {
    let keep = copies[0].id;
    const choices = copies.map(c => el('label', { className: 'row' },
      el('input', { type: 'radio', name: 'copy' + n, checked: c.id === keep, onchange: () => { keep = c.id; } }),
      el('div', { className: 'text' }, el('b', { textContent: c.owner ? c.owner + '’s copy' : 'The shared catalog’s copy' }), el('small', { textContent: `${folder(c.path)}, ${size(c.size_bytes)}` }))));
    const group = el('div', { className: 'list', role: 'radiogroup', ariaLabel: 'Copy of ' + copies[0].title + ' to keep' }, choices);
    return [h2(copies[0].title), group, tools(button('Keep the selected copy', async () => {
      const others = copies.filter(c => c.id !== keep);
      const losing = [...new Set(others.map(c => c.owner || 'the shared catalog'))].filter(o => o !== (copies.find(c => c.id === keep).owner || 'the shared catalog'));
      if (!await ask(`Delete the other ${others.length === 1 ? 'copy' : 'copies'} of “${copies[0].title}”?`,
        `${losing.length ? capital(names3(losing)) + ' will no longer have it. ' : ''}It can be restored for 30 days.`, others.length === 1 ? 'Delete the other copy' : 'Delete the others', 'danger')) return;
      for (const c of others) await rpc('admin_trash_book', { p_book: c.id });
      toast('Kept one copy');
      await render();
    }, n ? '' : 'main'))];
  });
  const mixed = shared.length ? [h2('Files in common'),
    note('These have some files that are the same, but they aren’t copies of each other. A book may hold the wrong ones, so listen before changing anything.'),
    list(shared.map(s => row(names3(s.books), s.books.length > 1 ? `${count(s.files, 'file is', 'files are')} in both` : `${count(s.files, 'file is', 'files are')} in it twice`)))] : null;
  return [h1('Duplicates'), note('Books whose files all match. Keep one copy; the others go to Deleted under Books for 30 days.'),
    parts.length ? parts : list([row('No book is stored twice')]), mixed];
};

// ---------- reports ----------
pages.Reports = async () => {
  const [reports, suggestions] = await Promise.all([
    rpc('admin_reports'),
    rest('rating_suggestions?status=eq.pending&select=id,warning,spice,books!inner(title,owner_id)&books.owner_id=is.null'),
  ]);
  const kinds = { review: 'Review', post: 'Circle post', bookmark: 'Highlight or note', profile: 'Profile', book: 'Book', plugin: 'Plugin', problem: 'Problem with a book' };
  return [h1('Reports'), note('Things members asked you to look at.'),
    h2('Open'), list(reports.map(r => row((kinds[r.subject_type] || r.subject_type) + (r.author ? ' by ' + r.author : ''),
      [r.content ? `“${r.content}”` : 'Already gone', `${r.reporter} says: ${r.reason}`, 'Reported ' + when(r.created_at)],
      r.subject_type === 'profile' ? button('Open members', () => go('Members'))
        : !r.content || r.subject_type === 'problem' ? null : danger('Remove it', `Remove this ${(kinds[r.subject_type] || 'item').toLowerCase()}?`, async () => { await rpc('admin_close_report', { p_report: r.id, p_remove: true }); toast('Removed'); await render(); },
          r.subject_type === 'book' ? 'It can be restored for 30 days.' : r.subject_type === 'plugin' ? 'It stops running until you approve it again.' : 'This can’t be undone.'),
      r.content && (r.subject_type === 'book' || r.subject_type === 'problem') ? button('Edit book', async () => {
        const [b] = await rpc('admin_books_by_id', { p_ids: [r.subject_id] });
        if (b) await editBook(b);
        else toast('That book is gone.', 8);
      }) : null,
      button('Dismiss', after(() => rpc('admin_close_report', { p_report: r.id, p_remove: false }))))), 'No open reports'),
    h2('Rating suggestions for catalog books'), list(suggestions.map(s => row(s.books.title, s.warning ? 'Warning: ' + s.warning : 'Spice level ' + s.spice,
      button('Approve', after(() => rpc('decide_suggestion', { p_id: s.id, p_approve: true }))),
      button('Decline', after(() => rpc('decide_suggestion', { p_id: s.id, p_approve: false }))))), 'None waiting')];
};

// ---------- backups ----------
const getPlugins = () => api('/admin/plugins').catch(err => { if (err.status === 501) return null; throw err; });

pages.Backups = async () => {
  const [backups, settings, addons] = await Promise.all([
    api('/admin/backups').catch(err => { if (err.status === 501) return null; throw err; }), rpc('admin_settings'), getPlugins()]);
  if (!backups) {
    return [h1('Backups'), h2('Schedule'), list([tagged('bad', 'Off', row('Backups are off',
      'To turn them on, set PERCOLATE_BACKUP_DIR and PERCOLATE_BACKUP_KEY where the server runs, then restart it.'))])];
  }
  const last = backups.backups[0];
  const on = settings.backups_on === true;
  const nightlySwitch = box('Back up every night', on);
  live(nightlySwitch, async v => { await rpc('admin_save_settings', { p_settings: { backups_on: v } }); await render(); });
  const state = (title, sub, ...rest) => tagged(on ? 'ok' : 'soft', on ? 'On' : 'Off', row(title, sub, ...rest));
  const senders = addons ? addons.plugins.filter(p => p.kind === 'backup' && p.approved).map(p => p.name) : [];
  const result = el('p', { role: 'status' });
  const checkRow = row('Newest backup', 'Decrypts it and makes sure it’s complete. Nothing is restored.', last ? button('Check it now', async () => {
    result.className = '';
    result.textContent = 'Checking…';
    try {
      const r = await api('/admin/backups/check', {});
      result.className = r.ok ? 'ok' : 'bad';
      result.textContent = r.ok ? `${r.name} decrypts and is complete.` : `Problem: ${r.problem}.`;
    } catch (err) { result.textContent = ''; throw err; }
  }, 'main') : null);
  return [h1('Backups'), note(last ? `The last one was made ${when(last.at)}.` : 'None has been made yet.'),
    h2('Schedule'), list([
      row('Back up every night', on ? `After ${nightly(settings.nightly_hour)}` : 'Off: nothing is backed up unless you press “Back up now”', nightlySwitch),
      state('Database', 'Newest 30 kept', button('Back up now', async () => {
        if (!on && !await ask('Back up once now?', 'Copies the database and any books without a copy into the backup folder on this server. Nothing is sent elsewhere.', 'Back up')) return;
        await queue('backup');
        await render();
      })),
      state('New or changed books', 'Along with each backup'),
      tagged('ok', 'On', row('Encryption', 'Everything is encrypted before it’s written')),
      row('Copies elsewhere', !on ? 'Nothing is sent while backups are off' : senders.length ? 'Sent by ' + names3(senders) : 'No backup plugin is approved. Until one is, copy the backup folder off this machine yourself.', button('Plugins', () => go('Settings'))),
    ]),
    h2('Check it works'), list([checkRow]), result,
    h2('Kept'), list(backups.backups.map(b => row(capital(when(b.at)), `${b.name}, ${size(b.bytes)}`)), 'No backups yet')];
};

// ---------- updates ----------
pages.Updates = async () => {
  const u = await api('/admin/update');
  newer = u.newer ? u.latest : null;
  const line = u.newer
    ? tagged('warn', 'Update', row(`Version ${u.latest} is ready`, `You have ${u.current}. Back up first, then update where the server runs.`,
      u.url ? el('a', { className: 'btn', href: u.url, target: '_blank', rel: 'noopener noreferrer', textContent: 'What changed' }) : null, button('Back up now', () => queue('backup'))))
    : u.latest ? tagged('ok', 'Done', row('Up to date', 'Version ' + u.current))
      : row('Nothing has been released yet', 'You run ' + u.current);
  return [h1('Updates'), h2('Server'), list([line]),
    tools(note(`Checked ${when(u.checked_at)}. The answer is kept for six hours.`))];
};

// ---------- the machine ----------
const DID = {
  'admin.added': 'Made an admin', 'admin.removed': 'Took admin away', 'member.disabled': 'Disabled a member', 'member.enabled': 'Enabled a member',
  'member.signed_out': 'Signed a member out everywhere', 'member.unlinked': 'Unlinked a Google or Apple sign-in', 'member.storage': 'Changed a storage limit', 'member.factor_reset': 'Reset two-factor',
  'member.removed': 'Removed a member', 'member.sign_in_sent': 'Sent a sign-in email', 'device.removed': 'Removed a device', 'koreader.revoked': 'Revoked a KOReader login',
  'book.edited': 'Edited a book', 'book.chapters': 'Changed chapters', 'book.joined': 'Joined editions', 'book.split': 'Separated an edition',
  'book.deleted': 'Deleted a book', 'book.restored': 'Restored a book', 'names.renamed': 'Renamed an author, series or tag', 'release.added': 'Added a release',
  'release.removed': 'Removed a release', 'report.removed': 'Removed something reported', 'report.dismissed': 'Dismissed a report',
  'import.audiobookshelf': 'Imported from Audiobookshelf', 'job.cancel': 'Cancelled a job', 'job.retry': 'Retried a job', 'job.dismiss': 'Dismissed a failed job', 'settings.changed': 'Changed settings',
};
pages.Server = async () => {
  const [health, streams, logs, members, deliveries, audit] = await Promise.all([api('/admin/health'), api('/admin/streams'),
    api('/admin/logs'), rpc('admin_members'), rpc('admin_deliveries'), rpc('admin_audit')]);
  const name = id => (members.find(m => m.id === id) || {}).display_name || 'someone';
  const rate = s => size(s.bytes / Math.max(1, (Date.now() - new Date(s.started_at)) / 1000)) + ' a second';
  const hours = health.uptime_seconds / 3600;
  const good = (ok, title, yes, no) => tagged(ok ? 'ok' : 'bad', ok ? 'OK' : 'Problem', row(title, ok ? yes : no));
  return [h1('Server'), note(`Version ${health.version}, running for ${hours < 48 ? count(Math.floor(hours), 'hour') : count(Math.floor(hours / 24), 'day')}.`),
    h2('Health'), list([good(health.database, 'Database', 'Answering', 'Not answering'),
      good(health.ffmpeg, 'Audio converter', 'Installed', 'ffmpeg is missing'), health.disk ? diskRow(health.disk) : null].filter(Boolean)),
    h2('Listening now'), note(`${streams.streams.length} of ${streams.limit} streams in use`), list(streams.streams.map(s => row(name(s.user_id),
      `Since ${when(s.started_at)}, ${size(s.bytes)} sent, about ${rate(s)}`)).concat(streams.listening
      .filter(id => !streams.streams.some(s => s.user_id === id))
      .map(id => row(name(id), 'Listening to audio saved ahead or downloaded. Nothing is being sent right now'))), 'Nobody is listening'),
    tools(button('Refresh', render)),
    h2('KOReader logins'), list(deliveries.koreader.map(k => row(k.username, `${k.member}, ${k.device}${k.revoked_at ? ', revoked' : ''}`,
      k.revoked_at ? null : danger('Revoke', `Revoke ${k.username}?`, after(() => rpc('admin_revoke_koreader', { p_username: k.username })), 'That e-reader stops syncing until its owner makes a new login in the app.'))), 'None'),
    h2('Kindle sends not delivered'), list(deliveries.kindle.map(k => tagged(k.status === 'failed' ? 'bad' : 'warn', k.status === 'failed' ? 'Failed' : 'Waiting', row(k.title, [k.error && capital(k.error), `${k.member}, ${when(k.created_at)}`]))), 'None'),
    h2('Recent warnings and errors'), list(logs.lines.slice(0, 50).map(l => tagged(/error/i.test(l.level) ? 'bad' : 'warn', /error/i.test(l.level) ? 'Error' : 'Warning',
      row(capital(l.message), capital(when(l.at))))), 'None since the server started'),
    h2('What admins did'), list(audit.map(a => row((DID[a.action] || a.action) + (a.subject ? ': ' + a.subject : ''), `${a.actor || 'someone'}, ${when(a.at)}`)), 'Nothing yet')];
};
