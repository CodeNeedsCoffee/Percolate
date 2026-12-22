'use strict';
const after = run => async () => { await run(); await render(); };

pages.Reports = async () => {
  const [reports, suggestions] = await Promise.all([
    rpc('admin_reports'),
    rest('rating_suggestions?status=eq.pending&select=id,warning,spice,books!inner(title,owner_id)&books.owner_id=is.null'),
  ]);
  return [h1('Reports'), list(reports.map(r => row(`${r.subject_type}: ${r.content || 'already gone'}`,
    `${r.author ? 'by ' + r.author + '. ' : ''}${r.reporter} says: ${r.reason} (${when(r.created_at)})`,
    r.subject_type === 'profile' ? button('Members', () => go('Members'))
      : danger('Remove it', 'Remove what was reported?', after(() => rpc('admin_close_report', { p_report: r.id, p_remove: true }))),
    button('Dismiss', after(() => rpc('admin_close_report', { p_report: r.id, p_remove: false }))))), 'No open reports'),
    h2('Rating suggestions for catalog books'), list(suggestions.map(s => row(s.books.title, s.warning ? 'Warning: ' + s.warning : 'Spice level ' + s.spice,
      button('Approve', after(() => rpc('decide_suggestion', { p_id: s.id, p_approve: true }))),
      button('Decline', after(() => rpc('decide_suggestion', { p_id: s.id, p_approve: false }))))), 'None waiting')];
};

pages.Server = async () => {
  const [health, streams, o, logs, backups, members] = await Promise.all([api('/admin/health'), api('/admin/streams'), api('/admin/overview'),
    api('/admin/logs'), api('/admin/backups').catch(() => null), rpc('admin_members')]);
  const name = id => (members.find(m => m.id === id) || {}).display_name || 'someone';
  const rate = s => size(s.bytes / Math.max(1, (Date.now() - new Date(s.started_at)) / 1000)) + ' a second';
  const checked = el('p', { role: 'status' }), updates = el('p', { role: 'status' });
  const jobs = o.jobs.map(j => row(`${j.kind}: ${j.status}`, j.error || when(j.created_at),
    j.status === 'queued' ? button('Cancel', after(() => rpc('admin_job', { p_job: j.id, p_action: 'cancel' }))) : null,
    j.status === 'failed' ? button('Retry', after(() => rpc('admin_job', { p_job: j.id, p_action: 'retry' }))) : null));
  return [h1('Server'), tools(button('Refresh', render)),
    list([row('Version ' + health.version, `Running for ${(health.uptime_seconds / 3600).toFixed(1)} hours`),
      row('Database', health.database ? 'Answering' : 'Not answering'),
      row('Converter', health.ffmpeg ? 'Installed' : 'ffmpeg is missing'),
      health.disk ? row('Disk', `${size(health.disk.free_bytes)} free of ${size(health.disk.total_bytes)}`) : null].filter(Boolean)),
    h2(`Streams: ${streams.streams.length} of ${streams.limit}`), list(streams.streams.map(s => row(name(s.user_id),
      `since ${when(s.started_at)}, ${size(s.bytes)} sent, about ${rate(s)}`)), 'Nobody is streaming'),
    h2('Backups'), backups ? [tools(button('Back up now', after(() => queue('backup'))), button('Check the newest', async () => {
      checked.textContent = 'Checking…';
      const r = await api('/admin/backups/check', {});
      checked.textContent = r.ok ? `${r.name} decrypts and is complete.` : `Problem: ${r.problem}`;
    })), checked, list(backups.backups.map(b => row(b.name, `${size(b.bytes)}, ${when(b.at)}`)), 'No backups yet')] : note('Backups are off.'),
    h2('Jobs'), tools(button('Scan folders now', after(() => queue('scan'))), button('Convert comics now', after(() => queue('convert'))),
      button('Check for updates', async () => {
        const u = await api('/admin/update');
        updates.textContent = u.newer ? `A newer version, ${u.latest}, is out. You run ${u.current}.` : `No newer release than ${u.current}.`;
      })), updates, list(jobs, 'No jobs yet'),
    h2('Recent warnings and errors'), list(logs.lines.slice(0, 50).map(l => row(l.message, `${l.level}, ${when(l.at)}`)), 'None since the server started')];
};

pages.Settings = async () => {
  const s = await rpc('admin_settings');
  const d = s.member_defaults || {};
  const name = input('Server name', s.server_name), contact = input('Contact for complaints about content', s.contact);
  const notice = el('textarea', { value: s.notice || '', ariaLabel: 'Message shown to members' });
  const streams = input('Streams at once', s.max_streams, 'number');
  const storage = input('Storage per member (GB)', +(s.default_storage_bytes / 1073741824).toFixed(1), 'number');
  const hour = input('Nightly work starts at (hour, UTC)', s.nightly_hour, 'number');
  const upload = check('Upload', d.can_upload), share = check('Share', d.can_share);
  const invites = input('Invites', d.invite_limit || 0, 'number');
  const save = button('Save', async () => {
    await rpc('admin_save_settings', { p_settings: {
      server_name: name.value.trim(), contact: contact.value.trim(), notice: notice.value.trim(), max_streams: Number(streams.value),
      default_storage_bytes: Math.round(Number(storage.value) * 1073741824), nightly_hour: Number(hour.value),
      member_defaults: { can_upload: upload.box.checked, can_share: share.box.checked, invite_limit: Number(invites.value) || 0 },
    } });
    toast('Saved');
  }, 'main');
  return [h1('Settings'), [name, contact, notice, streams, storage, hour].map(c => field(c.ariaLabel, c)),
    h2('New members can'), tools(upload.label, share.label, field('Invites they may send', invites)), tools(save),
    h2('Notices to admins'), note('Admins get a notice when a job fails.'),
    tools(button('Send me a test notice', async () => { await rpc('admin_test_notice'); toast('Sent; look in the app'); }))];
};

