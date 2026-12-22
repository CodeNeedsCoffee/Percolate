-- Child device pairing, recovery codes, reading goals, server jobs and settings, book identifiers.
-- Run after 016.

-- ---------- child device pairing (no email, no password) ----------
create table pairings (
  id         uuid primary key default gen_random_uuid(),
  child_id   uuid not null references account_limits on delete cascade,
  code_hash  bytea not null unique,
  expires_at timestamptz not null default now() + interval '10 minutes',
  used_at    timestamptz
);
alter table pairings enable row level security;
revoke all on pairings from anon;
revoke insert, update, delete on pairings from authenticated;
create policy require_mfa on pairings as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy read on pairings for select to authenticated using (private.is_guardian(child_id));

create function create_pairing(p_child uuid) returns text
language plpgsql security definer set search_path = '' as $$
declare code text := replace(gen_random_uuid()::text, '-', '');
begin
  if not private.mfa_ok() or not private.is_guardian(p_child) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  delete from public.pairings where child_id = p_child and used_at is null;   -- one live code at a time
  insert into public.pairings (child_id, code_hash) values (p_child, sha256(convert_to(code, 'utf8')));
  return code;
end $$;

create function private.redeem_pairing(p_code text) returns uuid
language plpgsql security definer set search_path = '' as $$
declare child uuid;
begin
  update public.pairings set used_at = now()
   where code_hash = sha256(convert_to(p_code, 'utf8')) and used_at is null and expires_at > now()
  returning child_id into child;
  if child is null then raise exception 'invalid or expired code' using errcode = '42501'; end if;
  return child;           -- the server then signs this device in as the child
end $$;

-- ---------- recovery codes ----------
create table private.recovery_codes (
  user_id   uuid not null references profiles on delete cascade,
  code_hash bytea not null,
  used_at   timestamptz,
  primary key (user_id, code_hash)
);

-- needs a session that used the second factor, so a stolen one-factor session can't mint codes
create function create_recovery_codes() returns setof text
language plpgsql security definer set search_path = '' as $$
declare code text;
begin
  if auth.uid() is null or not private.strong() then raise exception 'not allowed' using errcode = '42501'; end if;
  delete from private.recovery_codes where user_id = auth.uid();
  for i in 1..10 loop
    code := substr(replace(gen_random_uuid()::text, '-', ''), 1, 12);
    insert into private.recovery_codes values (auth.uid(), sha256(convert_to(code, 'utf8')));
    return next code;
  end loop;
end $$;

-- server only, behind a rate limit; on success the server removes the lost factor
create function private.use_recovery_code(p_user uuid, p_code text) returns boolean
language plpgsql security definer set search_path = '' as $$
begin
  update private.recovery_codes set used_at = now()
   where user_id = p_user and code_hash = sha256(convert_to(p_code, 'utf8')) and used_at is null;
  return found;
end $$;

-- ---------- reading goals ----------
create table reading_goals (
  user_id uuid not null references profiles on delete cascade,
  year    int not null check (year between 2000 and 2200),
  books   int not null check (books between 1 and 1000),
  primary key (user_id, year)
);
alter table reading_goals enable row level security;
revoke all on reading_goals from anon;
create policy require_mfa on reading_goals as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy own on reading_goals for all to authenticated using (user_id = auth.uid()) with check (user_id = auth.uid());

-- ---------- jobs and settings (written by the server) ----------
create table jobs (
  id          uuid primary key default gen_random_uuid(),
  kind        text not null check (kind in ('import','convert','scan','backup','metadata')),
  status      text not null default 'queued' check (status in ('queued','running','done','failed')),
  detail      jsonb not null default '{}',
  error       text,
  created_by  uuid references profiles on delete set null,
  created_at  timestamptz not null default now(),
  finished_at timestamptz
);
create index on jobs (status, created_at);
create table server_settings (
  key   text primary key,
  value jsonb not null
);
insert into server_settings values ('max_streams', '15'), ('default_storage_bytes', '10737418240');
do $$
declare t text;
begin
  foreach t in array array['jobs','server_settings'] loop
    execute format('alter table public.%I enable row level security', t);
    execute format('revoke all on public.%I from anon', t);
    execute format('create policy require_mfa on public.%I as restrictive for all to authenticated
                    using ((select private.mfa_ok())) with check ((select private.mfa_ok()))', t);
  end loop;
end $$;
revoke insert, update, delete on jobs from authenticated;
create policy admin_read on jobs for select to authenticated using (private.is_staff());
create policy admin on server_settings for all to authenticated using (private.is_staff()) with check (private.is_staff());

-- ---------- identifiers, used to join editions into one story ----------
alter table books add column isbn text check (isbn ~ '^[0-9]{9}[0-9Xx]$|^[0-9]{13}$');
alter table books add column asin text check (length(asin) = 10);
create index on books (isbn) where isbn is not null;
create index on books (asin) where asin is not null;

-- admins may edit any book's details, as its uploader can
create policy admin_edit on books for update to authenticated using (private.is_staff()) with check (private.is_staff());

revoke execute on function private.redeem_pairing(text), private.use_recovery_code(uuid, text) from public, authenticated;
revoke execute on function create_pairing(uuid), create_recovery_codes() from public, anon;
grant execute on function create_pairing(uuid), create_recovery_codes() to authenticated;
