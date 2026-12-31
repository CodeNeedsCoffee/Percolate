'use strict';
// limits are set in units of 1024, so members' storage is shown in them too
const GB = 1073741824;
const stored = n => +(n / GB).toFixed(1) + ' GB';
pages.Members = async () => {
  const [members, invites] = await Promise.all([rpc('admin_members'), rpc('admin_invites')]);
  const head = ['Member', 'Upload', 'Share', 'Invites', 'Storage used', 'Last seen'];
  const table = el('table', {}, el('thead', {}, el('tr', {}, head.map(t => el('th', { scope: 'col', textContent: t })))), el('tbody', {}, members.map(m => {
    const { upload, share, invites: limit } = permissions(m);
    const role = m.admin ? 'admin' : m.child ? 'child' : '';
    return el('tr', {}, el('td', {}, button(m.display_name, () => member(m.id), 'name'), el('small', { textContent: [role, m.disabled && 'disabled'].filter(Boolean).join(', ') })),
      el('td', {}, upload), el('td', {}, share), el('td', {}, m.admin ? 'No limit' : limit),
      el('td', { textContent: `${stored(m.storage_used)}${m.storage_limit == null ? '' : ' of ' + stored(m.storage_limit)}` }), el('td', { textContent: when(m.last_seen) }));
  })));

  const made = el('div');
  const who = input('Who it’s for (optional)');
  who.maxLength = 100;
  const invite = button('Create invite', async () => {
    const { code } = await api('/admin/invites', { note: who.value.trim() });
    const link = el('p', { className: 'code', textContent: `${location.origin}${location.pathname.replace(/\/admin\/.*$/, '')}/invite#${code}` });
    made.replaceChildren(list([row(who.value.trim() ? 'New invite for ' + who.value.trim() : 'New invite', [link, 'Copy it now; it isn’t shown again. It works once, for 7 days.'], button('Copy link', async () => {
      try { await navigator.clipboard.writeText(link.textContent); toast('Link copied'); } catch { // not allowed over plain http
        getSelection().selectAllChildren(link);
        toast('The link is selected; copy it from here');
      }
    }))]));
  }, 'main');
  const pending = invites.map(i => row(i.note ? 'Invite for ' + i.note : 'Invite from ' + i.created_by, `${i.note ? 'From ' + i.created_by + '. ' : ''}Unused, expires ${when(i.expires_at)}`,
    danger('Cancel', 'Cancel this invite?', async () => { await rpc('cancel_invite', { p_id: i.id }); toast('Cancelled'); await render(); }, 'Its link stops working.', 'Cancel invite')));

  const name = needed(input('Name')), username = needed(input('Username'));
  Object.assign(username, { pattern: '[a-z0-9_]{3,30}', autocapitalize: 'none' });
  const guardian = select('Guardian', members.filter(m => !m.child && !m.disabled).map(m => [m.id, m.display_name]), me().sub);
  const age = amount('Highest age rating they may see', 10, 0, 18);
  const child = button('Add child', async () => {
    if (!valid(name)) return;
    if (!username.checkValidity()) {
      username.focus();
      return toast('A username is 3 to 30 small letters, numbers or _.', 8);
    }
    if (!valid(age)) return;
    await api('/admin/children', { username: username.value.trim(), display_name: name.value.trim(), guardian_id: guardian.value, max_age: Number(age.value) });
    toast('Added. Their guardian pairs the child’s device in the app.');
    await render();
  });

  return [h1('Members'), note('Nobody can upload, share or invite until you turn it on, here or for new members in Settings. Changes are saved as you make them.'),
    h2('Permissions'), el('div', { className: 'list scroll' }, table),
    h2('Invites'), list(pending, 'No invites waiting'), tools(field('Who it’s for (optional)', who), invite), made,
    h2('Add a child account'), note('Children have no email. Their guardian pairs the child’s device in the app.'),
    tools(field('Name', name), field('Username', username), field('Guardian', guardian), field('Highest age rating', age), child)];
};

