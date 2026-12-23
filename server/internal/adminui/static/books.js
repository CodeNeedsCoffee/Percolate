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
  search.onkeydown = e => { if (e.key === 'Enter') find(); };
  filter.onchange = find;

  const chosen = el('p', { className: 'soft', role: 'status' });
  const selected = () => { chosen.textContent = picked.size ? count(picked.size, 'book') + ' selected.' : 'Tick books in the list above first.'; };
  selected();
  const rows = books.map(b => {
    const tick = check('', picked.has(b.id));
    tick.box.ariaLabel = 'Select ' + b.title;
    tick.box.onchange = () => { tick.box.checked ? picked.add(b.id) : picked.delete(b.id); selected(); };
    const extra = bookFilter === 'offered'
      ? button('Accept', async () => { await rpc('accept_offered_book', { p_book: b.id }); toast('It’s yours now'); await render(); })
      : null;
    return el('div', { className: 'row' }, tick.label,
      el('div', { className: 'text' }, el('b', { textContent: b.title }), el('small', { textContent:
        [b.authors.join(', '), b.series && `${b.series} ${b.sequence ?? ''}`.trim(), b.min_age == null ? 'not rated' : b.min_age + '+', b.owner || 'shared catalog'].filter(Boolean).join(', ') })),
      extra, button('Edit', () => editBook(b)));
  });

  const age = el('input', { type: 'number', min: 0, max: 18, ariaLabel: 'Age rating' }), tags = input('Tags, separated by commas'), series = input('Series');
  const bulk = button('Apply to selected', async () => {
    const patch = {};
    if (age.value !== '') patch.min_age = Number(age.value);
    if (tags.value.trim()) patch.tags = names(tags.value);
    if (series.value.trim()) patch.series = series.value.trim();
    if (!picked.size || !Object.keys(patch).length) return toast('Select books and fill in something to change');
    if (!confirm(`Change ${count(picked.size, 'book')}? Tags replace the ones they have.`)) return;
    await rpc('admin_edit_books', { p_books: [...picked], p_patch: patch });
    picked.clear();
    toast('Saved');
    await render();
  });

  return [h1('Books'), note('Every member’s books, by title, rating and owner.'), tools(search, filter, button('Search', find)), list(rows, 'No books match'),
    tools(bookPage > 0 ? button('Previous', () => { bookPage--; render(); }) : null,
      books.length === 50 ? button('Next', () => { bookPage++; render(); }) : null),
    h2('Change several at once'), chosen, tools(field('Age rating', age), field('Tags', tags), field('Series', series), bulk),
    h2('Upload a book'), uploader(), tidyNames(), releaseDates(releases)];
};

async function editBook(b) {
  const [warnings, chapters] = await Promise.all([rest('content_warnings?select=slug,label&order=label'), rpc('admin_chapters', { p_book: b.id })]);
  const f = {
    title: input('Title', b.title), subtitle: input('Subtitle', b.subtitle), authors: input('Authors', b.authors.join(', ')),
    narrators: input('Narrators', b.narrators.join(', ')), series: input('Series', b.series), sequence: input('Number in series', b.sequence),
    tags: input('Tags', b.tags.join(', ')), language: input('Language', b.language), isbn: input('ISBN', b.isbn), asin: input('ASIN', b.asin),
    min_age: input('Age rating', b.min_age, 'number'), spice: input('Spice 0 to 5', b.spice, 'number'),
    audience: select('Audience', AUDIENCES, b.audience || ''),
    description: el('textarea', { value: b.description || '', ariaLabel: 'Description' }),
  };
  const boxes = warnings.map(w => ({ slug: w.slug, ...check(w.label, b.warnings.includes(w.slug)) }));
  const save = button('Save', async () => {
    const patch = {
      title: f.title.value.trim(), subtitle: f.subtitle.value.trim(), description: f.description.value.trim(), language: f.language.value.trim(),
      authors: names(f.authors.value), narrators: names(f.narrators.value), series: f.series.value.trim(), sequence: number(f.sequence.value),
      tags: names(f.tags.value), isbn: f.isbn.value.trim(), asin: f.asin.value.trim(), min_age: number(f.min_age.value),
      spice: number(f.spice.value), audience: f.audience.value, warnings: boxes.filter(x => x.box.checked).map(x => x.slug),
    };
    await rpc('admin_edit_books', { p_books: [b.id], p_patch: patch });
    toast('Saved');
  }, 'main');

  const stamp = ms => new Date(ms).toISOString().slice(11, 19);
  const marks = el('textarea', { value: chapters.map(c => `${stamp(c.start_ms)} ${c.title}`).join('\n'), ariaLabel: 'Chapters' });
  const saveChapters = button('Save chapters', async () => {
    const parsed = marks.value.split('\n').map(l => l.trim()).filter(Boolean).map(line => {
      const m = line.match(/^(\d+):(\d\d):(\d\d)\s+(.+)$/);
      if (!m) throw new Error('Write each chapter as 0:00:00 Title');
      return { start_ms: ((+m[1] * 60 + +m[2]) * 60 + +m[3]) * 1000, title: m[4] };
    });
    await rpc('admin_set_chapters', { p_book: b.id, p_chapters: parsed });
    toast('Saved');
  });

  const other = input('Title of the other edition'), found = el('div');
  const join = button('Find', async () => {
    const books = (await rpc('admin_books', { p_query: other.value.trim() })).filter(x => x.id !== b.id && x.work_id !== b.work_id);
    found.replaceChildren(list(books.slice(0, 8).map(x => row(x.title, x.owner || 'shared catalog', button('Same story', async () => {
      await rpc('admin_join_editions', { p_book: b.id, p_other: x.id });
      toast('Joined');
    }))), 'No other books match'));
  });

  show('book ' + b.id, back('Back to books', () => render()), h1(b.title), note('Owned by ' + (b.owner || 'the shared catalog')),
    Object.entries(f).map(([k, control]) => field(control.ariaLabel, control)),
    h2('Content warnings'), el('div', { className: 'checks' }, boxes.map(x => x.label)), tools(save),
    h2('Chapters'), note('One per line: hours:minutes:seconds, then the title.'), marks, tools(saveChapters),
    h2('Editions'), note('Editions of one story share reviews and progress.'), tools(other, join,
      button('Separate from other editions', async () => { await rpc('admin_split_edition', { p_book: b.id }); toast('Separated'); })), found,
    h2(b.deleted_at ? 'Deleted' : 'Delete'), tools(b.deleted_at
      ? button('Restore', async () => { await rpc('admin_trash_book', { p_book: b.id, p_restore: true }); toast('Restored'); render(); })
      : danger('Delete book', `Delete “${b.title}”? It can be restored for 30 days.`, async () => { await rpc('admin_trash_book', { p_book: b.id }); render(); })));
}

