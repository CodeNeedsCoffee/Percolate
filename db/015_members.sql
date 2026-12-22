-- Upload, sharing and invite permissions; two-factor for admin and guardian powers. Run after 014.

-- ---------- two-factor ----------
-- Members may skip it. Admin and guardian powers only work in a session that used a second factor.
create function private.strong() returns boolean
language sql stable as $$ select coalesce(auth.jwt() ->> 'aal', '') = 'aal2' $$;

create or replace function private.is_staff() returns boolean
language sql stable security definer set search_path = '' as $$
  select private.strong() and exists (select 1 from private.staff where user_id = auth.uid())
$$;
create or replace function private.is_guardian(child uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select private.strong()
     and exists (select 1 from public.account_limits where user_id = child and guardian_id = auth.uid())
$$;
create policy guardian_strong on account_limits as restrictive for update to authenticated using (private.strong());

-- ---------- what a member may do ----------
create table member_permissions (       -- no row means none of these
  user_id      uuid primary key references profiles on delete cascade,
  can_upload   boolean not null default false,
  can_share    boolean not null default false,      -- may give others access to their books
  invite_limit int not null default 0 check (invite_limit >= 0)
);
alter table member_permissions enable row level security;
revoke all on member_permissions from anon;
create policy require_mfa on member_permissions as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy read on member_permissions for select to authenticated using (user_id = auth.uid() or private.is_staff());

create function set_member_permissions(p_user uuid, p_upload boolean, p_share boolean, p_invites int) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if not private.is_staff() then raise exception 'not allowed' using errcode = '42501'; end if;
  insert into public.member_permissions values (p_user, p_upload, p_share, p_invites)
  on conflict (user_id) do update set can_upload = p_upload, can_share = p_share, invite_limit = p_invites;
end $$;

create function private.may(who uuid, what text) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from private.staff where user_id = who)
      or exists (select 1 from public.member_permissions m where m.user_id = who
                   and case what when 'upload' then m.can_upload when 'share' then m.can_share end)
$$;

-- enforced by triggers, so the server cannot forget
create function private.guard_upload() returns trigger
language plpgsql security definer set search_path = '' as $$
declare who uuid;
begin
  select owner_id into who from public.books where id = new.book_id;
  if who is not null and not private.may(who, 'upload') then
    raise exception 'uploading is not enabled for this member' using errcode = '42501';
  end if;
  return new;
end $$;
create trigger may_upload before insert on media_files for each row execute function private.guard_upload();

create function private.guard_share() returns trigger
language plpgsql security definer set search_path = '' as $$
declare who uuid;
begin
  if tg_table_name = 'library_access' then
    select owner_id into who from public.libraries where id = new.library_id;
  elsif new.allow then        -- blocking someone needs no permission
    select owner_id into who from public.books where id = new.book_id;
  end if;
  if who is not null and not private.may(who, 'share') then
    raise exception 'sharing is not enabled for this member' using errcode = '42501';
  end if;
  return new;
end $$;
create trigger may_share before insert or update on library_access for each row execute function private.guard_share();
create trigger may_share before insert or update on book_rules     for each row execute function private.guard_share();

-- ---------- invites ----------
create table invites (
  id         uuid primary key default gen_random_uuid(),
  code_hash  bytea not null unique,
  created_by uuid not null references profiles on delete cascade,
  created_at timestamptz not null default now(),
  expires_at timestamptz not null default now() + interval '7 days',
  used_at    timestamptz,
  used_by    uuid references profiles on delete set null,
  revoked_at timestamptz
);
alter table invites enable row level security;
revoke all on invites from anon;
revoke insert, update, delete on invites from authenticated;
create policy require_mfa on invites as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy read on invites for select to authenticated using (created_by = auth.uid() or private.is_staff());

-- returns the code once; only its hash is stored
create function create_invite() returns text
language plpgsql security definer set search_path = '' as $$
declare code text := replace(gen_random_uuid()::text, '-', ''); lim int;
begin
  if auth.uid() is null or not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  if not private.is_staff() then
    perform pg_advisory_xact_lock(hashtextextended(auth.uid()::text, 2));
    select invite_limit into lim from public.member_permissions where user_id = auth.uid();
    -- used and still-open invites count; expired and cancelled ones don't
    if (select count(*) from public.invites where created_by = auth.uid() and revoked_at is null
          and (used_at is not null or expires_at > now())) >= coalesce(lim, 0) then
      raise exception 'no invites left' using errcode = '42501';
    end if;
  end if;
  insert into public.invites (code_hash, created_by) values (sha256(convert_to(code, 'utf8')), auth.uid());
  return code;
end $$;

create function cancel_invite(p_id uuid) returns void
language sql security definer set search_path = '' as $$
  update public.invites set revoked_at = now()
   where id = p_id and used_at is null and private.mfa_ok() and (created_by = auth.uid() or private.is_staff())
$$;

-- server only. Previewing a link calls nothing; only finishing sign-up uses it up.
create function private.redeem_invite(p_code text, p_user uuid) returns uuid
language plpgsql security definer set search_path = '' as $$
declare inviter uuid;
begin
  update public.invites set used_at = now(), used_by = p_user
   where code_hash = sha256(convert_to(p_code, 'utf8'))
     and used_at is null and revoked_at is null and expires_at > now()
  returning created_by into inviter;
  if inviter is null then raise exception 'invalid or expired invite' using errcode = '42501'; end if;
  return inviter;       -- the app offers to add this person as a friend
end $$;
revoke execute on function private.redeem_invite(text, uuid) from public, authenticated;

revoke execute on function set_member_permissions(uuid, boolean, boolean, int), create_invite(), cancel_invite(uuid) from public, anon;
grant execute on function set_member_permissions(uuid, boolean, boolean, int), create_invite(), cancel_invite(uuid) to authenticated;