// plugins the host's chosen catalog offers; shown only when one is set
function catalogSection() {
  const found = el('div');
  return [h2('Plugin catalog'), tools(button('Browse', async () => {
    const { plugins } = await api('/admin/plugin-catalog').catch(e => {
      throw e.status === 501 ? new Error('No catalog is set in the server’s settings') : e;
    });
    found.replaceChildren(list(plugins.map(p => row(`${p.name} ${p.version}`, `${p.kind}. ${p.description}`,
      danger('Install', `Install ${p.name}? It is a program that will run on your server once you approve it.`, async () => {
        await api('/admin/plugin-catalog/' + p.slug, {});
        toast('Installed; approve it above');
        await render();
      }))), 'The catalog is empty'));
  })), found];
}

pages.More = async () => {
  const [releases, addons, deliveries, audit] = await Promise.all([rpc('admin_releases'),
    api('/admin/plugins').catch(e => { if (e.status === 501) return null; throw e; }), rpc('admin_deliveries'), rpc('admin_audit')]);
  const title = input('Title'), series = input('Series'), author = input('Author'), date = input('Release date', '', 'date');
  const format = select('Format', [['audiobook', 'Audiobook'], ['ebook', 'Ebook'], ['print', 'Print'], ['comic', 'Comic']], 'audiobook');
  const add = button('Add release', after(() => rpc('admin_save_release', { p_title: title.value.trim(), p_format: format.value,
    p_date: date.value || null, p_series: series.value, p_author: author.value })));

  const kind = select('Kind of name', [['people', 'Authors and narrators'], ['series', 'Series'], ['tags', 'Tags']], 'people');
  const match = input('Filter'), found = el('div');
  const showNames = async () => {
    const all = (await rpc('admin_names', { p_kind: kind.value })).filter(n => n.name.toLowerCase().includes(match.value.trim().toLowerCase()));
    found.replaceChildren(list(all.slice(0, 40).map(n => row(n.name, n.books + ' books', button('Rename', async () => {
      const to = prompt('New name. Using another’s name merges the two.', n.name);
      if (!to) return;
      await rpc('admin_rename', { p_kind: kind.value, p_id: n.id, p_name: to });
      await showNames();
    }))), 'Nothing matches'));
  };

  return [h1('More'),
    h2('Tidy names'), tools(kind, match, button('Show', showNames)), found,
    h2('Release dates'), tools(title, format, date, series, author, add),
    list(releases.map(r => row(r.title, [r.format, r.release_date || 'no date yet', r.series, r.author].filter(Boolean).join(', '),
      r.source === 'manual' ? button('Remove', after(() => rpc('admin_delete_release', { p_release: r.id }))) : null)), 'No releases yet'),
    h2('Plugins'), addons ? list(addons.plugins.map(p => row(p.name,
      `${p.kind}. ${p.approved ? 'Approved' : 'Not running until you approve it'}. It can use the network; fingerprint ${p.code_sha256.slice(0, 12)}`,
      p.approved && p.kind === 'import' ? button('Run', async () => { await api(`/admin/plugins/${p.slug}/run`, {}); toast('Queued'); }) : null,
      // approval is for exactly the files listed, so a changed plugin asks again
      button(p.approved ? 'Withdraw' : 'Approve', after(() => api('/admin/plugins/' + p.slug, { approved: !p.approved, code_sha256: p.code_sha256 }, 'PUT'))))),
      'No plugins in the server’s plugin folder') : note('No plugin folder is set up.'),
    catalogSection(),
    h2('Kindle sends not delivered'), list(deliveries.kindle.map(k => row(k.title, `${k.member}, ${k.status}${k.error ? ': ' + k.error : ''}, ${when(k.created_at)}`)), 'None'),
    h2('KOReader logins'), list(deliveries.koreader.map(k => row(k.username, `${k.member}, ${k.device}${k.revoked_at ? ', revoked' : ''}`,
      k.revoked_at ? null : danger('Revoke', `Revoke ${k.username}?`, after(() => rpc('admin_revoke_koreader', { p_username: k.username }))))), 'None'),
    h2('What admins did'), list(audit.map(a => row(`${a.action}${a.subject ? ': ' + a.subject : ''}`, `${a.actor || 'someone'}, ${when(a.at)}`)), 'Nothing yet')];
};
