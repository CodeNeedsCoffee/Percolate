-- Row level security and the functions clients call. Run after 001_schema.sql.
-- Tables with RLS on and no policy are reachable only by the server (service_role).

-- ---------- helpers (security definer, so policies don't recurse) ----------
create function private.mfa_ok() returns boolean
language plpgsql stable security definer set search_path = '' as $$
begin
  -- users who enrolled a second factor must have used it in this session
  return coalesce(auth.jwt() ->> 'aal', '') = 'aal2'
      or not exists (select 1 from auth.mfa_factors f
                     where f.user_id = auth.uid() and f.status::text = 'verified');
end $$;

create function private.blocked_with(other uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.blocks
    where (blocker = auth.uid() and blocked = other) or (blocker = other and blocked = auth.uid()))
$$;

create function private.is_friend(other uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.friendships
    where user_a = least(auth.uid(), other) and user_b = greatest(auth.uid(), other)
      and accepted_at is not null)
$$;

create function private.is_member(g uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.group_members where group_id = g and user_id = auth.uid())
$$;

create function private.can_read_book(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.books k where k.id = b
      and (k.visibility = 'public' or k.owner_id = auth.uid()))
    or exists (select 1 from public.book_grants g where g.book_id = b and g.user_id = auth.uid()
      and (g.expires_at is null or g.expires_at > now()))
$$;

create function private.can_see_progress(owner uuid, b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select owner = auth.uid() or (not private.blocked_with(owner) and (
    exists (select 1 from public.progress_shares s where s.user_id = owner and s.book_id = b
      and (s.with_user = auth.uid()
           or (private.is_member(s.with_group) and exists (select 1 from public.group_members m
                 where m.group_id = s.with_group and m.user_id = owner))))
    or exists (select 1 from public.tandem_members me
        join public.tandem_members them using (tandem_id)
        where me.user_id = auth.uid() and me.joined_at is not null
          and them.user_id = owner and them.joined_at is not null and them.book_id = b)))
$$;

-- two people who uploaded byte-identical audio can listen together
create function private.has_same_audio(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (
    select 1 from public.books mine
    where mine.owner_id = auth.uid()
      and exists (select 1 from public.media_files where book_id = b and kind = 'audio' and sha256 is not null)
      and not exists (select 1 from public.media_files t where t.book_id = b and t.kind = 'audio'
        and not exists (select 1 from public.media_files m where m.book_id = mine.id and m.kind = 'audio'
                        and m.ordinal = t.ordinal and m.sha256 = t.sha256)))
$$;

create function private.in_tandem(t uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.tandem_members where tandem_id = t and user_id = auth.uid())
$$;

create function private.in_jam(j uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.jam_participants where jam_id = j and user_id = auth.uid())
      or exists (select 1 from public.jam_sessions where id = j and host_id = auth.uid())
$$;

-- ---------- lock everything, then open what clients need ----------
do $$
declare t text;
begin
  for t in select tablename from pg_tables where schemaname = 'public' loop
    execute format('alter table public.%I enable row level security', t);
    execute format('revoke all on public.%I from anon', t);
    execute format('create policy require_mfa on public.%I as restrictive for all to authenticated
                    using ((select private.mfa_ok())) with check ((select private.mfa_ok()))', t);
  end loop;
end $$;

create policy read   on profiles for select to authenticated using (not private.blocked_with(id));
create policy insert_own on profiles for insert to authenticated with check (id = auth.uid());
create policy update_own on profiles for update to authenticated using (id = auth.uid()) with check (id = auth.uid());

-- requests and acceptance go through functions, so nobody can accept for someone else
create policy read   on friendships for select to authenticated using (auth.uid() in (user_a, user_b));
create policy remove on friendships for delete to authenticated using (auth.uid() in (user_a, user_b));
create policy own    on blocks  for all to authenticated using (blocker = auth.uid()) with check (blocker = auth.uid());
create policy own    on devices for all to authenticated using (user_id = auth.uid()) with check (user_id = auth.uid());

create policy read on works       for select to authenticated using (true);
create policy read on people      for select to authenticated using (true);
create policy read on series      for select to authenticated using (true);
create policy read on books       for select to authenticated using (owner_id = auth.uid() or private.can_read_book(id));
create policy edit on books       for update to authenticated using (owner_id = auth.uid())
                                  with check (owner_id = auth.uid() and visibility = 'private');
revoke update on books from authenticated;
grant update (title, subtitle, description, language) on books to authenticated;
create policy remove on books     for delete to authenticated using (owner_id = auth.uid());
create policy read on book_grants for select to authenticated using (user_id = auth.uid());
create policy read on book_people for select to authenticated using (private.can_read_book(book_id));
create policy read on book_series for select to authenticated using (private.can_read_book(book_id));
create policy read on media_files for select to authenticated using (private.can_read_book(book_id));
create policy read on chapters    for select to authenticated using (private.can_read_book(book_id));
create policy read on sync_anchors for select to authenticated using (private.can_read_book(book_id));

-- written only through save_progress()
create policy read on progress         for select to authenticated using (private.can_see_progress(user_id, book_id));
create policy read on progress_history for select to authenticated using (user_id = auth.uid());

create policy read on bookmarks for select to authenticated using (
  user_id = auth.uid() or (not private.blocked_with(user_id) and (
    scope = 'public'
    or (scope = 'friends' and private.is_friend(user_id))
    or (scope = 'group' and private.is_member(group_id)))));
create policy write on bookmarks for insert to authenticated with check (
  user_id = auth.uid() and private.can_read_book(book_id) and (group_id is null or private.is_member(group_id)));
create policy edit on bookmarks for update to authenticated using (user_id = auth.uid())
  with check (user_id = auth.uid() and private.can_read_book(book_id) and (group_id is null or private.is_member(group_id)));
create policy remove on bookmarks for delete to authenticated using (user_id = auth.uid());

create policy read on groups for select to authenticated using (is_public or owner_id = auth.uid() or private.is_member(id));
create policy make on groups for insert to authenticated with check (owner_id = auth.uid());
create policy edit on groups for update to authenticated using (owner_id = auth.uid()) with check (owner_id = auth.uid());
create policy remove on groups for delete to authenticated using (owner_id = auth.uid());
create policy read on group_members for select to authenticated using (private.is_member(group_id));
create policy leave on group_members for delete to authenticated using (user_id = auth.uid() and role <> 'owner');
create policy owner_all on group_invites for all to authenticated
  using (exists (select 1 from groups g where g.id = group_id and g.owner_id = auth.uid()))
  with check (exists (select 1 from groups g where g.id = group_id and g.owner_id = auth.uid()));
create policy read on group_books for select to authenticated using (private.is_member(group_id));
create policy owner_add on group_books for insert to authenticated
  with check (exists (select 1 from groups g where g.id = group_id and g.owner_id = auth.uid()));
create policy owner_remove on group_books for delete to authenticated
  using (exists (select 1 from groups g where g.id = group_id and g.owner_id = auth.uid()));
create policy kick on group_members for delete to authenticated using (role <> 'owner'
  and exists (select 1 from groups g where g.id = group_id and g.owner_id = auth.uid()));
create policy read on group_posts for select to authenticated using (private.is_member(group_id) and not private.blocked_with(author_id));
create policy write on group_posts for insert to authenticated with check (author_id = auth.uid() and private.is_member(group_id));
create policy remove on group_posts for delete to authenticated using (author_id = auth.uid());

create policy own on progress_shares for all to authenticated using (user_id = auth.uid())
  with check (user_id = auth.uid()
    and (with_user is null or private.is_friend(with_user))
    and (with_group is null or private.is_member(with_group)));

create policy read on tandems for select to authenticated using (private.in_tandem(id));
create policy read on tandem_members for select to authenticated using (private.in_tandem(tandem_id));
create policy leave on tandem_members for delete to authenticated using (user_id = auth.uid());

create policy read on jam_sessions for select to authenticated using (private.in_jam(id));
create policy read on jam_participants for select to authenticated using (private.in_jam(jam_id));
create policy leave on jam_participants for delete to authenticated using (user_id = auth.uid());

create policy read on reviews for select to authenticated using (not private.blocked_with(user_id));
create policy own_insert on reviews for insert to authenticated with check (user_id = auth.uid());
create policy own_update on reviews for update to authenticated using (user_id = auth.uid()) with check (user_id = auth.uid());
create policy own_delete on reviews for delete to authenticated using (user_id = auth.uid());
create policy file on reports for insert to authenticated with check (reporter_id = auth.uid() and resolved_at is null);

create policy read on plugins for select to authenticated using (approved_at is not null or developer_id = auth.uid());
-- installs are created by the OAuth consent step on the server
create policy read on plugin_installs for select to authenticated using (user_id = auth.uid());
create policy remove on plugin_installs for delete to authenticated using (user_id = auth.uid());

create policy own on kindle_targets for all to authenticated using (user_id = auth.uid()) with check (user_id = auth.uid());
create policy read on ebook_deliveries for select to authenticated using (user_id = auth.uid());

-- ---------- triggers ----------
create function private.add_group_owner() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  insert into public.group_members (group_id, user_id, role) values (new.id, new.owner_id, 'owner');
  return new;
end $$;
create trigger add_owner after insert on groups for each row execute function private.add_group_owner();

-- ---------- client functions ----------
-- Newest device timestamp wins; a stale offline device cannot rewind a newer position.
create function save_progress(
  p_book uuid, p_medium medium, p_percent numeric, p_recorded_at timestamptz,
  p_position_ms bigint default null, p_locator text default null, p_device uuid default null
) returns boolean language plpgsql security definer set search_path = '' as $$
declare at_time timestamptz := least(p_recorded_at, now());   -- ignore fast device clocks
begin
  if auth.uid() is null or not private.mfa_ok() or not private.can_read_book(p_book) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  if p_device is not null and not exists
     (select 1 from public.devices where id = p_device and user_id = auth.uid()) then
    raise exception 'unknown device' using errcode = '42501';
  end if;
  insert into public.progress as p
    (user_id, book_id, medium, position_ms, locator, percent, device_id, recorded_at, finished_at)
  values (auth.uid(), p_book, p_medium, p_position_ms, p_locator, p_percent, p_device, at_time,
          case when exists (select 1 from public.books k where k.id = p_book and p_medium = 'audio'
                     and k.duration_ms - p_position_ms <= 300000 and p_percent > 90)   -- under 5 minutes left
                   or p_percent >= 99 then at_time end)
  on conflict (user_id, book_id, medium) do update set
    position_ms = excluded.position_ms, locator = excluded.locator, percent = excluded.percent,
    device_id = excluded.device_id, recorded_at = excluded.recorded_at, updated_at = now(),
    finished_at = coalesce(p.finished_at, excluded.finished_at)
  where p.recorded_at < excluded.recorded_at;
  if not found then return false; end if;
  -- keep at most one history row per minute
  if not exists (select 1 from public.progress_history h where h.user_id = auth.uid() and h.book_id = p_book
                 and h.medium = p_medium and h.recorded_at > at_time - interval '1 minute') then
    insert into public.progress_history (user_id, book_id, medium, position_ms, locator, percent, device_id, recorded_at)
    values (auth.uid(), p_book, p_medium, p_position_ms, p_locator, p_percent, p_device, at_time);
  end if;
  return true;
end $$;

create function request_friend(p_other uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if not private.mfa_ok() or p_other = auth.uid() or private.blocked_with(p_other) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  insert into public.friendships (user_a, user_b, requested_by)
  values (least(auth.uid(), p_other), greatest(auth.uid(), p_other), auth.uid())
  on conflict (user_a, user_b) do update set accepted_at = coalesce(public.friendships.accepted_at, now())
  where public.friendships.requested_by <> auth.uid();   -- answering their request accepts it
end $$;

create function join_group(p_code text) returns uuid
language plpgsql security definer set search_path = '' as $$
declare g uuid;
begin
  if auth.uid() is null or not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  update public.group_invites set uses_left = uses_left - 1
   where code = p_code and uses_left > 0 and expires_at > now() returning group_id into g;
  if g is null then raise exception 'invalid or expired invite'; end if;
  insert into public.group_members (group_id, user_id) values (g, auth.uid()) on conflict do nothing;
  return g;
end $$;

-- tandem: invite a friend, then they accept with their own edition
create function start_tandem(p_book uuid, p_friend uuid) returns uuid
language plpgsql security definer set search_path = '' as $$
declare w uuid; t uuid;
begin
  select work_id into w from public.books where id = p_book;
  if not private.mfa_ok() or w is null or not private.can_read_book(p_book)
     or not private.is_friend(p_friend) or private.blocked_with(p_friend) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  insert into public.tandems (work_id, created_by) values (w, auth.uid()) returning id into t;
  insert into public.tandem_members values (t, auth.uid(), p_book, now()), (t, p_friend, null, null);
  return t;
end $$;

create function accept_tandem(p_tandem uuid, p_book uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if not private.mfa_ok() or not private.can_read_book(p_book) or not exists
     (select 1 from public.books b join public.tandems t on t.work_id = b.work_id
      where b.id = p_book and t.id = p_tandem) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  update public.tandem_members set book_id = p_book, joined_at = now()
   where tandem_id = p_tandem and user_id = auth.uid();
  if not found then raise exception 'not invited' using errcode = '42501'; end if;
end $$;

-- jam: everyone needs their own access to the book
create function start_jam(p_book uuid, p_control jam_control default 'host') returns uuid
language plpgsql security definer set search_path = '' as $$
declare j uuid;
begin
  if not private.mfa_ok() or not private.can_read_book(p_book) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  insert into public.jam_sessions (host_id, book_id, control) values (auth.uid(), p_book, p_control) returning id into j;
  insert into public.jam_participants values (j, auth.uid(), now());
  return j;
end $$;

create function invite_to_jam(p_jam uuid, p_friend uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if not private.mfa_ok() or not private.is_friend(p_friend) or private.blocked_with(p_friend)
     or not exists (select 1 from public.jam_sessions where id = p_jam and host_id = auth.uid() and ended_at is null) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  insert into public.jam_participants values (p_jam, p_friend, null) on conflict do nothing;
end $$;

create function join_jam(p_jam uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if not private.mfa_ok() or not exists (select 1 from public.jam_sessions
      where id = p_jam and ended_at is null
        and (private.can_read_book(book_id) or private.has_same_audio(book_id))) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  update public.jam_participants set joined_at = now() where jam_id = p_jam and user_id = auth.uid();
  if not found then raise exception 'not invited' using errcode = '42501'; end if;
end $$;

-- p_version is the version the caller last saw, so two controllers cannot overwrite each other
create function control_jam(p_jam uuid, p_version bigint, p_playing boolean, p_position_ms bigint, p_rate numeric default 1.0)
returns bigint language plpgsql security definer set search_path = '' as $$
declare v bigint;
begin
  if not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  update public.jam_sessions s set playing = p_playing, position_ms = greatest(p_position_ms, 0),
         rate = p_rate, version = s.version + 1,
         -- start slightly in the future so every device can begin at the same instant
         anchored_at = clock_timestamp() + case when p_playing then interval '1.5 seconds' else interval '0' end
   where s.id = p_jam and s.version = p_version and s.ended_at is null
     and (s.host_id = auth.uid() or (s.control = 'everyone' and exists (select 1 from public.jam_participants p
           where p.jam_id = s.id and p.user_id = auth.uid() and p.joined_at is not null)))
  returning s.version into v;
  return v;   -- null: stale version or not allowed; re-read and retry
end $$;

-- clients estimate their clock offset from this
create function server_time() returns timestamptz language sql volatile as $$ select clock_timestamp() $$;

revoke execute on all functions in schema public from public, anon;
grant execute on all functions in schema public to authenticated, service_role;
grant usage on schema private to authenticated, service_role;
