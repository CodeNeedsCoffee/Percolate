'use strict';
// Sharing your own books: groups of people, collections of books, and blocking one title.
// The database only lets anyone change their own.
pages.Sharing = async () => {
  const mine = me().sub;
  const [members, groups, libraries, rules] = await Promise.all([
    rpc('admin_members'),
    rest(`access_groups?owner_id=eq.${mine}&select=id,name,access_group_members(member_id)&order=name`),
    rest(`libraries?owner_id=eq.${mine}&select=id,name,all_books,library_books(book_id,books(title)),library_access(id,person_id,group_id)&order=name`),
    rest(`book_rules?select=id,allow,person_id,group_id,books!inner(title,owner_id)&books.owner_id=eq.${mine}&allow=eq.false`),
  ]);
  const others = members.filter(m => m.id !== mine);
  const person = id => (members.find(m => m.id === id) || {}).display_name || 'someone';
  const group = id => (groups.find(g => g.id === id) || {}).name || 'a group';
  const who = x => (x.person_id ? person(x.person_id) : group(x.group_id));
  const everyone = () => [...others.map(m => ['p:' + m.id, m.display_name]), ...groups.map(g => ['g:' + g.id, 'Group: ' + g.name])];
  const target = value => (value.startsWith('p:') ? { person_id: value.slice(2) } : { group_id: value.slice(2) });
  const then = async run => {
    try { await run(); } catch (err) {
      // the database's own refusal: sharing is only with people whose profile you can see
      throw err.message === 'You’re not allowed to do that.' ? new Error('You can only choose people whose profile you can see. Add them as a friend in the app first.') : err;
    }
    await render();
  };
  // choosing does nothing by itself; the button does it and says what happened
  const pick = (control, label, run, done) => [control, button(label, async () => {
    if (!control.value) return toast('Choose a name first.', 8);
    const chosen = control.selectedOptions[0].textContent.replace('Group: ', 'the group ');
    await then(run);
    toast(done(chosen), 6);
  })];

  const groupName = needed(input('New group name'));
  const groupRows = groups.map(g => {
    const add = select('Add to ' + g.name, [['', 'Add someone…'], ...others.filter(m => !g.access_group_members.some(x => x.member_id === m.id)).map(m => [m.id, m.display_name])]);
    const adding = pick(add, 'Add', () => rest('access_group_members', { group_id: g.id, member_id: add.value }), who => `${who} is in ${g.name} now.`);
    return row(g.name, '', g.access_group_members.map(x => chip(person(x.member_id),
      () => then(() => rest(`access_group_members?group_id=eq.${g.id}&member_id=eq.${x.member_id}`, null, 'DELETE')))), adding,
      danger('Delete', `Delete the group ${g.name}?`, () => then(() => rest('access_groups?id=eq.' + g.id, null, 'DELETE')), 'The people stay members, but lose what was shared with the group.'));
  });

  const collectionName = needed(input('New collection name'));
  const collections = libraries.map(l => {
    const share = select('Share ' + l.name, [['', 'Share with…'], ...everyone()]);
    const sharing = pick(share, 'Share', () => rest('library_access', { library_id: l.id, ...target(share.value) }), who => `${l.name} is now shared with ${who}.`);
    return row(l.name, l.all_books ? 'All your books' : count(l.library_books.length, 'book'),
      l.library_access.map(a => chip(who(a), () => then(() => rest('library_access?id=eq.' + a.id, null, 'DELETE')))), sharing,
      l.all_books ? null : button('Books', () => collectionBooks(l, mine)),
      l.all_books ? null : danger('Delete', `Delete the collection ${l.name}?`, () => then(() => rest('libraries?id=eq.' + l.id, null, 'DELETE')), 'The books stay, but people who saw them only through it no longer will.'));
  });

  const search = input('One of your books'), found = el('div');
  const blocked = select('Block from', everyone());
  const look = button('Find', async () => {
    const books = await rest(`books?owner_id=eq.${mine}&deleted_at=is.null&title=ilike.${encodeURIComponent('*' + search.value.trim() + '*')}&select=id,title&limit=8`);
    found.replaceChildren(list(books.map(b => row(b.title, '', danger('Block', `Hide “${b.title}” from ${blocked.selectedOptions[0].textContent.replace('Group: ', '')}?`,
      () => then(() => rest('book_rules', { book_id: b.id, allow: false, ...target(blocked.value) }))))), 'No books of yours match'));
  });

  return [h1('Sharing'), note('This is about your own books. Members share theirs in the app.'),
    h2('Groups of people'), list(groupRows, 'No groups yet'),
    tools(field('New group name', groupName), button('Add group', () => valid(groupName) && then(() => rest('access_groups', { owner_id: mine, name: groupName.value.trim() })))),
    h2('Collections'), list(collections, 'No collections yet'),
    tools(field('New collection name', collectionName), button('Add collection', () => valid(collectionName) && then(() => rest('libraries', { owner_id: mine, name: collectionName.value.trim() })))),
    h2('Blocked titles'), list(rules.map(r => row(r.books.title, 'Hidden from ' + who(r),
      button('Unblock', () => then(() => rest('book_rules?id=eq.' + r.id, null, 'DELETE'))))), 'Nothing is blocked'),
    everyone().length ? tools(field('One of your books', search), field('Hide it from', blocked), look) : note('Nobody else is here yet to hide a book from.'), found];
};

async function collectionBooks(l, mine) {
  const inside = await rest(`library_books?library_id=eq.${l.id}&select=book_id,books(title)`);
  const search = input('One of your books'), found = el('div');
  const again = () => collectionBooks(l, mine);
  const look = button('Find', async () => {
    const books = await rest(`books?owner_id=eq.${mine}&deleted_at=is.null&title=ilike.${encodeURIComponent('*' + search.value.trim() + '*')}&select=id,title&limit=20`);
    found.replaceChildren(list(books.filter(b => !inside.some(x => x.book_id === b.id)).map(b => row(b.title, '',
      button('Add', async () => { await rest('library_books', { library_id: l.id, book_id: b.id }); await again(); }))), 'No other books of yours match'));
  });
  show('collection ' + l.id, back('Back to sharing', () => render()), h1(l.name), list(inside.map(x => row(x.books ? x.books.title : 'A book', '',
    button('Remove', async () => { await rest(`library_books?library_id=eq.${l.id}&book_id=eq.${x.book_id}`, null, 'DELETE'); await again(); }))), 'No books in it'),
    h2('Add a book'), tools(field('One of your books', search), look), found);
}
