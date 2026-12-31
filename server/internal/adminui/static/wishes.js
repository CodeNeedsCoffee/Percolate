'use strict';
// ---------- what everyone wishes for: the root account's alone ----------
const FORMS = { audiobook: 'audiobook', ebook: 'ebook', print: 'printed book', paperback: 'paperback', hardcover: 'hardcover', comic: 'comic' };
const SHOWN = { private: 'only them', friends: 'friends', group: 'a circle', public: 'everyone' };
const wanted = w => (w.formats && !w.formats.length ? 'any form' : (w.formats || [w.format]).map(f => FORMS[f] || f).join(' or '));

pages.Wishes = async () => {
  const about = note('Every book somebody is still waiting for, whoever they show it to.');
  if (!(await rpc('admin_roots')).includes(me().sub)) {
    return [h1('Wishes'), about, list([row('Only the root account can see these', 'An admin is made the root account under Members')])];
  }
  const wishes = await rpc('admin_wishes');
  return [h1('Wishes'), about, list(wishes.map(w => row([w.title, w.author].filter(Boolean).join(', by '),
    [`${w.person} wants ${wanted(w)}${w.year ? `, from ${w.year}` : ''}`, w.note ? `“${w.note}”` : '', `Shown to ${SHOWN[w.scope] || w.scope}. Added ${when(w.created_at)}`])), 'Nobody is waiting for a book')];
};
