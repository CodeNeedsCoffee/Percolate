-- Paper books: a member's own copy, with no files. It is a book like any other for shelves,
-- circles and sharing a place, but nobody else can open it.

alter table books add column is_paper boolean not null default false;
create index on books (owner_id) where is_paper;
-- 0 ms and 'paper' marks a day on which pages were read, without claiming a time
alter table listening_sessions add column medium medium;

-- ---------- what paper is kept out of ----------
-- as in 023, but a paper copy is never anyone else's to open, however its library is shared
create or replace function private.own_access(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select private.owns_book(b) or (
    exists (select 1 from public.books k where k.id = b and k.deleted_at is null and not k.is_paper)
    and private.within_limits(b) and coalesce(
    (select false from public.books k where k.id = b and k.visibility <> 'public' and private.blocked_with(k.owner_id)),
    (select r.allow from public.book_rules r where r.book_id = b and r.person_id = auth.uid()),
    (select bool_and(r.allow) from public.book_rules r where r.book_id = b and private.in_access_group(r.group_id)),
    exists (select 1 from public.books k where k.id = b and k.visibility = 'public')
    or exists (select 1 from public.book_grants g where g.book_id = b and g.user_id = auth.uid()
               and (g.expires_at is null or g.expires_at > now()))
    or exists (select 1 from public.library_books lb where lb.book_id = b and private.library_shared_with_me(lb.library_id))
    or exists (select 1 from public.books k join public.libraries l on l.owner_id = k.owner_id and l.all_books
               where k.id = b and private.library_shared_with_me(l.id))))
$$;

-- a session would lend the book to whoever joins it
create function private.no_paper_jam() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if exists (select 1 from public.books where id = new.book_id and is_paper) then
    raise exception 'a paper book cannot be played' using errcode = '42501';
  end if;
  return new;
end $$;
create trigger no_paper before insert or update of book_id on jam_sessions
  for each row execute function private.no_paper_jam();

-- a paper book takes a cover and nothing else, and needs no upload permission for it
create or replace function private.guard_upload() returns trigger
language plpgsql security definer set search_path = '' as $$
declare who uuid; paper boolean;
begin
  select owner_id, is_paper into who, paper from public.books where id = new.book_id;
  if paper then
    if new.kind <> 'cover' then
      raise exception 'a paper book has no files' using errcode = '42501';
    end if;
    return new;
  end if;
  if who is not null and not private.may(who, 'upload') then
    raise exception 'uploading is not enabled for this member' using errcode = '42501';
  end if;
  return new;
end $$;
-- the cover comes from elsewhere, so it is not counted as the member's storage
create or replace function private.storage_used(who uuid) returns bigint
language sql stable security definer set search_path = '' as $$
  select coalesce(sum(f.size_bytes), 0)::bigint
    from public.media_files f join public.books b on b.id = f.book_id where b.owner_id = who and not b.is_paper
$$;
create or replace function private.enforce_storage_limit() returns trigger
language plpgsql security definer set search_path = '' as $$
declare who uuid;
begin
  select owner_id into who from public.books where id = new.book_id and not is_paper;
  if who is null then return new; end if;
  perform pg_advisory_xact_lock(hashtextextended(who::text, 1));
  if private.storage_used(who) > private.storage_limit(who) then
    raise exception 'storage limit reached' using errcode = '53100';
  end if;
  return new;
end $$;

-- A paper copy has no age rating of its own, so it must not hide a title that has real copies.
create or replace function private.limited_from(w uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.account_limits where user_id = auth.uid())
     and exists (select 1 from public.books b where b.work_id = w and not private.within_limits(b.id)
                  and (not b.is_paper
                       or not exists (select 1 from public.books r where r.work_id = w and not r.is_paper)))
$$;

-- a paper book is only read on paper, and only a paper book is: whoever writes the place
create function private.right_medium() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if (new.medium = 'paper') <> (select is_paper from public.books where id = new.book_id) then
    raise exception 'wrong medium for this book' using errcode = '42501';
  end if;
  return new;
end $$;
create trigger right_medium before insert or update of book_id, medium on progress
  for each row execute function private.right_medium();

-- ---------- adding one ----------
create function private.isbn13(p text) returns text
language plpgsql immutable set search_path = '' as $$
declare s text := upper(regexp_replace(coalesce(p, ''), '[^0-9Xx]', '', 'g')); total int := 0;
begin
  if s ~ '^[0-9]{13}$' then return s; end if;
  if s !~ '^[0-9]{9}[0-9X]$' then return null; end if;
  s := '978' || left(s, 9);
  for i in 1..12 loop
    total := total + substr(s, i, 1)::int * case when i % 2 = 0 then 3 else 1 end;
  end loop;
  return s || ((10 - total % 10) % 10)::text;
end $$;

-- Writes the copy. p_from is a book whose details it takes; the caller has checked that p_owner
-- may see both it and p_work.
create function private.make_paper_book(p_id uuid, p_owner uuid, p_title text, p_work uuid, p_from uuid,
                                        p_pages int, p_isbn text) returns void
language plpgsql security definer set search_path = '' as $$
declare k public.books;
begin
  if p_owner is distinct from coalesce(auth.uid(), p_owner) then raise exception 'not allowed' using errcode = '42501'; end if;
  perform pg_advisory_xact_lock(hashtextextended(p_owner::text, 3));
  if (select count(*) from public.books where owner_id = p_owner and is_paper) >= 5000 then
    raise exception 'that is as many paper books as one person can have' using errcode = '53100';
  end if;
  select * into k from public.books where id = p_from;
  insert into public.books (id, owner_id, work_id, title, subtitle, description, language, is_paper, page_count, isbn,
                            audience, spice, min_age)
  values (p_id, p_owner, p_work, p_title, k.subtitle, k.description, k.language, true, p_pages, p_isbn,
          k.audience, k.spice, k.min_age);
  if p_from is null then return; end if;
  insert into public.book_people (book_id, person_id, role, ordinal)
    select p_id, person_id, role, ordinal from public.book_people where book_id = p_from and role = 'author';
  insert into public.book_series (book_id, series_id, sequence)
    select p_id, series_id, sequence from public.book_series where book_id = p_from;
  insert into public.book_tags (book_id, tag) select p_id, tag from public.book_tags where book_id = p_from;
  insert into public.media_files (book_id, kind, storage_key, mime_type, size_bytes, sha256)
    select p_id, 'cover', storage_key, mime_type, size_bytes, sha256 from public.media_files
     where book_id = p_from and kind = 'cover' order by ordinal limit 1;
end $$;

create function private.name_work(p_book uuid, p_openlibrary text) returns void
language sql security definer set search_path = '' as $$
  insert into public.work_external_ids (work_id, source, value)
  select work_id, 'openlibrary', p_openlibrary from public.books
   where id = p_book and owner_id = auth.uid() and p_openlibrary ~ '^OL[0-9]+W$'
  on conflict do nothing
$$;

-- where I already am when I add it, which is not reading done today
create function private.put_on_page(p_book uuid, p_page int, p_percent numeric, p_at timestamptz) returns void
language sql security definer set search_path = '' as $$
  insert into public.progress (user_id, book_id, medium, locator, percent, recorded_at)
  select auth.uid(), id, 'paper', p_page::text,
         round(greatest(0, least(coalesce(p_page * 100.0 / page_count, p_percent), 99.9)), 3), least(p_at, now())
    from public.books where id = p_book and owner_id = auth.uid() and is_paper
     and coalesce(p_page * 100.0 / page_count, p_percent) is not null
  on conflict do nothing
$$;

-- Adds a paper copy of p_book, of a title in one of my circles (p_work), or of something typed in.
-- Runs as the person asking, so it only ever joins a title they can already see, and says nothing
-- about one they can't. The app picks the id: sent twice, it is added once.
create function add_paper_book(
  p_id uuid, p_title text default null, p_authors text[] default null, p_pages int default null,
  p_isbn text default null, p_openlibrary text default null, p_book uuid default null, p_work uuid default null,
  p_page int default null, p_percent numeric default null, p_at timestamptz default now(), p_share boolean default false, p_circle uuid default null
) returns uuid language plpgsql set search_path = '' as $$
declare w uuid := p_work; src uuid := p_book; name text := nullif(btrim(p_title), '');
        code text := private.isbn13(p_isbn);
begin
  if auth.uid() is null or not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  if exists (select 1 from public.books where id = p_id and owner_id = auth.uid() and is_paper) then return p_id; end if;
  if src is not null then
    select work_id into w from public.books where id = src and deleted_at is null;
    if not found then raise exception 'not allowed' using errcode = '42501'; end if;
  elsif w is not null then
    if not exists (select 1 from public.works where id = w) then
      raise exception 'not allowed' using errcode = '42501';
    end if;
  else
    if code is not null then
      select work_id into w from public.books
       where isbn is not null and private.isbn13(isbn) = code and deleted_at is null order by is_paper limit 1;
    end if;
    if w is null and p_openlibrary is not null then
      select work_id into w from public.work_external_ids where source = 'openlibrary' and value = p_openlibrary;
    end if;
  end if;
  if src is null and w is not null then
    select id into src from public.books where work_id = w and deleted_at is null
     order by is_paper, owner_id is distinct from auth.uid(), created_at limit 1;
  end if;
  name := coalesce(name, (select b.title from public.books b where b.id = src),
                   (select x.title from public.works x where x.id = w));
  if name is null or length(name) > 500 or cardinality(p_authors) > 20 then
    raise exception 'a book needs a title' using errcode = '22023';
  end if;
  perform private.make_paper_book(p_id, auth.uid(), name, w, src, p_pages, code);
  if cardinality(p_authors) > 0 then perform public.set_book_credits(p_id, p_authors => p_authors); end if;
  if p_openlibrary is not null then perform private.name_work(p_id, p_openlibrary); end if;
  if p_page > 0 or p_percent > 0 then perform private.put_on_page(p_id, p_page, p_percent, p_at); end if;
  if p_share then
    -- with the people who see my place in this title already; the tables' own rules still apply
    insert into public.progress_shares (user_id, book_id, with_user, with_group)
      select distinct s.user_id, p_id, s.with_user, s.with_group
        from public.progress_shares s join public.books b on b.id = s.book_id
       where s.user_id = auth.uid() and b.work_id = w
         and (s.with_user is null or private.is_friend(s.with_user))
         and (s.with_group is null or private.is_member(s.with_group))
      on conflict do nothing;
    insert into public.progress_friend_shares (user_id, book_id)
      select distinct f.user_id, p_id from public.progress_friend_shares f join public.books b on b.id = f.book_id
       where f.user_id = auth.uid() and b.work_id = w
      on conflict do nothing;
    if p_circle is not null then
      insert into public.progress_shares (user_id, book_id, with_group) values (auth.uid(), p_id, p_circle)
      on conflict do nothing;
    end if;
  end if;
  return p_id;
end $$;

-- Says that my paper copy is the same story as p_like, or with null that it is a story of its own.
create function private.move_paper(p_book uuid, p_work uuid) returns void
language plpgsql security definer set search_path = '' as $$
declare w uuid := p_work;
begin
  if not exists (select 1 from public.books where id = p_book and owner_id = auth.uid() and is_paper) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  if w is null then
    insert into public.works (title) select title from public.books where id = p_book returning id into w;
  end if;
  update public.books set work_id = w where id = p_book;
  -- the triggers copy the new work onto these
  update public.progress set updated_at = updated_at where book_id = p_book;
  update public.bookmarks set note = note where book_id = p_book;
end $$;
create function set_paper_story(p_book uuid, p_like uuid default null) returns void
language plpgsql set search_path = '' as $$
declare w uuid;
begin
  if auth.uid() is null or not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  if p_like is not null then
    select work_id into w from public.books where id = p_like and deleted_at is null;
    if w is null then raise exception 'not allowed' using errcode = '42501'; end if;
  end if;
  perform private.move_paper(p_book, w);
end $$;

-- ---------- reading it ----------
-- p_page is a page of my copy; p_percent is for a copy whose length isn't known. p_id makes a
-- log sent twice count once. Finished only at the end, or when set_finished says so.
create function log_paper(p_book uuid, p_id uuid, p_percent numeric default null, p_page int default null,
                          p_at timestamptz default now(), p_minutes int default null) returns numeric
language plpgsql security definer set search_path = '' as $$
declare k public.books; was public.progress; pct numeric; at_time timestamptz := least(p_at, now()); done boolean;
begin
  if auth.uid() is null or not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  select * into k from public.books where id = p_book and owner_id = auth.uid() and is_paper and deleted_at is null;
  if not found then raise exception 'not allowed' using errcode = '42501'; end if;
  pct := round(case when p_page is not null and k.page_count is not null
                    then greatest(0, least(100, p_page * 100.0 / k.page_count)) else p_percent end, 3);
  if pct is null or pct not between 0 and 100 or p_page < 0 or p_minutes not between 0 and 1440 then
    raise exception 'say a page or a percentage' using errcode = '22023';
  end if;
  select * into was from public.progress
   where user_id = auth.uid() and book_id = p_book and medium = 'paper' for update;
  done := pct >= 100;
  -- the day counts when the place moved on; minutes count whenever they are given
  if pct > coalesce(was.percent, 0) or p_minutes > 0 then
    insert into public.listening_sessions (id, user_id, book_id, started_at, listened_ms, medium)
    values (p_id, auth.uid(), p_book, at_time, coalesce(p_minutes, 0) * 60000, 'paper') on conflict (id) do nothing;
  end if;
  insert into public.progress as p (user_id, book_id, medium, locator, percent, recorded_at, finished_at)
  values (auth.uid(), p_book, 'paper', p_page::text, pct, at_time, case when done then at_time end)
  on conflict (user_id, book_id, medium) do update set
    locator = excluded.locator, percent = excluded.percent, recorded_at = excluded.recorded_at, updated_at = now(),
    -- a page number typed wrong must not leave the book finished
    finished_at = case when done then coalesce(p.finished_at, excluded.finished_at) end
  where p.recorded_at < excluded.recorded_at;
  if found then
    insert into public.progress_history (user_id, book_id, medium, locator, percent, recorded_at)
    values (auth.uid(), p_book, 'paper', p_page::text, pct, at_time);
    -- what an older app kept for the story has been overtaken
    delete from public.manual_progress
     where user_id = auth.uid() and work_id = k.work_id and updated_at <= at_time;
  end if;
  return pct;
end $$;

-- correcting how many pages there are corrects how far a page is
create function private.repage() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  update public.progress set percent = round(least(locator::int * 100.0 / new.page_count, 99.9), 3), updated_at = now()
   where book_id = new.id and medium = 'paper' and finished_at is null and locator ~ '^[0-9]{1,6}$';
  return null;
end $$;
create trigger repage after update of page_count on books for each row
  when (new.is_paper and new.page_count is not null and new.page_count is distinct from old.page_count)
  execute function private.repage();

-- as in 043; paper goes back to where it was, since 100 is only ever its own last page
create or replace function set_finished(p_book uuid, p_finished boolean default true) returns void
language plpgsql security definer set search_path = '' as $$
declare what public.medium;
begin
  if auth.uid() is null or not private.mfa_ok() or not private.can_read_book(p_book) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  if p_finished then
    update public.progress set finished_at = coalesce(finished_at, now()), recorded_at = now(), updated_at = now()
     where user_id = auth.uid() and book_id = p_book;
    if not found then
      select case when k.is_paper then 'paper'
                  when exists (select 1 from public.media_files where book_id = k.id and kind = 'audio') then 'audio'
                  else 'ebook' end::public.medium into what
        from public.books k where k.id = p_book;
      insert into public.progress (user_id, book_id, medium, percent, recorded_at, finished_at)
      values (auth.uid(), p_book, what, 100, now(), now());
    end if;
  else
    -- one that stood at the end goes back to the start, or it would finish itself again
    update public.progress p set finished_at = null, recorded_at = now(), updated_at = now(),
      percent = case when p.medium = 'paper' and p.percent >= 100 then coalesce(
                       (select h.percent from public.progress_history h where h.user_id = p.user_id and h.book_id = p.book_id
                          and h.medium = 'paper' and h.percent < 100 order by h.recorded_at desc limit 1), 0)
                     when p.medium <> 'paper' and p.percent >= 99 then 0 else p.percent end,
      position_ms = case when p.percent >= 99 then 0 else p.position_ms end,
      locator = case when p.medium = 'paper' and p.percent >= 100 then
                       (select h.locator from public.progress_history h where h.user_id = p.user_id and h.book_id = p.book_id
                          and h.medium = 'paper' and h.percent < 100 order by h.recorded_at desc limit 1)
                     when p.medium <> 'paper' and p.percent >= 99 then null else p.locator end
     where p.user_id = auth.uid() and p.book_id = p_book;
    delete from public.manual_progress m using public.books b
     where b.id = p_book and m.work_id = b.work_id and m.user_id = auth.uid() and m.percent >= 100;
  end if;
end $$;

-- ---------- listing them ----------
-- as in 050, with pages to sort by, and without paper: an app from before it would offer a book
-- with nothing to open
create or replace function my_books() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  if not private.mfa_ok() then     -- what require_mfa does for the tables
    return '[]';
  end if;
  return (
    with mine as materialized (
      select k.* from public.books k
       where k.deleted_at is null and not k.is_paper and (k.owner_id = auth.uid() or private.can_read_book(k.id)))
    select coalesce(jsonb_agg(jsonb_build_object(
      'id', k.id, 'work_id', k.work_id, 'owner_id', k.owner_id, 'title', k.title,
      'duration_ms', k.duration_ms, 'page_count', k.page_count, 'page_estimate', k.page_estimate, 'audience', k.audience, 'spice', k.spice, 'created_at', k.created_at,
      'book_people', (select coalesce(jsonb_agg(jsonb_build_object('role', bp.role,
          'people', jsonb_build_object('name', p.name)) order by bp.ordinal), '[]')
        from public.book_people bp join public.people p on p.id = bp.person_id where bp.book_id = k.id),
      'book_series', (select coalesce(jsonb_agg(jsonb_build_object('sequence', bs.sequence,
          'series', jsonb_build_object('name', s.name)) order by s.name), '[]')
        from public.book_series bs join public.series s on s.id = bs.series_id where bs.book_id = k.id),
      'media_files', (select coalesce(jsonb_agg(jsonb_build_object('kind', m.kind, 'mime_type', m.mime_type)
          order by m.kind, m.ordinal), '[]')
        from public.media_files m where m.book_id = k.id),
      'book_tags', (select coalesce(jsonb_agg(jsonb_build_object('tag', t.tag) order by t.tag), '[]')
        from public.book_tags t where t.book_id = k.id)
    ) order by k.title, k.id), '[]')
    from mine k);
end $$;

-- mine only, in the same shape
create function my_paper_books() returns jsonb
language sql stable security definer set search_path = '' as $$
  select coalesce(jsonb_agg(jsonb_build_object(
      'id', k.id, 'work_id', k.work_id, 'owner_id', k.owner_id, 'title', k.title, 'is_paper', true,
      'page_count', k.page_count, 'isbn', k.isbn, 'audience', k.audience, 'spice', k.spice, 'created_at', k.created_at,
      'book_people', (select coalesce(jsonb_agg(jsonb_build_object('role', bp.role,
          'people', jsonb_build_object('name', p.name)) order by bp.ordinal), '[]')
        from public.book_people bp join public.people p on p.id = bp.person_id where bp.book_id = k.id),
      'book_series', (select coalesce(jsonb_agg(jsonb_build_object('sequence', bs.sequence,
          'series', jsonb_build_object('name', s.name)) order by s.name), '[]')
        from public.book_series bs join public.series s on s.id = bs.series_id where bs.book_id = k.id),
      'media_files', '[]'::jsonb,
      'book_tags', (select coalesce(jsonb_agg(jsonb_build_object('tag', t.tag) order by t.tag), '[]')
        from public.book_tags t where t.book_id = k.id)
    ) order by k.title, k.id), '[]')
    from public.books k
   where k.owner_id = auth.uid() and k.is_paper and k.deleted_at is null and private.mfa_ok()
$$;

-- a member's paper is not the server's library
create or replace function admin_books(p_query text default '', p_offset int default 0, p_filter text default '') returns jsonb
language plpgsql stable security definer set search_path = '' as $$
declare needle text := '%' || replace(replace(replace(coalesce(p_query, ''), '\', '\\'), '%', '\%'), '_', '\_') || '%';
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(private.admin_book(x.id) order by x.place), '[]') from (
    select k.id, row_number() over (order by lower(k.title), k.id) as place from public.books k
    where not k.is_paper
      and case p_filter when 'deleted' then k.deleted_at is not null
                        when 'offered' then k.offered_to_admin and k.deleted_at is null
                        when 'unrated' then k.min_age is null and k.deleted_at is null
                        else k.deleted_at is null end
      and (k.title ilike needle
        or exists (select 1 from public.book_people b join public.people p on p.id = b.person_id where b.book_id = k.id and p.name ilike needle)
        or exists (select 1 from public.book_series bs join public.series s on s.id = bs.series_id where bs.book_id = k.id and s.name ilike needle))
    order by lower(k.title), k.id offset greatest(p_offset, 0) limit 50) x);
end $$;

-- ---------- on a shelf someone shares ----------
-- Whoever may see a shelf sees the title, author and cover of the paper on it, and nothing more.
create function private.paper_on(p_playlist uuid) returns table (book_id uuid, work_id uuid, title text, authors text, ordinal int)
language sql stable security definer set search_path = '' as $$
  select b.id, b.work_id, b.title,
         (select string_agg(p.name, ', ' order by bp.ordinal) from public.book_people bp
            join public.people p on p.id = bp.person_id where bp.book_id = b.id and bp.role = 'author'), i.ordinal
    from public.playlist_items i join public.playlists l on l.id = i.playlist_id
    join public.books b on b.id = i.book_id and b.owner_id = l.user_id
   where i.playlist_id = p_playlist and b.is_paper and b.deleted_at is null and private.within_limits(b.id)
$$;
-- runs as the person asking: the shelves' own rules choose which of p_playlists count
create function shelf_paper(p_playlists uuid[])
returns table (playlist_id uuid, book_id uuid, work_id uuid, title text, authors text, ordinal int)
language sql stable set search_path = '' as $$
  select l.id, i.* from public.playlists l cross join lateral private.paper_on(l.id) i
   where l.id = any (p_playlists) and private.mfa_ok()
$$;

-- the same people as finished_books in 054
create function private.sees_read_shelf(p_user uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select p_user = auth.uid() or (
    private.can_see_profile(p_user) and not private.blocked_with(p_user)
    and private.approved(auth.uid(), p_user) and private.approved(p_user, auth.uid())
    and exists (select 1 from public.privacy_settings s where s.user_id = p_user
                 and (s.read_scope = 'public' or (s.read_scope = 'friends' and private.is_friend(p_user)))))
$$;
create function finished_paper(p_user uuid)
returns table (book_id uuid, work_id uuid, title text, authors text, finished_at timestamptz)
language sql stable security definer set search_path = '' as $$
  select b.id, b.work_id, b.title,
         (select string_agg(p.name, ', ' order by bp.ordinal) from public.book_people bp
            join public.people p on p.id = bp.person_id where bp.book_id = b.id and bp.role = 'author'), g.finished_at
    from public.progress g join public.books b on b.id = g.book_id
   where g.user_id = p_user and g.finished_at is not null and b.is_paper and b.owner_id = p_user and b.deleted_at is null
     and private.mfa_ok() and private.sees_read_shelf(p_user) and (p_user = auth.uid() or private.within_limits(b.id))
   order by g.finished_at desc
$$;

create function private.paper_lists(b uuid) returns setof uuid
language sql stable security definer set search_path = '' as $$
  select i.playlist_id from public.playlist_items i join public.books k on k.id = i.book_id
   where i.book_id = b and k.is_paper and k.deleted_at is null and private.within_limits(b)
$$;
create function private.paper_read(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.books k join public.progress g on g.book_id = k.id and g.user_id = k.owner_id
     where k.id = b and k.is_paper and k.deleted_at is null and g.finished_at is not null
       and private.within_limits(b) and private.sees_read_shelf(k.owner_id))
$$;
-- for the file server: may this person see the cover of someone's paper book?
create function paper_shown(p_book uuid) returns boolean
language sql stable set search_path = '' as $$
  select private.mfa_ok() and (private.paper_read(p_book)
    or exists (select 1 from public.playlists l where l.id in (select private.paper_lists(p_book))))
$$;

-- ---------- streaks and stats ----------
create or replace function my_stats(p_year int, p_utc_offset_minutes int default 0) returns jsonb
language sql stable security definer set search_path = '' as $$
  with mine as (
    select (started_at at time zone 'UTC' + make_interval(mins => p_utc_offset_minutes))::date as day, listened_ms, medium
      from public.listening_sessions where user_id = auth.uid() and private.mfa_ok()
  )
  select jsonb_build_object(
    'total_ms', coalesce((select sum(listened_ms) from mine), 0),
    'year_ms', coalesce((select sum(listened_ms) from mine where extract(year from day) = p_year), 0),
    -- days with at least a minute of listening, or pages read on paper, newest first
    'days', coalesce((select jsonb_agg(day order by day desc) from (
               select day from mine group by day having sum(listened_ms) >= 60000 or bool_or(medium = 'paper')
                order by day desc limit 1000) d), '[]'),
    'finished', (select count(distinct coalesce(work_id, book_id)) from public.progress
                  where user_id = auth.uid() and private.mfa_ok()
                    and extract(year from finished_at at time zone 'UTC' + make_interval(mins => p_utc_offset_minutes)) = p_year),
    'goal', (select books from public.reading_goals where user_id = auth.uid() and year = p_year and private.mfa_ok()))
$$;

-- as in 055, with paper days, which have no time to average
create or replace function profile_card(p_user uuid, p_utc_offset_minutes int default 0, p_range text default null)
returns jsonb
language plpgsql stable security definer set search_path = '' as $$
declare
  p public.profiles; shared public.share_scope; counts boolean; span text; since timestamptz;
  shift interval := make_interval(mins => p_utc_offset_minutes);
  today date; stats jsonb;
begin
  if not private.mfa_ok() or not private.can_see_profile(p_user) then return null; end if;
  select * into p from public.profiles where id = p_user;
  if p.id is null then return null; end if;
  select share_stats into shared from public.privacy_settings where user_id = p_user;
  counts := p_user = auth.uid() or (
    not private.blocked_with(p_user)
    and private.approved(auth.uid(), p_user) and private.approved(p_user, auth.uid())
    and (shared = 'public' or (shared = 'friends' and private.is_friend(p_user))));
  span := coalesce(p_range, p.stat_range);
  today := (now() at time zone 'UTC' + shift)::date;
  since := case span
    when 'all' then '-infinity'::timestamptz
    when 'year' then (date_trunc('year', today::timestamp) - shift) at time zone 'UTC'
    else ((today - (span::int - 1))::timestamp - shift) at time zone 'UTC' end;

  if counts then
    with sat as (
      select (started_at at time zone 'UTC' + shift)::date as day, started_at, listened_ms, medium
        from public.listening_sessions where user_id = p_user
    ), days as (
      select day, sum(listened_ms) as ms, bool_or(started_at >= since) as inside
        from sat group by day having sum(listened_ms) >= 60000 or bool_or(medium = 'paper')
    ), runs as (
      select count(*) as length, max(day) as last
        from (select day, day - (row_number() over (order by day))::int as run from days) r group by run
    ), done as (
      select distinct on (coalesce(g.work_id, g.book_id)) g.book_id, private.pages(b) as pages
        from public.progress g join public.books b on b.id = g.book_id
       where g.user_id = p_user and g.finished_at >= since
       order by coalesce(g.work_id, g.book_id), private.pages(b) desc nulls last
    ), moved as (
      -- how far each story got inside the stretch, so a book begun before it counts only in part
      select coalesce(g.work_id, g.book_id) as story,
             max(private.pages(b) * greatest(0,
               case when g.finished_at is not null then 100 else g.percent end
               - coalesce((select h.percent from public.progress_history h
                            where h.user_id = p_user and h.book_id = g.book_id and h.recorded_at < since
                            order by h.recorded_at desc limit 1), 0)) / 100) as pages
        from public.progress g join public.books b on b.id = g.book_id
       where g.user_id = p_user and coalesce(g.finished_at, g.recorded_at) >= since
       group by 1
    ), time_in as (
      select coalesce(sum(listened_ms), 0) as ms from sat where started_at >= since
    )
    select jsonb_build_object(
      'time', (select ms from time_in),
      'pages', coalesce((select round(sum(pages)) from moved), 0),
      'finished', (select count(*) from done),
      'finished_all', (select count(distinct coalesce(work_id, book_id)) from public.progress
                        where user_id = p_user and finished_at is not null),
      'streak', coalesce((select length from runs where last >= today - 1 order by last desc limit 1), 0),
      'best_streak', coalesce((select max(length) from runs), 0),
      'days', (select count(*) from days where inside),
      'per_day', coalesce((select ms from time_in) / nullif((select count(*) from days where inside and ms >= 60000), 0), 0),
      'authors', (select count(distinct bp.person_id) from done join public.book_people bp
                    on bp.book_id = done.book_id and bp.role = 'author'),
      'longest', coalesce((select max(pages) from done), 0))
    into stats;
  end if;

  return jsonb_build_object(
    'username', p.username, 'display_name', p.display_name, 'bio', p.bio,
    'avatar_emoji', p.avatar_emoji, 'avatar_color', p.avatar_color,
    'hidden', to_jsonb(p.profile_hidden), 'joined', p.created_at,
    'picks', to_jsonb(p.stat_picks), 'range', span, 'stats', stats);
end $$;

-- ---------- places kept by apps from before this ----------
-- They keep one percentage for a story. It becomes a paper copy, private as it always was.
create function private.paper_from_manual(p_user uuid, p_work uuid, p_percent numeric, p_at timestamptz) returns void
language plpgsql security definer set search_path = '' as $$
declare mine uuid; src uuid; what text;
begin
  select id into mine from public.books
   where owner_id = p_user and work_id = p_work and is_paper and deleted_at is null order by created_at desc limit 1;
  if mine is null then
    if p_percent <= 0 or (select count(*) from public.books where owner_id = p_user and is_paper) >= 5000 then return; end if;
    -- details only from a copy that is theirs or that they have been reading
    select b.id into src from public.books b
     where b.work_id = p_work and b.deleted_at is null and not b.is_paper
       and (b.owner_id = p_user or exists (select 1 from public.progress g where g.user_id = p_user and g.book_id = b.id))
     order by b.owner_id is distinct from p_user, b.created_at limit 1;
    select title into what from public.works where id = p_work;
    mine := gen_random_uuid();
    perform private.make_paper_book(mine, p_user, what, p_work, src, null, null);
  end if;
  insert into public.progress as p (user_id, book_id, medium, percent, recorded_at, finished_at)
  values (p_user, mine, 'paper', p_percent, p_at, case when p_percent >= 100 then p_at end)
  on conflict (user_id, book_id, medium) do update set
    locator = null, percent = excluded.percent, recorded_at = excluded.recorded_at, updated_at = now(),
    finished_at = case when excluded.finished_at is not null then coalesce(p.finished_at, excluded.finished_at) end
  where p.recorded_at < excluded.recorded_at;
end $$;
create function private.manual_is_paper() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  perform private.paper_from_manual(new.user_id, new.work_id, new.percent, least(new.updated_at, now()));
  return null;
end $$;
create trigger to_paper after insert or update on manual_progress for each row execute function private.manual_is_paper();
select private.paper_from_manual(user_id, work_id, percent, least(updated_at, now())) from public.manual_progress;

revoke execute on function add_paper_book(uuid, text, text[], int, text, text, uuid, uuid, int, numeric, timestamptz, boolean, uuid),
  set_paper_story(uuid, uuid), log_paper(uuid, uuid, numeric, int, timestamptz, int), my_paper_books(),
  shelf_paper(uuid[]), finished_paper(uuid), paper_shown(uuid) from public, anon;
grant execute on function add_paper_book(uuid, text, text[], int, text, text, uuid, uuid, int, numeric, timestamptz, boolean, uuid),
  set_paper_story(uuid, uuid), log_paper(uuid, uuid, numeric, int, timestamptz, int), my_paper_books(),
  shelf_paper(uuid[]), finished_paper(uuid), paper_shown(uuid) to authenticated, service_role;
revoke execute on function private.paper_from_manual(uuid, uuid, numeric, timestamptz) from public, anon, authenticated;