function tidyNames() {
  const kind = select('Kind of name', [['people', 'Authors and narrators'], ['series', 'Series'], ['tags', 'Tags']], 'people');
  const match = input('Filter'), found = el('div');
  const showNames = async () => {
    const all = (await rpc('admin_names', { p_kind: kind.value })).filter(n => n.name.toLowerCase().includes(match.value.trim().toLowerCase()));
    found.replaceChildren(list(all.slice(0, 40).map(n => row(n.name, count(n.books, 'book'), button('Rename', async () => {
      const to = prompt('New name. Using another’s name merges the two.', n.name);
      if (!to) return;
      await rpc('admin_rename', { p_kind: kind.value, p_id: n.id, p_name: to });
      await showNames();
    }))), 'Nothing matches'));
  };
  return [h2('Tidy names'), note('Fix a spelling, or merge two spellings of one name.'), tools(kind, match, button('Show', showNames)), found];
}

function releaseDates(releases) {
  const title = input('Title'), series = input('Series'), author = input('Author'), date = input('Release date', '', 'date');
  const format = select('Format', [['audiobook', 'Audiobook'], ['ebook', 'Ebook'], ['print', 'Print'], ['comic', 'Comic']], 'audiobook');
  const add = button('Add release', after(() => rpc('admin_save_release', { p_title: title.value.trim(), p_format: format.value,
    p_date: date.value || null, p_series: series.value, p_author: author.value })));
  return [h2('Release dates'), list(releases.map(r => row(r.title, [r.format, r.release_date || 'no date yet', r.series, r.author].filter(Boolean).join(', '),
    r.source === 'manual' ? button('Remove', after(() => rpc('admin_delete_release', { p_release: r.id }))) : null)), 'No releases yet'),
  tools(title, format, date, series, author, add)];
}

function uploader() {
  const files = el('input', { type: 'file', multiple: true, accept: '.m4b,.m4a,.mp3,.flac,.epub,.pdf,.cbz,.cbr', ariaLabel: 'Files of one book' });
  const title = input('Title (optional)');
  const status = el('p', { role: 'status' });
  const start = button('Upload as one book', async () => {
    // parts play in name order, so 2 comes before 10
    const chosen = [...files.files].sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
    if (!chosen.length) return;
    try {
      let book = '';
      for (const [i, file] of chosen.entries()) {
        const made = await upload(file, { title: title.value.trim(), book_id: book },
          percent => { status.textContent = `${file.name}: ${percent}% (${i + 1} of ${chosen.length})`; });
        book = book || made;
      }
      status.textContent = 'Added. Members see it once you share your books with them.';
      files.value = title.value = '';
    } catch (err) {
      status.textContent = err.message;
    }
  }, 'main');
  return el('div', {}, note('Choose every file of one book. Keep this page open while it uploads.'), tools(files, title, start), status);
}

// sends one file in pieces and returns the id of the book it ended up in
async function upload(file, about, progress) {
  const { id } = await api('/uploads', { name: file.name, size: file.size, ...about });
  const piece = 8 * 1024 * 1024;
  for (let at = 0; ; at += piece) {
    progress(Math.round(100 * at / file.size));
    const res = await fetch('/api/v1/uploads/' + id, {
      method: 'PATCH', body: file.slice(at, at + piece),
      headers: { Authorization: 'Bearer ' + token, 'Upload-Offset': String(at) },
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(body.error || 'upload failed');
    if (res.status === 201) return body.book_id;
  }
}
