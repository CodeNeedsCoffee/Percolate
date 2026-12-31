'use strict';
let bookQuery = '', bookFilter = '', bookPage = 0;
const picked = new Set();
const AUDIENCES = [['', 'Not set'], ['children', 'Children'], ['middle_grade', 'Middle grade'], ['young_adult', 'Young adult'], ['new_adult', 'New adult'], ['adult', 'Adult']];
const names = text => text.split(',').map(s => s.trim()).filter(Boolean);
const number = text => (String(text).trim() === '' ? null : Number(text));

pages.Books = async () => {
  const [books, releases] = await Promise.all([rpc('admin_books', { p_query: bookQuery, p_offset: bookPage * 50, p_filter: bookFilter }), rpc('admin_releases')]);
  const search = input('Title, author or series', bookQuery);
  const filter = select('Show', [['', 'All books'], ['unrated', 'No age rating'], ['offered', 'Offered by members'], ['deleted', 'Deleted']], bookFilter);
  const find = () => { bookQuery = search.value.trim(); bookFilter = filter.value; bookPage = 0; picked.clear(); render(); };
  filter.onchange = find;

  const chosen = el('b', { role: 'status' }), bulkBar = el('div', { className: 'bulk' });
  const selected = () => {
    bulkBar.hidden = !picked.size;
    chosen.textContent = count(picked.size, 'book') + ' selected';
  };
  selected();
  const rows = books.map(b => {
    const tick = check('', picked.has(b.id));
    tick.box.ariaLabel = 'Select ' + b.title;
    tick.box.onchange = () => { tick.box.checked ? picked.add(b.id) : picked.delete(b.id); selected(); };
    const extra = bookFilter === 'offered'
      ? button('Accept', async () => { await rpc('accept_offered_book', { p_book: b.id }); toast('It’s yours now'); await render(); })
      : null;
    return el('div', { className: 'row' }, tick.label, cover(b),
      el('div', { className: 'text' }, el('b', { textContent: b.title }), el('small', { textContent:
        [b.authors.join(', '), b.series && `${b.series} ${b.sequence ?? ''}`.trim(), b.min_age == null ? 'not rated' : b.min_age + '+', b.owner || 'shared catalog'].filter(Boolean).join(', ') })),
      extra, button('Edit', () => editBook(b)));
  });

  const age = optional('Age rating', '', 0, 18), tags = input('Tags, separated by commas'), series = input('Series');
  const bulk = button('Apply to selected', async () => {
    const patch = {};
    if (age.value !== '') patch.min_age = Number(age.value);
    if (tags.value.trim()) patch.tags = names(tags.value);
    if (series.value.trim()) patch.series = series.value.trim();
    if (!picked.size || !Object.keys(patch).length) return toast('Fill in something to change.', 8);
    if (!valid(age) || !await ask(`Change ${count(picked.size, 'book')}?`, patch.tags ? 'The tags replace the ones they have.' : '', 'Change')) return;
    await rpc('admin_edit_books', { p_books: [...picked], p_patch: patch });
    picked.clear();
    toast('Saved');
    await render();
  });

  bulkBar.append(chosen, tools(field('Age rating', age), field('Tags, separated by commas', tags), field('Series', series), bulk,
    button('Clear', () => { picked.clear(); render(); })));

  return [h1('Books'), note('Every member’s books, by title, rating and owner.'),
    el('details', {}, el('summary', { textContent: 'Upload a book' }), uploader()),
    tools(field('Title, author or series', search), field('Show', filter), button('Search', find)), list(rows, 'No books match'),
    tools(bookPage > 0 ? button('Previous', () => { bookPage--; render(); }) : null,
      books.length === 50 ? button('Next', () => { bookPage++; render(); }) : null),
    bulkBar, tidyNames(), releaseDates(releases)];
};

