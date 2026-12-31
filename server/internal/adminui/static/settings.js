'use strict';
pages.Settings = async () => {
  const [s, addons, features] = await Promise.all([rpc('admin_settings'), getPlugins(), api('/features')]);
  const d = s.member_defaults || {};
  const set = (key, value) => rpc('admin_save_settings', { p_settings: { [key]: value } });
  const setting = (key, control, read = v => v.trim()) => live(control, v => set(key, read(v)));
  const defaults = {
    can_upload: box('New members can upload', d.can_upload), can_share: box('New members can share', d.can_share),
    invite_limit: amount('Invites new members may send', d.invite_limit || 0),
  };
  for (const c of Object.values(defaults)) {
    live(c, () => set('member_defaults', { can_upload: defaults.can_upload.checked, can_share: defaults.can_share.checked, invite_limit: Number(defaults.invite_limit.value) || 0 }));
  }
  const fromGB = v => Math.round(Number(v) * GB);
  const storage = amount('Gigabytes per member', +(s.default_storage_bytes / GB).toFixed(1));
  storage.step = 'any';
  const notice = el('textarea', { value: s.notice || '', maxLength: 2000 });
  const state = on => tag(on ? 'ok' : 'soft', on ? 'On' : 'Off');
  const starts = el('small', { textContent: 'An hour from 0 to 23. Now ' + nightly(s.nightly_hour) });

  return [h1('Settings'), note('Changes are saved as you make them.'),
    h2('Limits'), list([
      row('Streams at once', 'The same person’s oldest stream stops first. A change takes up to half a minute', setting('max_streams', amount('Streams at once', s.max_streams, 1, 1000), Number)),
      row('Storage per member, in GB', 'Can be changed for each person', setting('default_storage_bytes', storage, fromGB)),
      row('Nightly work starts at', starts, live(amount('Hour nightly work starts', s.nightly_hour, 0, 23), async v => {
        await set('nightly_hour', Number(v));
        starts.textContent = 'An hour from 0 to 23. Now ' + nightly(Number(v));
      })),
    ]),
    h2('New members can'), list([
      row('Upload', 'Add books of their own', defaults.can_upload),
      row('Share', 'Let others see their books', defaults.can_share),
      row('Invite', 'How many people each may invite', defaults.invite_limit),
    ]),
    h2('Shown to members'),
    field('Server name', setting('server_name', el('input', { value: s.server_name || '', maxLength: 200 }))),
    field('Contact for complaints about content', setting('contact', el('input', { value: s.contact || '', maxLength: 200 }))),
    field('Message to everyone, such as planned downtime', notice),
    tools(button('Save message', async () => { await set('notice', notice.value.trim()); toast(notice.value.trim() ? 'Members see it now' : 'Message removed'); }, 'main')),
    h2('Connections'), list([
      row('Push notifications', features.push ? 'Through your own Firebase project' : 'Needs your own Firebase project’s settings file on the server', state(features.push)),
      row('Email to Kindle', features.kindle.available ? 'Sent from ' + features.kindle.from_address : 'Needs an email account in the server’s settings', state(features.kindle.available)),
      row('Book details from outside', 'Looks up covers and descriptions', state(features.lookup)),
      row('Notices to admins', 'You get one when a job fails', button('Send me a test', async () => { await rpc('admin_test_notice'); toast('Sent; look in the app'); })),
    ]),
    h2('Plugins'), addons && !addons.confined ? note('This server can’t fence plugins in. An approved plugin can read and change your books and read the server’s Firebase key file, so approve only ones you trust.') : null,
    addons ? list(addons.plugins.map(p => tagged(p.approved ? 'ok' : 'warn', p.approved ? 'On' : 'Waiting', row(p.name,
      [`${PLUGINS[p.kind] || capital(p.kind)}. ${p.approved ? 'Approved' : 'Not running until you approve it'}`, `${p.kind === 'service' ? (p.approved ? 'It can ' : 'It asks to ') + given(p) : p.kind === 'browse' ? 'It is only an address, not a program' : addons.confined ? 'It can use the network' : 'It has the server’s access to files and the network'}. Fingerprint ${p.code_sha256.slice(0, 12)}`],
      p.approved && p.kind === 'import' ? button('Run', async () => { await api(`/admin/plugins/${p.slug}/run`, {}); toast('Added to the queue. It starts within a minute.'); }) : null,
      // approval is for exactly the files listed, so a changed plugin asks again
      p.approved ? button('Withdraw', approve(p, false)) : careful('Approve', p.kind === 'service' ? `Let ${p.name} in?` : `Let ${p.name} run?`, approve(p, true), p.kind === 'service' ? `It will be able to ${given(p)}. Only the root account can approve it.` : addons.confined
        ? 'It is a program that runs on your server and can use the network. Approve it only if you trust where it came from.'
        : 'This server can’t fence it in: it can read and change your books, read the Firebase key file and use the network. Approve it only if you trust where it came from.')))),
      'No plugins in the server’s plugin folder') : list([row('No plugin folder is set up', 'Set one where the server runs to use plugins')]),
    catalogSection()];
};

const PLUGINS = { backup: 'Copies backups elsewhere', browse: 'Finds books to wish for on a Refill server', import: 'Imports books', metadata: 'Finds book details', notify: 'Sends notices', service: 'Another program of yours, which asks this server for things' };
const SCOPES = {
  wishes: () => 'see every open wish, including private ones, but not who made them',
  books: p => `add books to ${p.books_to}’s, and fill wishes with them`,
};
const given = p => p.scopes.map(s => SCOPES[s] ? SCOPES[s](p) : s).join('; ');
const approve = (p, approved) => after(() => api('/admin/plugins/' + p.slug, { approved, code_sha256: p.code_sha256 }, 'PUT'));

// plugins the host's chosen catalog offers
function catalogSection() {
  const found = el('div');
  return [tools(button('Browse the catalog', async () => {
    const { plugins } = await api('/admin/plugin-catalog').catch(e => {
      throw e.status === 501 ? new Error('No catalog is set in the server’s settings') : e;
    });
    found.replaceChildren(list(plugins.map(p => row(`${p.name} ${p.version}`, [PLUGINS[p.kind] || capital(p.kind), p.description],
      careful('Install', `Install ${p.name}?`, async () => {
        await api('/admin/plugin-catalog/' + p.slug, {});
        toast('Installed; approve it above');
        await render();
      }, 'It is a program that will run on your server once you approve it.'))), 'The catalog is empty'));
  })), found];
}
