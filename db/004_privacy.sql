-- Privacy rules across the social features. Run after 003.

-- ---------- settings ----------
create table privacy_settings (
  user_id                 uuid primary key references profiles on delete cascade,
  discoverable            boolean not null default false,  -- strangers can find this profile
  accepts_friend_requests boolean not null default true
);
alter table privacy_settings enable row level security;
revoke all on privacy_settings from anon;
create policy require_mfa on privacy_settings as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy own on privacy_settings for all to authenticated
  using (user_id = auth.uid()) with check (user_id = auth.uid());

-- reviews are meant to be read, so they start public; the writer can narrow them
alter table reviews add column scope share_scope not null default 'public' check (scope <> 'group');

create function private.member_of(g uuid, who uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.group_members where group_id = g and user_id = who)
$$;

create function private.can_see_profile(who uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select who = auth.uid() or (not private.blocked_with(who) and (
    exists (select 1 from public.privacy_settings where user_id = who and discoverable)
    or exists (select 1 from public.friendships          -- includes a pending request
        where user_a = least(auth.uid(), who) and user_b = greatest(auth.uid(), who))
    or exists (select 1 from public.group_members a join public.group_members b using (group_id)
        where a.user_id = auth.uid() and b.user_id = who)
    or exists (select 1 from public.jam_participants a join public.jam_participants b using (jam_id)
        where a.user_id = auth.uid() and b.user_id = who and a.joined_at is not null and b.joined_at is not null)))
$$;

drop policy read on profiles;
create policy read on profiles for select to authenticated using (private.can_see_profile(id));

drop policy read on reviews;
create policy read on reviews for select to authenticated using (
  user_id = auth.uid() or (not private.blocked_with(user_id)
    and (scope = 'public' or (scope = 'friends' and private.is_friend(user_id)))));

-- leaving a group also takes your group-only notes and wishes out of its view
drop policy read on bookmarks;
create policy read on bookmarks for select to authenticated using (
  user_id = auth.uid() or (not private.blocked_with(user_id) and (
    scope = 'public'
    or (scope = 'friends' and private.is_friend(user_id))
    or (scope = 'group' and private.is_member(group_id) and private.member_of(group_id, user_id)))));
drop policy read on wishlist_items;
create policy read on wishlist_items for select to authenticated using (
  user_id = auth.uid() or (not private.blocked_with(user_id) and (
    scope = 'public'
    or (scope = 'friends' and private.is_friend(user_id))
    or (scope = 'group' and private.is_member(group_id) and private.member_of(group_id, user_id)))));

-- ---------- ending a friendship or blocking takes access away ----------
create function private.disconnect(a uuid, b uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  delete from public.progress_shares where (user_id = a and with_user = b) or (user_id = b and with_user = a);
  delete from public.tandems t
   where exists (select 1 from public.tandem_members where tandem_id = t.id and user_id = a)
     and exists (select 1 from public.tandem_members where tandem_id = t.id and user_id = b);
  delete from public.jam_participants p using public.jam_sessions j
   where j.id = p.jam_id and ((j.host_id = a and p.user_id = b) or (j.host_id = b and p.user_id = a));
end $$;
create function private.on_unfriend() returns trigger
language plpgsql security definer set search_path = '' as $$
begin perform private.disconnect(old.user_a, old.user_b); return old; end $$;
create trigger disconnect after delete on friendships for each row execute function private.on_unfriend();
create function private.on_block() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  delete from public.friendships
   where user_a = least(new.blocker, new.blocked) and user_b = greatest(new.blocker, new.blocked);
  perform private.disconnect(new.blocker, new.blocked);
  return new;
end $$;
create trigger disconnect after insert on blocks for each row execute function private.on_block();

-- someone else's jam cannot bring two blocked people together
create function private.guard_jam_join() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if exists (select 1 from public.jam_participants p join public.blocks k
       on (k.blocker = new.user_id and k.blocked = p.user_id) or (k.blocked = new.user_id and k.blocker = p.user_id)
      where p.jam_id = new.jam_id) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  return new;
end $$;
create trigger guard before insert or update on jam_participants
  for each row execute function private.guard_jam_join();

create or replace function request_friend(p_other uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if not private.mfa_ok() or p_other = auth.uid() or private.blocked_with(p_other)
     or (exists (select 1 from public.privacy_settings where user_id = p_other and not accepts_friend_requests)
         and not exists (select 1 from public.friendships
              where user_a = least(auth.uid(), p_other) and user_b = greatest(auth.uid(), p_other))) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  insert into public.friendships (user_a, user_b, requested_by)
  values (least(auth.uid(), p_other), greatest(auth.uid(), p_other), auth.uid())
  on conflict (user_a, user_b) do update set accepted_at = coalesce(public.friendships.accepted_at, now())
  where public.friendships.requested_by <> auth.uid();
end $$;

-- ---------- your own data ----------
create policy erase on progress for delete to authenticated using (user_id = auth.uid());
create policy erase on progress_history for delete to authenticated using (user_id = auth.uid());
create policy erase on listening_sessions for delete to authenticated using (user_id = auth.uid());
create policy erase on notifications for delete to authenticated using (user_id = auth.uid());

create function export_my_data() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
declare t record; rows jsonb; result jsonb := '{}';
begin
  if auth.uid() is null or not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  -- every public table with a column naming its owner; new tables are picked up automatically
  for t in select table_name, column_name from information_schema.columns
            where table_schema = 'public' and column_name in
              ('user_id','owner_id','author_id','host_id','requested_by','reporter_id','developer_id','blocker','created_by')
              and table_name <> 'koreader_credentials'
  loop
    execute format('select coalesce(jsonb_agg(to_jsonb(x)), ''[]'') from public.%I x where x.%I = $1',
                   t.table_name, t.column_name) into rows using auth.uid();
    result := jsonb_set(result, array[t.table_name], rows);
  end loop;
  return jsonb_set(result, '{profiles}',
    (select coalesce(jsonb_agg(to_jsonb(p)), '[]') from public.profiles p where p.id = auth.uid()));
end $$;
revoke execute on function export_my_data() from public, anon;
grant execute on function export_my_data() to authenticated;

-- ---------- account deletion ----------
-- stored files must be removed by the server after their rows are gone
create table private.files_to_delete (storage_key text primary key, queued_at timestamptz not null default now());
create function private.queue_file_delete() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  insert into private.files_to_delete (storage_key) values (old.storage_key) on conflict do nothing;
  return old;
end $$;
create trigger queue_delete after delete on media_files for each row execute function private.queue_file_delete();

-- a club outlives its owner: hand it to a moderator, or the longest-standing member
create function private.hand_over_groups() returns trigger
language plpgsql security definer set search_path = '' as $$
declare g uuid; heir uuid;
begin
  for g in select id from public.groups where owner_id = old.id loop
    select user_id into heir from public.group_members where group_id = g and user_id <> old.id
     order by (role = 'moderator') desc, joined_at limit 1;
    if heir is not null then
      update public.groups set owner_id = heir where id = g;
      update public.group_members set role = 'owner' where group_id = g and user_id = heir;
    end if;
  end loop;
  return old;
end $$;
create trigger hand_over before delete on profiles for each row execute function private.hand_over_groups();