async function editBook(b) {
  const [warnings, chapters] = await Promise.all([rest('content_warnings?select=slug,label&order=label'), rpc('admin_chapters', { p_book: b.id })]);
  const f = {
    title: needed(input('Title', b.title)), subtitle: input('Subtitle', b.subtitle), authors: input('Authors, separated by commas', b.authors.join(', ')),
    narrators: input('Narrators, separated by commas', b.narrators.join(', ')), series: input('Series', b.series), sequence: input('Number in series', b.sequence),
    tags: input('Tags, separated by commas', b.tags.join(', ')), language: input('Language', b.language), isbn: input('ISBN', b.isbn), asin: input('ASIN', b.asin),
    min_age: optional('Age rating, 0 to 18', b.min_age, 0, 18), spice: optional('Spice, 0 to 5', b.spice, 0, 5),
    audience: select('Audience', AUDIENCES, b.audience || ''),
    description: el('textarea', { value: b.description || '', ariaLabel: 'Description' }),
  };
  const boxes = warnings.map(w => ({ slug: w.slug, ...check(w.label, b.warnings.includes(w.slug)) }));
  const save = button('Save', async () => {
    if (!valid(...Object.values(f))) return;
    const patch = {
      title: f.title.value.trim(), subtitle: f.subtitle.value.trim(), description: f.description.value.trim(), language: f.language.value.trim(),
      authors: names(f.authors.value), narrators: names(f.narrators.value), series: f.series.value.trim(), sequence: number(f.sequence.value),
      tags: names(f.tags.value), isbn: f.isbn.value.trim(), asin: f.asin.value.trim(), min_age: number(f.min_age.value),
      spice: number(f.spice.value), audience: f.audience.value, warnings: boxes.filter(x => x.box.checked).map(x => x.slug),
    };
    patch.isbn = patch.isbn.replace(/[\s-]/g, '');
    if (patch.isbn && !/^(\d{9}[\dXx]|\d{13})$/.test(patch.isbn)) return toast('An ISBN is 10 or 13 digits.', 8);
    if (patch.asin && patch.asin.length !== 10) return toast('An ASIN is 10 characters.', 8);
    await rpc('admin_edit_books', { p_books: [b.id], p_patch: patch });
    saved = typed();
    toast('Saved');
  }, 'main');
  const typed = () => JSON.stringify([Object.values(f).map(c => c.value), boxes.map(x => x.box.checked)]);
  let saved = typed();

  const stamp = ms => new Date(ms).toISOString().slice(11, 19);
  const marks = el('textarea', { value: chapters.map(c => `${stamp(c.start_ms)} ${c.title}`).join('\n'), ariaLabel: 'Chapters' });
  const saveChapters = button('Save chapters', async () => {
    const parsed = marks.value.split('\n').map(l => l.trim()).filter(Boolean).map(line => {
      const m = line.match(/^(\d+):(\d\d):(\d\d)\s+(.+)$/);
      if (!m) throw new Error(`Write each chapter as 0:00:00 Title. This line isn’t: ${line.slice(0, 60)}`);
      return { start_ms: ((+m[1] * 60 + +m[2]) * 60 + +m[3]) * 1000, title: m[4] };
    });
    await rpc('admin_set_chapters', { p_book: b.id, p_chapters: parsed });
    savedMarks = marks.value;
    toast('Saved');
  });

  let savedMarks = marks.value;

  const picture = el('input', { type: 'file', accept: 'image/jpeg,image/png,image/webp', ariaLabel: 'New cover' });
  const art = el('div', { className: 'art' }, b.cover ? cover(b, 'cover big') : note('No cover.'));
  const replace = button('Replace cover', async () => {
    const file = picture.files[0];
    if (!file) return toast('Choose a picture first.', 8);
    await fresh();
    const res = await reach(`/api/v1/admin/books/${b.id}/cover`, { method: 'PUT', headers: { ...HERE, Authorization: 'Bearer ' + token }, body: file });
    if (!res.ok) throw Object.assign(new Error(explain(res.status, await res.json().catch(() => null))), { status: res.status });
    clearCovers(b.id);
    b.cover = true;
    art.replaceChildren(cover(b, 'cover big'));
    picture.value = '';
    toast('Cover replaced');
  });

  const other = needed(input('Title of the other edition')), found = el('div');
  const join = button('Find', async () => {
    if (!valid(other)) return;
    const books = (await rpc('admin_books', { p_query: other.value.trim() })).filter(x => x.id !== b.id && x.work_id !== b.work_id);
    found.replaceChildren(first8(books), list(books.slice(0, 8).map(x => row(x.title, x.owner || 'shared catalog', button('Same story', async () => {
      await rpc('admin_join_editions', { p_book: b.id, p_other: x.id });
      toast('Joined');
    }))), 'No other books match'));
  });

  show('book ' + b.id, back('Back to ' + page.toLowerCase(), () => render()), h1(b.title), note('Owned by ' + (b.owner || 'the shared catalog')),
    b.folders.length ? note('Folder: ' + b.folders.join(', ')) : null,
    art, tools(field('New cover', picture), replace),
    Object.entries(f).map(([k, control]) => field(control.ariaLabel, control)),
    h2('Content warnings'), el('div', { className: 'checks' }, boxes.map(x => x.label)), tools(save),
    h2('Chapters'), note('One per line: hours:minutes:seconds, then the title.'), marks, tools(saveChapters),
    h2('Editions'), note('Editions of one story share reviews and progress.'), tools(field('Title of the other edition', other), join,
      button('Separate from other editions', async () => { await rpc('admin_split_edition', { p_book: b.id }); toast('Separated'); })), found,
    h2(b.deleted_at ? 'Deleted' : 'Delete'), tools(b.deleted_at
      ? button('Restore', async () => { await rpc('admin_trash_book', { p_book: b.id, p_restore: true }); toast('Restored'); render(); })
      : danger('Delete book', `Delete “${b.title}”?`, async () => { await rpc('admin_trash_book', { p_book: b.id }); toast('Deleted'); render(); }, 'It can be restored for 30 days, from Books, Deleted.')));
  unsaved = () => typed() !== saved || marks.value !== savedMarks;
}

