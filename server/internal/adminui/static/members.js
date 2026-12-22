'use strict';
pages.Members = async () => {
  const [members, invites] = await Promise.all([rpc('admin_members'), rpc('admin_invites')]);
  const rows = members.map(m => row(m.display_name,
    ['@' + m.username, m.admin && 'admin', m.child && 'child of ' + m.guardian, m.disabled && 'disabled',
      `${size(m.storage_used)} of ${m.storage_limit == null ? 'no limit' : size(m.storage_limit)}`, 'last seen ' + when(m.last_seen)].filter(Boolean).join(', '),
    button('Manage', () => member(m.id))));

  const link = el('p', { className: 'code' });
  const invite = button('Create invite', async () => {
    const { code } = await api('/admin/invites', {});
    link.textContent = `${location.origin}/admin/join.html#${code}\nCode: ${code}`;
    link.style.whiteSpace = 'pre-line';
    toast('Copy it now; it isn’t shown again');
  }, 'main');
  const pending = invites.map(i => row('Invite from ' + i.created_by, 'Expires ' + when(i.expires_at),
    danger('Cancel', 'Cancel this invite?', async () => { await rpc('cancel_invite', { p_id: i.id }); await render(); })));

  const name = input('Name'), username = input('Username');
  const guardian = select('Guardian', members.filter(m => !m.child && !m.disabled).map(m => [m.id, m.display_name]), me().sub);
  const age = input('Oldest rating they may see', 10, 'number');
  const child = button('Add child', async () => {
    await api('/admin/children', { username: username.value.trim(), display_name: name.value.trim(), guardian_id: guardian.value, max_age: Number(age.value) });
    toast('Added. Their guardian pairs the child’s device in the app.');
    await render();
  });

  return [h1('Members'), list(rows),
    h2('Invites'), tools(invite), link, list(pending, 'No invites waiting'),
    h2('Add a child account'), tools(name, username, field('Guardian', guardian), field('Highest age rating', age), child)];
};

// one member, with everything that can be done to them
async function member(id) {
  const m = (await rpc('admin_members')).find(x => x.id === id);
  if (!m) return go('Members');
  const again = () => member(id);
  const mine = id === me().sub;
  const act = async (run, done) => { await run(); toast(done); await again(); };

  const upload = check('Upload', m.can_upload), share = check('Share', m.can_share), sees = check('Sees my books', m.sees_my_books);
  const invites = input('Invites they may send', m.invite_limit, 'number');
  const gb = input('Storage limit in GB, empty for the default', m.storage_limit == null ? '' : +(m.storage_limit / 1073741824).toFixed(1), 'number');
  gb.placeholder = 'default';
  const shown = gb.value;
  const save = button('Save', () => act(async () => {
    if (!m.admin) await api('/admin/members/' + id, { can_upload: upload.box.checked, can_share: share.box.checked, invite_limit: Number(invites.value) || 0, sees_my_books: sees.box.checked }, 'PUT');
    if (gb.value !== shown) await rpc('admin_set_storage', { p_user: id, p_bytes: gb.value === '' ? null : Math.round(Number(gb.value) * 1073741824) });
  }, 'Saved'), 'main');

  const devices = m.devices.map(d => row(d.name, `${d.platform}, last seen ${when(d.last_seen)}`,
    danger('Remove', `Remove ${d.name}?`, () => act(() => rpc('admin_remove_device', { p_device: d.id }), 'Removed'))));

  const search = input('Book title'), found = el('div'), answer = el('p');
  const why = button('Look', async () => {
    const books = await rpc('admin_books', { p_query: search.value.trim() });
    found.replaceChildren(list(books.slice(0, 8).map(b => row(b.title, b.owner || 'shared catalog', button('Why?', async () => {
      const r = await rpc('admin_why', { p_user: id, p_book: b.id });
      answer.textContent = `${b.title}: ${r.can_read ? 'they can see it. ' : 'they can’t see it. '}${r.reasons.join(' ')}`;
    }))), 'No books match'));
  });

  const actions = [];
  if (!m.child) {
    actions.push(row('Sign-in email', 'Sends them a code at ' + m.email, button('Send', () => act(() => api(`/admin/members/${id}/sign-in-email`, {}), 'Sent'))));
  }
  actions.push(row('Sign out everywhere', 'Every device has to sign in again', danger('Sign out', `Sign ${m.display_name} out everywhere?`, () => act(() => rpc('admin_sign_out', { p_user: id }), 'Signed out'))));
  if (!mine) {
    if (m.second_factor) {
      actions.push(row('Lost second factor', 'Only after you’re sure it’s really them',
        danger('Reset', `Turn off two-factor for ${m.display_name}?`, () => act(() => api(`/admin/members/${id}/reset-factor`, {}), 'Reset'))));
    }
    if (!m.child) {
      actions.push(row('Admin', 'Admins manage members, books and the server',
        danger(m.admin ? 'Remove admin' : 'Make admin', `${m.admin ? 'Stop' : 'Make'} ${m.display_name} ${m.admin ? 'being' : 'an'} admin?`,
          () => act(() => rpc('admin_set_admin', { p_user: id, p_admin: !m.admin }), 'Done'))));
    }
    if (!m.admin) {
      actions.push(row(m.disabled ? 'Disabled' : 'Disable', 'They can’t use the server; nothing is deleted',
        danger(m.disabled ? 'Enable' : 'Disable', `${m.disabled ? 'Enable' : 'Disable'} ${m.display_name}?`,
          () => act(() => rpc('admin_set_disabled', { p_user: id, p_disabled: !m.disabled }), 'Done'))));
      actions.push(row('Remove member', 'Deletes their account, books, progress and any child accounts they look after',
        danger('Remove', `Remove ${m.display_name} and everything of theirs? This cannot be undone.`, async () => {
          await api('/admin/members/' + id, null, 'DELETE');
          toast('Removed');
          go('Members');
        })));
    }
  }

  show(tools(button('Back', () => go('Members'))), h1(m.display_name),
    note(`@${m.username}${m.email && !m.child ? ', ' + m.email : ''}${m.second_factor ? ', two-factor on' : ''}`),
    m.child ? note(`Child of ${m.guardian}. Sees up to age ${m.max_age}, spice ${m.max_spice}; social features ${m.social_open ? 'open' : 'closed'}. The guardian changes these in the app.`) : null,
    m.admin ? note('Admins can always upload and share.') : tools(upload.label, share.label, sees.label, field('Invites', invites)),
    field('Storage limit (GB)', gb), tools(save),
    h2('Account'), list(actions), h2('Devices'), list(devices, 'No devices yet'),
    h2('Why can’t they see a book?'), tools(search, why), answer, found);
}
