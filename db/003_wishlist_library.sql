-- Wish list and release alerts, notifications, listening stats and lists.
-- Percolate only says what is out and where to get it; it never downloads anything.

create type release_format as enum ('audiobook','ebook','print','comic');

create table work_external_ids (
  work_id uuid not null references works on delete cascade,
  source  text not null check (source in ('openlibrary','googlebooks','isbn13','asin')),
  value   text not null,
  primary key (source, value)
);
create index on work_external_ids (work_id);

create table private.staff (user_id uuid primary key references profiles on delete cascade);

-- filled by the server from whichever data source is chosen
create table releases (
  id            uuid primary key default gen_random_uuid(),
  source        text not null,
  external_id   text not null,
  format        release_format not null,
  title         text not null check (length(title) between 1 and 500),
  work_id       uuid references works on delete set null,
  series_id     uuid references series on delete set null,
  person_id     uuid references people on delete set null,   -- author
  publisher     text,
  release_date  date,                                        -- null until announced
  due_notified  boolean not null default false,
  unique (source, external_id, format)
);
create index on releases (series_id, release_date);
create index on releases (person_id, release_date);

create table follows (
  id        uuid primary key default gen_random_uuid(),
  user_id   uuid not null references profiles on delete cascade,
  series_id uuid references series on delete cascade,
  person_id uuid references people on delete cascade,
  check (num_nonnulls(series_id, person_id) = 1),
  unique nulls not distinct (user_id, series_id, person_id)
);
create index on follows (series_id);
create index on follows (person_id);

create table wishlist_items (
  id         uuid primary key default gen_random_uuid(),
  user_id    uuid not null references profiles on delete cascade,
  title      text not null check (length(title) between 1 and 500),
  author     text,
  format     release_format not null,
  work_id    uuid references works on delete set null,
  release_id uuid references releases on delete set null,
  note       text check (length(note) <= 2000),
  scope      share_scope not null default 'private',
  group_id   uuid references groups on delete cascade,
  got_at     timestamptz,
  created_at timestamptz not null default now(),
  check ((scope = 'group') = (group_id is not null))
);
create index on wishlist_items (user_id);
create index on wishlist_items (group_id) where group_id is not null;

create table notifications (
  id         bigint generated always as identity primary key,
  user_id    uuid not null references profiles on delete cascade,
  event      text not null,
  data       jsonb not null default '{}',
  created_at timestamptz not null default now(),
  read_at    timestamptz
);
create index on notifications (user_id, created_at desc);
create table push_tokens (
  device_id uuid primary key references devices on delete cascade,
  user_id   uuid not null references profiles on delete cascade,
  token     text not null unique
);

-- the client picks the id, so an offline session can be re-sent without double counting
create table listening_sessions (
  id          uuid primary key,
  user_id     uuid not null references profiles on delete cascade,
  book_id     uuid not null references books on delete cascade,
  device_id   uuid references devices on delete set null,
  started_at  timestamptz not null,
  listened_ms bigint not null check (listened_ms between 0 and 86400000)
);
create index on listening_sessions (user_id, started_at);

create table playlists (
  id      uuid primary key default gen_random_uuid(),
  user_id uuid not null references profiles on delete cascade,
  name    text not null,
  scope   share_scope not null default 'private' check (scope <> 'group')
);
create table playlist_items (
  playlist_id uuid not null references playlists on delete cascade,
  book_id     uuid not null references books on delete cascade,
  ordinal     int not null,
  primary key (playlist_id, book_id)
);

-- let friends and groups match shared progress and notes across their own copies
alter table progress  add column work_id uuid references works on delete set null;
alter table bookmarks add column work_id uuid references works on delete set null;
create function private.copy_work_id() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  select work_id into new.work_id from public.books where id = new.book_id;
  return new;
end $$;
create trigger work_id before insert or update on progress  for each row execute function private.copy_work_id();
create trigger work_id before insert or update on bookmarks for each row execute function private.copy_work_id();
create index on progress (work_id);
create index on bookmarks (work_id) where scope <> 'private';