function tidyNames() {
  const kind = select('Kind', [['people', 'Authors and narrators'], ['series', 'Series'], ['tags', 'Tags']], 'people');
  const match = input('Name contains'), found = el('div');
  const showNames = async () => {
    const all = (await rpc('admin_names', { p_kind: kind.value })).filter(n => n.name.toLowerCase().includes(match.value.trim().toLowerCase()));
    found.replaceChildren(all.length > 40 ? note(`The first 40 of ${all.length}. Fill in part of a name to see others.`) : '', list(all.slice(0, 40).map(n => row(n.name, count(n.books, 'book'), button('Rename', async () => {
      const to = await ask(`Rename “${n.name}”?`, 'Using a name that’s already there merges the two.', 'Rename', '', needed(input('New name', n.name)));
      if (!to || to === n.name) return;
      await rpc('admin_rename', { p_kind: kind.value, p_id: n.id, p_name: to });
      toast('Renamed');
      await showNames();
    }))), 'Nothing matches'));
  };
  return [h2('Tidy names'), note('Fix a spelling, or merge two spellings of one name.'), tools(field('Kind', kind), field('Name contains', match), button('Show', showNames)), found];
}

function releaseDates(releases) {
  const title = needed(input('Title')), series = input('Series'), author = input('Author'), date = input('Release date', '', 'date');
  const format = select('Format', [['audiobook', 'Audiobook'], ['ebook', 'Ebook'], ['print', 'Print'], ['comic', 'Comic']], 'audiobook');
  const add = button('Add release', async () => {
    if (!valid(title, date)) return;
    await rpc('admin_save_release', { p_title: title.value.trim(), p_format: format.value,
    p_date: date.value || null, p_series: series.value.trim(), p_author: author.value.trim() });
    toast('Added');
    await render();
  });
  return [h2('Release dates'), list(releases.map(r => row(r.title, [capital(r.format), r.release_date ? day(r.release_date) : 'no date yet', r.series, r.author].filter(Boolean).join(', '),
    r.source === 'manual' ? danger('Remove', `Remove the release of “${r.title}”?`, async () => { await rpc('admin_delete_release', { p_release: r.id }); toast('Removed'); await render(); }) : null)), 'No releases yet'),
  tools(...[title, format, date, series, author].map(c => field(c.ariaLabel, c)), add)];
}

let uploading = false;
addEventListener('beforeunload', e => { if (uploading) e.preventDefault(); });
function uploader() {
  const files = el('input', { type: 'file', multiple: true, accept: '.m4b,.m4a,.mp3,.flac,.epub,.pdf,.cbz,.cbr', ariaLabel: 'Files of one book' });
  const title = input('Title (optional)');
  const status = el('p', { role: 'status' }), bar = el('progress', { max: 100, value: 0, hidden: true, ariaLabel: 'Upload' });
  const say = (text, kind = '') => { status.className = kind; status.textContent = text; };
  const start = button('Upload as one book', async () => {
    // parts play in name order, so 2 comes before 10
    const chosen = [...files.files].sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
    if (!chosen.length) return say('Choose the files first.', 'bad');
    const total = chosen.reduce((n, f) => n + f.size, 0);
    let sent = 0;
    uploading = true;
    bar.hidden = false;
    try {
      let book = '';
      for (const [i, file] of chosen.entries()) {
        const made = await upload(file, { title: title.value.trim(), book_id: book }, at => {
          bar.value = total ? 100 * (sent + at) / total : 0;
          say(`Uploading ${file.name}${chosen.length > 1 ? `, ${i + 1} of ${chosen.length}` : ''}`);
        });
        sent += file.size;
        book = book || made;
      }
      say('Added. Members see it once you share your books with them. ', 'ok');
      status.append(button('Open Sharing', () => go('Sharing')));
      files.value = title.value = '';
      if (!status.isConnected) toast('The upload finished');
    } catch (err) {
      say(err.message, 'bad');
      if (!status.isConnected) toast('The upload stopped. ' + err.message, 8);
    }
    uploading = false;
    bar.hidden = true;
  }, 'main');
  return el('div', {}, note('Choose every file of one book. Keep this tab open while it uploads.'), tools(field('Files', files), field('Title (optional)', title), start), bar, status);
}

// sends one file in pieces and returns the id of the book it ended up in
async function upload(file, about, progress) {
  const { id } = await api('/uploads', { name: file.name, size: file.size, ...about });
  const piece = 8 * 1024 * 1024;
  for (let at = 0; ; at += piece) {
    progress(at);
    const res = await reach('/api/v1/uploads/' + id, {
      method: 'PATCH', body: file.slice(at, at + piece),
      headers: { ...HERE, Authorization: 'Bearer ' + token, 'Upload-Offset': String(at) },
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(explain(res.status, body));
    if (res.status === 201) return body.book_id;
  }
}
