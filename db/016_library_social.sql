-- Temporary loans, highlights, progress elsewhere, trash, Kindle permission, reports,
-- duplicates and outage checks. Run after 015.

-- ---------- books ----------
alter table books add column lendable boolean not null default true;          -- the "no lending" switch
alter table books add column kindle_allowed boolean not null default false;   -- may others send it to Kindle
alter table books add column deleted_at timestamptz;                          -- hidden, removed after 30 days
alter table books add column offered_to_admin boolean not null default false; -- offered before leaving
grant update (lendable, kindle_allowed, offered_to_admin) on books to authenticated;

-- access in one's own right, without any loan
create function private.own_access(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select private.owns_book(b) or (
    exists (select 1 from public.books k where k.id = b and k.deleted_at is null)
    and private.within_limits(b) and coalesce(
    (select false from public.books k where k.id = b and k.visibility <> 'public' and private.blocked_with(k.owner_id)),
    (select r.allow from public.book_rules r where r.book_id = b and r.person_id = auth.uid()),
    (select bool_and(r.allow) from public.book_rules r where r.book_id = b and private.in_access_group(r.group_id)),
    exists (select 1 from public.books k where k.id = b and k.visibility = 'public')
    or exists (select 1 from public.book_grants g where g.book_id = b and g.user_id = auth.uid()
               and (g.expires_at is null or g.expires_at > now()))
    or exists (select 1 from public.library_books lb where lb.book_id = b and private.library_shared_with_me(lb.library_id))))
$$;

-- May this session lend its book to me? The host had their own access when starting it.
-- A block by the owner deliberately does not stop a loan; a deny rule, the switch and child limits do.
create function private.loan_ok(j uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (
    select 1 from public.jam_sessions s join public.books k on k.id = s.book_id
     where s.id = j and s.ended_at is null and s.anchored_at > now() - interval '12 hours'
       and k.lendable and k.deleted_at is null and private.within_limits(k.id)
       and exists (select 1 from public.jam_participants h where h.jam_id = s.id and h.user_id = s.host_id)
       and not exists (select 1 from public.book_rules r where r.book_id = k.id and not r.allow
             and (r.person_id = auth.uid() or private.in_access_group(r.group_id))))
$$;
create function private.loaned(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.jam_participants p join public.jam_sessions s on s.id = p.jam_id
     where p.user_id = auth.uid() and p.joined_at is not null and s.book_id = b and private.loan_ok(s.id))
$$;
create or replace function private.can_read_book(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select private.own_access(b) or private.loaned(b)
$$;

-- for the file server: a loan may be streamed but never downloaded
create function book_access(p_book uuid) returns text
language sql stable security definer set search_path = '' as $$
  select case when not private.mfa_ok() then null
              when private.own_access(p_book) then 'own'
              when private.loaned(p_book) then 'loan' end
$$;

alter table jam_sessions alter column control set default 'everyone';
create or replace function start_jam(p_book uuid, p_control jam_control default 'everyone') returns uuid
language plpgsql security definer set search_path = '' as $$
declare j uuid;
begin
  if not private.mfa_ok() or not private.own_access(p_book) then     -- a loan cannot be lent on
    raise exception 'not allowed' using errcode = '42501';
  end if;
  insert into public.jam_sessions (host_id, book_id, control) values (auth.uid(), p_book, p_control) returning id into j;
  insert into public.jam_participants values (j, auth.uid(), now());
  return j;
end $$;

create or replace function join_jam(p_jam uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if not private.mfa_ok() or not exists (select 1 from public.jam_sessions
      where id = p_jam and ended_at is null
        and (private.can_read_book(book_id) or private.has_same_audio(book_id) or private.loan_ok(id))) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  update public.jam_participants set joined_at = now() where jam_id = p_jam and user_id = auth.uid();
  if not found then raise exception 'not invited' using errcode = '42501'; end if;
end $$;

-- deleting hides a book for 30 days
drop policy remove on books;
create function trash_book(p_book uuid, p_restore boolean default false) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if not private.mfa_ok() or not (private.owns_book(p_book) or private.is_staff()) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  update public.books set deleted_at = case when p_restore then null else now() end where id = p_book;
end $$;
create function private.purge_books() returns integer
language sql security definer set search_path = '' as $$
  with gone as (delete from public.books where deleted_at < now() - interval '30 days' returning 1)
  select count(*)::int from gone
$$;

create function accept_offered_book(p_book uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if not private.is_staff() then raise exception 'not allowed' using errcode = '42501'; end if;
  update public.books set owner_id = auth.uid(), offered_to_admin = false where id = p_book and offered_to_admin;
end $$;

create function send_to_kindle(p_file uuid) returns uuid
language plpgsql security definer set search_path = '' as $$
declare b uuid; d uuid;
begin
  select book_id into b from public.media_files where id = p_file and kind = 'ebook';
  if b is null or not private.mfa_ok() or not private.own_access(b)
     or not (private.owns_book(b) or exists (select 1 from public.books where id = b and kindle_allowed)) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  insert into public.ebook_deliveries (user_id, file_id) values (auth.uid(), p_file) returning id into d;
  return d;
end $$;

-- ---------- one stored file, several entries ----------
alter table media_files drop constraint media_files_storage_key_key;
create index on media_files (storage_key);
create index on media_files (sha256) where sha256 is not null;
create or replace function private.queue_file_delete() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if not exists (select 1 from public.media_files where storage_key = old.storage_key and id <> old.id) then
    insert into private.files_to_delete (storage_key) values (old.storage_key) on conflict do nothing;
  end if;
  return old;
end $$;
-- the same content stored more than once: the admin picks which copy to keep
create function duplicate_files() returns table (sha256 bytea, storage_keys text[])
language sql stable security definer set search_path = '' as $$
  select m.sha256, array_agg(distinct m.storage_key)
    from public.media_files m where private.is_staff() and m.sha256 is not null
   group by m.sha256 having count(distinct m.storage_key) > 1
$$;

-- ---------- highlights ----------
create table highlights (
  id          uuid primary key default gen_random_uuid(),
  user_id     uuid not null references profiles on delete cascade,
  book_id     uuid not null references books on delete cascade,
  locator     text not null,
  end_locator text,
  quote       text check (length(quote) <= 2000),
  note        text check (length(note) <= 10000),
  scope       share_scope not null default 'private',      -- chosen for each highlight
  group_id    uuid references groups on delete cascade,
  created_at  timestamptz not null default now(),
  check ((scope = 'group') = (group_id is not null))
);
create index on highlights (user_id, book_id);
create index on highlights (book_id) where scope <> 'private';
alter table highlights enable row level security;
revoke all on highlights from anon;
create policy require_mfa on highlights as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy read on highlights for select to authenticated using (
  user_id = auth.uid() or (private.can_read_book(book_id) and not private.blocked_with(user_id) and (
    scope = 'public'
    or (scope = 'friends' and private.is_friend(user_id))
    or (scope = 'group' and private.is_member(group_id)))));
create policy limited on highlights as restrictive for select to authenticated
  using (private.approved(auth.uid(), user_id) or (scope = 'group' and private.is_member(group_id)));
create policy write on highlights for insert to authenticated with check (
  user_id = auth.uid() and private.can_read_book(book_id) and (group_id is null or private.is_member(group_id)));
create policy edit on highlights for update to authenticated using (user_id = auth.uid())
  with check (user_id = auth.uid() and private.can_read_book(book_id) and (group_id is null or private.is_member(group_id)));
create policy remove on highlights for delete to authenticated using (user_id = auth.uid());
create trigger child_scope before insert or update on highlights for each row execute function private.keep_private();

-- ---------- progress elsewhere (paper, another service) ----------
create table manual_progress (
  user_id    uuid not null references profiles on delete cascade,
  work_id    uuid not null references works on delete cascade,
  percent    numeric(6,3) not null check (percent between 0 and 100),
  scope      share_scope not null default 'private',
  group_id   uuid references groups on delete cascade,
  updated_at timestamptz not null default now(),
  primary key (user_id, work_id),
  check ((scope = 'group') = (group_id is not null))
);
alter table manual_progress enable row level security;
revoke all on manual_progress from anon;
create policy require_mfa on manual_progress as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy read on manual_progress for select to authenticated using (
  user_id = auth.uid() or (not private.blocked_with(user_id) and private.approved(auth.uid(), user_id) and (
    scope = 'public'
    or (scope = 'friends' and private.is_friend(user_id))
    or (scope = 'group' and private.is_member(group_id)))));
create policy own on manual_progress for all to authenticated using (user_id = auth.uid())
  with check (user_id = auth.uid() and (group_id is null or private.is_member(group_id)));
create trigger child_scope before insert or update on manual_progress for each row execute function private.keep_private();

-- ---------- preferences ----------
alter table preferences add column notify text[] not null default '{}';      -- all off until chosen
alter table preferences add column stats_scope share_scope not null default 'private' check (stats_scope <> 'group');
alter table preferences add column show_own_highlights boolean not null default true;
alter table preferences add column show_others_highlights boolean not null default true;

-- ---------- circles and reports ----------
create function join_open_group(p_group uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if auth.uid() is null or not private.mfa_ok() or not exists (select 1 from public.groups g
       where g.id = p_group and g.is_public and not private.blocked_with(g.owner_id)) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  insert into public.group_members (group_id, user_id) values (p_group, auth.uid()) on conflict do nothing;
end $$;

-- moderators handle posts in their circle; admins handle everything
create function private.handles_report(kind text, subject uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select private.is_staff() or (kind = 'post' and exists (
    select 1 from public.group_posts p where p.id = subject and private.runs_group(p.group_id)))
$$;
create policy handle on reports for select to authenticated using (private.handles_report(subject_type, subject_id));
create function resolve_report(p_id uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  update public.reports set resolved_at = now()
   where id = p_id and private.mfa_ok() and private.handles_report(subject_type, subject_id);
  if not found then raise exception 'not allowed' using errcode = '42501'; end if;
end $$;

-- ---------- outage check ----------
create table private.heartbeat (
  only_row   boolean primary key default true check (only_row),
  last_seen  timestamptz not null default now(),
  alerted_at timestamptz
);
create function private.server_heartbeat() returns void
language sql security definer set search_path = '' as $$
  insert into private.heartbeat default values
  on conflict (only_row) do update set last_seen = now(), alerted_at = null
$$;
-- one notice per outage, to admins. Sending the push must happen outside the home server.
create function private.check_heartbeat() returns integer
language sql security definer set search_path = '' as $$
  with down as (update private.heartbeat set alerted_at = now()
                 where alerted_at is null and last_seen < now() - interval '5 minutes' returning last_seen),
  told as (insert into public.notifications (user_id, event, data)
           select s.user_id, 'server.down', jsonb_build_object('last_seen', d.last_seen)
             from private.staff s, down d returning 1)
  select count(*)::int from told
$$;
revoke execute on function private.purge_books(), private.server_heartbeat(), private.check_heartbeat() from public, authenticated;

revoke execute on function book_access(uuid), trash_book(uuid, boolean), accept_offered_book(uuid), send_to_kindle(uuid),
  duplicate_files(), join_open_group(uuid), resolve_report(uuid) from public, anon;
grant execute on function book_access(uuid), trash_book(uuid, boolean), accept_offered_book(uuid), send_to_kindle(uuid),
  duplicate_files(), join_open_group(uuid), resolve_report(uuid) to authenticated;

do $$ begin
  if exists (select 1 from pg_available_extensions where name = 'pg_cron')
     and current_database() = current_setting('cron.database_name', true) then
    create extension if not exists pg_cron;
    perform cron.schedule('purge-books', '37 4 * * *', 'select private.purge_books()');
    perform cron.schedule('check-heartbeat', '*/5 * * * *', 'select private.check_heartbeat()');
  end if;
end $$;