do $$
declare t text;
begin
  for t in select tablename from pg_tables where schemaname = 'public' and not rowsecurity loop
    execute format('alter table public.%I enable row level security', t);
    execute format('revoke all on public.%I from anon', t);
    execute format('create policy require_mfa on public.%I as restrictive for all to authenticated
                    using ((select private.mfa_ok())) with check ((select private.mfa_ok()))', t);
  end loop;
end $$;

create function private.is_staff() returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from private.staff where user_id = auth.uid())
$$;
create policy read on work_external_ids for select to authenticated using (true);
create policy read on releases for select to authenticated using (true);
create policy own on follows for all to authenticated using (user_id = auth.uid()) with check (user_id = auth.uid());
create policy read on wishlist_items for select to authenticated using (
  user_id = auth.uid() or (not private.blocked_with(user_id) and (
    scope = 'public'
    or (scope = 'friends' and private.is_friend(user_id))
    or (scope = 'group' and private.is_member(group_id)))));
create policy write on wishlist_items for insert to authenticated
  with check (user_id = auth.uid() and (group_id is null or private.is_member(group_id)));
create policy edit on wishlist_items for update to authenticated using (user_id = auth.uid())
  with check (user_id = auth.uid() and (group_id is null or private.is_member(group_id)));
create policy remove on wishlist_items for delete to authenticated using (user_id = auth.uid());
create policy read on notifications for select to authenticated using (user_id = auth.uid());
create policy mark on notifications for update to authenticated using (user_id = auth.uid()) with check (user_id = auth.uid());
revoke update on notifications from authenticated;
grant update (read_at) on notifications to authenticated;
create policy own on push_tokens for all to authenticated using (user_id = auth.uid())
  with check (user_id = auth.uid() and exists (select 1 from devices d where d.id = device_id and d.user_id = auth.uid()));
create policy read on listening_sessions for select to authenticated using (user_id = auth.uid());
create policy write on listening_sessions for insert to authenticated with check (user_id = auth.uid() and private.can_read_book(book_id));
create policy edit on listening_sessions for update to authenticated using (user_id = auth.uid())
  with check (user_id = auth.uid() and private.can_read_book(book_id));
create policy read on playlists for select to authenticated using (user_id = auth.uid()
  or (not private.blocked_with(user_id) and (scope = 'public' or (scope = 'friends' and private.is_friend(user_id)))));
create policy own on playlists for all to authenticated using (user_id = auth.uid()) with check (user_id = auth.uid());
create policy read on playlist_items for select to authenticated using (exists (select 1 from playlists p where p.id = playlist_id));
create policy own on playlist_items for all to authenticated
  using (exists (select 1 from playlists p where p.id = playlist_id and p.user_id = auth.uid()))
  with check (exists (select 1 from playlists p where p.id = playlist_id and p.user_id = auth.uid()) and private.can_read_book(book_id));

-- tell followers once, whether they follow the series, the author or both
create function private.notify_release(r public.releases, p_event text) returns void
language sql security definer set search_path = '' as $$
  insert into public.notifications (user_id, event, data)
  select distinct f.user_id, p_event,
         jsonb_build_object('release_id', r.id, 'title', r.title, 'date', r.release_date)
    from public.follows f where f.series_id = r.series_id or f.person_id = r.person_id
$$;
create function private.announce_release() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  perform private.notify_release(new, 'release.announced');
  return new;
end $$;
create trigger announce after insert on releases for each row
  when (new.release_date is null or new.release_date > current_date) execute function private.announce_release();

-- run daily by the server
create function notify_due_releases() returns void
language plpgsql security definer set search_path = '' as $$
declare r public.releases;
begin
  for r in update public.releases set due_notified = true
            where not due_notified and release_date between current_date - 7 and current_date
            returning * loop
    perform private.notify_release(r, 'release.out');
  end loop;
end $$;

-- what people are looking for, counted from public lists only
create function most_wanted(p_limit int default 50)
returns table (title text, author text, format release_format, people bigint)
language sql stable security definer set search_path = '' as $$
  select min(w.title), min(w.author), w.format, count(distinct w.user_id) as people
    from public.wishlist_items w
   where private.mfa_ok() and w.scope = 'public' and w.got_at is null and not private.blocked_with(w.user_id)
   group by coalesce(w.work_id::text, lower(w.title) || '|' || lower(coalesce(w.author, ''))), w.format
   order by people desc, min(w.title)
   limit least(greatest(p_limit, 1), 200)
$$;

revoke execute on all functions in schema public from public, anon;
grant execute on all functions in schema public to authenticated, service_role;
revoke execute on function notify_due_releases() from authenticated;
