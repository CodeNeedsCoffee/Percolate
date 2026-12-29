'use strict';
const used = d => d.total_bytes - d.free_bytes;
const diskRow = d => row(`Disk: ${size(used(d))} of ${size(d.total_bytes)} used`,
  el('progress', { max: d.total_bytes, value: used(d), ariaLabel: 'Disk used' }));
// a scan lists the books whose files it couldn't find
const missingIn = scan => { const m = scan && scan.detail && scan.detail.missing; return Array.isArray(m) ? new Set(m).size : Number(m) || 0; };
const newestScan = o => o.jobs.find(j => j.kind === 'scan' && j.status === 'done');
let newer = null; // set once someone has looked at Updates, so opening this page asks nobody

pages.Overview = async () => {
  const [o, backups, streams, members, settings] = await Promise.all([overview(),
    api('/admin/backups').catch(err => { if (err.status === 501) return null; throw err; }), api('/admin/streams'), rpc('admin_members'), rpc('admin_settings')]);
  const name = id => (members.find(m => m.id === id) || {}).display_name || 'someone';
  const open = p => button('Open', () => go(p));
  const last = backups && backups.backups[0];
  const scan = newestScan(o), missing = missingIn(scan);

  const attention = [];
  if (!backups) attention.push(tagged('bad', 'Off', row('Backups are off', 'Set a backup folder and key where the server runs', open('Backups'))));
  else if (settings.backups_on !== true) attention.push(tagged('warn', 'Off', row('Backups are off', 'Nothing is backed up until you turn them on', open('Backups'))));
  else if (!last) attention.push(tagged('bad', 'None', row('There is no backup yet', 'One is made every night', open('Backups'))));
  else if (Date.now() - new Date(last.at) > 48 * 3600e3) attention.push(tagged('bad', 'Late', row('The last backup is old', 'Made ' + when(last.at), open('Backups'))));
  if (missing) attention.push(tagged('bad', 'Missing', row(count(missing, 'book has', 'books have') + ' missing files', 'Not found in the last scan', open('Jobs'))));
  if (o.failed_jobs) attention.push(tagged('bad', 'Failed', row(count(o.failed_jobs, 'job') + ' failed', 'In the last week', open('Jobs'))));
  if (o.duplicates) attention.push(tagged('warn', 'Choose', row(count(o.duplicates, 'book is', 'books are') + ' stored twice', 'Pick which copy to keep', open('Duplicates'))));
  if (o.open_reports) attention.push(tagged('warn', 'Review', row(count(o.open_reports, 'open report'), 'Waiting for you', open('Reports'))));
  if (newer) attention.push(tagged('warn', 'Update', row('A new version is ready', `Version ${newer}`, open('Updates'))));

  // someone can be listening with nothing being sent: the app reads well ahead
  const busy = [...new Set([...streams.streams.map(s => s.user_id), ...streams.listening].map(name))];
  const now = [
    row(`${streams.streams.length} of ${streams.limit} streams in use`,
      busy.length ? `${names3(busy)} ${busy.length === 1 ? 'is' : 'are'} listening` : 'Nobody is listening', open('Server')),
    o.disk ? diskRow(o.disk) : null,
    last ? tagged('ok', 'Done', row('Last backup: ' + when(last.at), count(backups.backups.length, 'copy', 'copies') + ' of the database kept',
      button('Back up now', () => queue('backup')))) : null,
    row(scan ? `Books with missing files: ${missing || 'none'}` : 'Books with missing files: not checked lately',
      scan ? 'Folders were scanned ' + when(scan.created_at) : 'A scan checks that every file is still there', button('Scan folders', () => queue('scan'))),
    row(`${count(o.books, 'book')}, ${count(o.members, 'member')}`),
  ];
  return [h1('Overview'), note(`Signed in as ${name(me().sub)}. You stay signed in while this page is open.`),
    h2('Needs your attention'), attention.length ? list(attention) : list([row('Nothing needs you right now', 'New problems show up here.')]),
    h2('Right now'), list(now.filter(Boolean))];
};
