-- Social features are off for limited accounts unless the guardian approves. Run after 007.

alter table account_limits add column social_open boolean not null default false;
grant update (social_open) on account_limits to authenticated;       -- guardian only, by the 007 policy

create table approved_contacts (
  user_id    uuid not null references account_limits on delete cascade,
  contact_id uuid not null references profiles on delete cascade,
  primary key (user_id, contact_id)
);
create table approved_groups (
  user_id  uuid not null references account_limits on delete cascade,
  group_id uuid not null references groups on delete cascade,
  primary key (user_id, group_id)
);

create function private.restricted(who uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.account_limits where user_id = who and not social_open)
$$;
-- may this child be connected to that person?
create function private.approved(child uuid, other uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select child = other or not private.restricted(child)
    or exists (select 1 from public.account_limits where user_id = child and guardian_id = other)
    or exists (select 1 from public.approved_contacts where user_id = child and contact_id = other)
$$;

alter table approved_contacts enable row level security;
alter table approved_groups enable row level security;
revoke all on approved_contacts, approved_groups from anon;
create policy require_mfa on approved_contacts as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy require_mfa on approved_groups as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy read on approved_contacts for select to authenticated using (user_id = auth.uid() or private.is_guardian(user_id));
create policy guardian_add on approved_contacts for insert to authenticated with check (private.is_guardian(user_id));
create policy guardian_remove on approved_contacts for delete to authenticated using (private.is_guardian(user_id));
create policy read on approved_groups for select to authenticated using (user_id = auth.uid() or private.is_guardian(user_id));
-- a guardian can only approve a club they can see into
create policy guardian_add on approved_groups for insert to authenticated
  with check (private.is_guardian(user_id) and private.is_member(group_id));
create policy guardian_remove on approved_groups for delete to authenticated using (private.is_guardian(user_id));

-- ---------- what a limited account can see ----------
create or replace function private.can_see_profile(who uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select who = auth.uid() or (not private.blocked_with(who)
    and (private.approved(auth.uid(), who)
         or exists (select 1 from public.group_members a join public.group_members b using (group_id)
                    where a.user_id = auth.uid() and b.user_id = who))
    and (exists (select 1 from public.privacy_settings where user_id = who and discoverable)
    or exists (select 1 from public.friendships
        where user_a = least(auth.uid(), who) and user_b = greatest(auth.uid(), who))
    or exists (select 1 from public.group_members a join public.group_members b using (group_id)
        where a.user_id = auth.uid() and b.user_id = who)
    or exists (select 1 from public.jam_participants a join public.jam_participants b using (jam_id)
        where a.user_id = auth.uid() and b.user_id = who and a.joined_at is not null and b.joined_at is not null)
    or exists (select 1 from public.account_limits
        where (user_id = who and guardian_id = auth.uid()) or (user_id = auth.uid() and guardian_id = who))
    or exists (select 1 from public.approved_contacts where user_id = auth.uid() and contact_id = who)))
$$;

create policy limited on reviews as restrictive for select to authenticated using (private.approved(auth.uid(), user_id));
create policy limited on bookmarks as restrictive for select to authenticated
  using (private.approved(auth.uid(), user_id) or (scope = 'group' and private.is_member(group_id)));
create policy limited on wishlist_items as restrictive for select to authenticated
  using (private.approved(auth.uid(), user_id) or (scope = 'group' and private.is_member(group_id)));
create policy limited on playlists as restrictive for select to authenticated using (private.approved(auth.uid(), user_id));
create policy limited on groups as restrictive for select to authenticated
  using (not private.restricted(auth.uid()) or private.is_member(id)
         or exists (select 1 from public.approved_groups where user_id = auth.uid() and group_id = id));

create or replace function most_wanted(p_limit int default 50)
returns table (title text, author text, format release_format, people bigint)
language sql stable security definer set search_path = '' as $$
  select min(w.title), min(w.author), w.format, count(distinct w.user_id) as people
    from public.wishlist_items w
   where private.mfa_ok() and not private.restricted(auth.uid())     -- titles are free text from strangers
     and w.scope = 'public' and w.got_at is null and not private.blocked_with(w.user_id)
   group by coalesce(w.work_id::text, lower(w.title) || '|' || lower(coalesce(w.author, ''))), w.format
   order by people desc, min(w.title)
   limit least(greatest(p_limit, 1), 200)
$$;

-- ---------- what a limited account can do (triggers, so server functions obey too) ----------
create function private.guard_friendship() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if not private.approved(new.user_a, new.user_b) or not private.approved(new.user_b, new.user_a) then
    raise exception 'a guardian has to approve this' using errcode = '42501';
  end if;
  return new;
end $$;
create trigger child_guard before insert or update on friendships for each row execute function private.guard_friendship();

create function private.guard_membership() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if private.restricted(new.user_id)
     and not exists (select 1 from public.approved_groups where user_id = new.user_id and group_id = new.group_id) then
    raise exception 'a guardian has to approve this' using errcode = '42501';
  end if;
  return new;
end $$;   -- this also stops limited accounts creating clubs
create trigger child_guard before insert on group_members for each row execute function private.guard_membership();

create or replace function private.guard_jam_join() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if exists (select 1 from public.jam_participants p join public.blocks k
       on (k.blocker = new.user_id and k.blocked = p.user_id) or (k.blocked = new.user_id and k.blocker = p.user_id)
      where p.jam_id = new.jam_id)
     or exists (select 1 from public.jam_participants p where p.jam_id = new.jam_id
          and (not private.approved(new.user_id, p.user_id) or not private.approved(p.user_id, new.user_id))) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  return new;
end $$;

-- nothing a limited account writes is public
create function private.keep_private() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if private.restricted(new.user_id) and new.scope = 'public' then new.scope := 'friends'; end if;
  return new;
end $$;
create trigger child_scope before insert or update on reviews        for each row execute function private.keep_private();
create trigger child_scope before insert or update on bookmarks      for each row execute function private.keep_private();
create trigger child_scope before insert or update on wishlist_items for each row execute function private.keep_private();
create trigger child_scope before insert or update on playlists      for each row execute function private.keep_private();
create function private.keep_hidden() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if private.restricted(new.user_id) then new.discoverable := false; end if;
  return new;
end $$;
create trigger child_hidden before insert or update on privacy_settings for each row execute function private.keep_hidden();

-- applying limits to an existing account drops what was never approved
create function private.apply_limits() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if new.social_open then return new; end if;
  delete from public.friendships f where (f.user_a = new.user_id and not private.approved(new.user_id, f.user_b))
                                      or (f.user_b = new.user_id and not private.approved(new.user_id, f.user_a));
  delete from public.group_members m where m.user_id = new.user_id
     and not exists (select 1 from public.approved_groups g where g.user_id = new.user_id and g.group_id = m.group_id);
  update public.reviews        set scope = 'friends' where user_id = new.user_id and scope = 'public';
  update public.bookmarks      set scope = 'friends' where user_id = new.user_id and scope = 'public';
  update public.wishlist_items set scope = 'friends' where user_id = new.user_id and scope = 'public';
  update public.playlists      set scope = 'friends' where user_id = new.user_id and scope = 'public';
  update public.privacy_settings set discoverable = false where user_id = new.user_id;
  return new;
end $$;
create trigger apply_limits after insert or update of social_open on account_limits
  for each row execute function private.apply_limits();