// the switches for one member, each saved when it changes
function permissions(m) {
  const c = {
    upload: box(m.display_name + ' may upload', m.admin || m.can_upload, m.admin), share: box(m.display_name + ' may share', m.admin || m.can_share, m.admin),
    invites: amount('Invites ' + m.display_name + ' may send', m.invite_limit), sees: box(m.display_name + ' sees my books', m.sees_my_books),
  };
  const put = extra => api('/admin/members/' + m.id, { can_upload: c.upload.checked, can_share: c.share.checked, invite_limit: Number(c.invites.value) || 0, ...extra }, 'PUT');
  live(c.upload, () => put());
  live(c.share, () => put());
  live(c.invites, () => put());
  live(c.sees, on => put({ sees_my_books: on }));
  return c;
}

const PROVIDERS = { google: 'Google', apple: 'Apple' };
const PLATFORMS = { ios: 'iPhone or iPad', android: 'Android', web: 'Web', koreader: 'KOReader', other: 'Other device' };
// one member, with everything that can be done to them
async function member(id) {
  const [members, roots] = await Promise.all([rpc('admin_members'), rpc('admin_roots')]);
  const m = members.find(x => x.id === id);
  if (!m) return go('Members');
  const again = () => member(id);
  const mine = id === me().sub;
  const act = async (run, done) => { await run(); toast(done); await again(); };

  const p = permissions(m);
  const gb = el('input', { type: 'number', min: 0, step: 'any', placeholder: 'default', ariaLabel: 'Storage limit in GB, empty for the default',
    value: m.storage_limit == null ? '' : +(m.storage_limit / GB).toFixed(1) });
  live(gb, v => rpc('admin_set_storage', { p_user: id, p_bytes: v === '' ? null : Math.round(Number(v) * GB) }));

  const devices = m.devices.map(d => row(d.name, `${PLATFORMS[d.platform] || d.platform}, last seen ${when(d.last_seen)}`,
    danger('Remove', `Remove ${d.name}?`, () => act(() => rpc('admin_remove_device', { p_device: d.id }), 'Removed'), 'It drops off this list. To make it sign in again, use Sign out everywhere.')));

  const search = needed(input('Book title')), found = el('div'), answer = el('p', { role: 'status' });
  const why = button('Look', async () => {
    if (!valid(search)) return;
    answer.textContent = '';
    const books = await rpc('admin_books', { p_query: search.value.trim() });
    found.replaceChildren(first8(books), list(books.slice(0, 8).map(b => row(b.title, b.owner || 'shared catalog', button('Why?', async () => {
      const r = await rpc('admin_why', { p_user: id, p_book: b.id });
      answer.textContent = `${b.title}: ${r.can_read ? 'they can see it. ' : 'they can’t see it. '}${r.reasons.join(' ')}`;
    }))), 'No books match'));
  });

  const actions = [];
  if (!m.child) {
    actions.push(row('Sign-in email', 'Sends them a code at ' + m.email, button('Send', () => act(() => api(`/admin/members/${id}/sign-in-email`, {}), 'Sent'))));
  }
  for (const s of m.sign_ins) {
    const by = PROVIDERS[s.provider] || s.provider;
    actions.push(row(by + ' sign-in', `Linked${s.email ? ' to ' + s.email : ''}, last used ${when(s.last_used)}`,
      danger('Unlink', `Unlink ${by} from ${m.display_name}?`, () => act(() => rpc('admin_unlink_sign_in', { p_user: id, p_provider: s.provider }), 'Unlinked'),
        `${mine ? 'That’s you: this page will ask you to sign in again. ' : 'They are signed out everywhere. '}They can still use an emailed code. Signing in with a ${by} account that has their sign-in email links it again.`)));
  }
  actions.push(row('Sign out everywhere', 'Every device has to sign in again', danger('Sign out', `Sign ${m.display_name} out everywhere?`, () => act(() => rpc('admin_sign_out', { p_user: id }), 'Signed out'), mine ? 'That’s you: this page will ask you to sign in again too.' : 'Every device has to sign in again.')));
  // the first root is any admin's to choose, and after that a root's
  if (m.admin && (!roots.length || roots.includes(me().sub))) {
    const set = on => async () => { await rpc('admin_set_root', { p_user: id, p_root: on }); toast(on ? 'Now the root account' : 'No longer the root account'); await render(); };
    actions.push(roots.includes(id)
      ? row('Root account', 'Works only on this page, and sees everyone’s wishes', danger('Remove root', `Stop ${m.display_name} being the root account?`, set(false), 'They stay an admin and can use the apps again. They no longer see everyone’s wishes.'))
      : row('Root account', 'Works only on this page, not in Steeped, and sees everyone’s wishes', careful('Make root', `Make ${m.display_name} the root account?`, set(true),
        `${mine ? 'That’s you. You' : 'They'} won’t be able to use Steeped or an e-reader with this account any more. Its books stay shared as they are, but its places, shelves and wishes can’t be opened there until you undo this.`)));
  }
  if (!mine) {
    if (m.second_factor) {
      actions.push(row('Lost second factor', 'Only after you’re sure it’s really them',
        danger('Reset', `Turn off two-factor for ${m.display_name}?`, () => act(() => api(`/admin/members/${id}/reset-factor`, {}), 'Turned off. They can set it up again in the app'), 'Until they set it up again, an emailed code is enough to get in.', 'Turn off')));
    }
    if (!m.child) {
      actions.push(row('Admin', 'Admins manage members, books and the server',
        m.admin ? danger('Remove admin', `Stop ${m.display_name} being an admin?`, () => act(() => rpc('admin_set_admin', { p_user: id, p_admin: false }), 'No longer an admin'), 'They stay a member.')
          : careful('Make admin', `Make ${m.display_name} an admin?`, () => act(() => rpc('admin_set_admin', { p_user: id, p_admin: true }), 'Now an admin'), 'They can manage every member, book and setting, and remove other admins.')));
    }
    if (!m.admin) {
      actions.push(m.disabled
        ? row('Disabled', 'They can’t use the server; nothing is deleted', button('Enable', () => act(() => rpc('admin_set_disabled', { p_user: id, p_disabled: false }), 'Enabled')))
        : row('Disable', 'They can’t use the server; nothing is deleted',
          danger('Disable', `Disable ${m.display_name}?`, () => act(() => rpc('admin_set_disabled', { p_user: id, p_disabled: true }), 'Disabled'), 'They can’t use the server until you enable them. Nothing is deleted.')));
      actions.push(row('Remove member', 'Deletes their account, books, progress and any child accounts they look after',
        danger('Remove', `Remove ${m.display_name} and everything of theirs?`, async () => {
          await api('/admin/members/' + id, null, 'DELETE');
          toast('Removed');
          go('Members');
        }, 'Their account, books, progress and any child accounts they look after are deleted. This can’t be undone.', 'Remove for good')));
    }
  }

  show('member ' + id, back('Back to members', () => go('Members')), h1(m.display_name),
    note(['@' + m.username, m.email && !m.child && m.email, m.admin && (roots.includes(id) ? 'root account' : 'admin'), m.disabled && 'disabled', m.second_factor && 'two-factor on', 'last seen ' + when(m.last_seen)].filter(Boolean).join(', ')),
    m.child ? note(`Child of ${m.guardian}. Sees up to age ${m.max_age}, spice ${m.max_spice}; social features ${m.social_open ? 'open' : 'closed'}. The guardian changes these in the app.`) : null,
    h2('Permissions'), list([
      m.admin ? row('Upload, share and invite', 'Admins always can') : [row('Upload', 'Add books of their own', p.upload), row('Share', 'Let others see their books', p.share), row('Invites', 'How many people they may invite', p.invites),
        row('Sees my books', 'All the books you own', p.sees)],
      row('Storage limit, in GB', `${stored(m.storage_used)} used. Leave empty for the server’s default`, gb)].flat()),
    h2('Account'), list(actions), h2('Devices'), list(devices, 'No devices yet'),
    h2('Why can’t they see a book?'), tools(field('Book title', search), why), answer, found);
}
