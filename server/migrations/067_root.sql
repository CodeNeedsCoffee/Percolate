-- A root account: an admin that exists only on the admin page. In the apps it can't read or do
-- anything. It sees more than other admins do, such as everyone's wishes, and only it can let an
-- approved plugin see them.

alter table plugins drop constraint plugins_kind_check;
alter table plugins add constraint plugins_kind_check
  check (kind in ('backup', 'notify', 'metadata', 'import', 'browse', 'service'));

alter table private.staff add column root boolean not null default false;

-- True for a root account anywhere but the admin page, which names itself in a header. This keeps the
-- account out of the apps; it is no defence against someone who already has its sign-in.
create function private.out_of_place() returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from private.staff where user_id = auth.uid() and root)
     and coalesce(nullif(current_setting('request.headers', true), '')::jsonb ->> 'x-percolate-page', '') <> 'admin'
$$;

create or replace function private.mfa_ok() returns boolean
language plpgsql stable security definer set search_path = '' as $$
begin
  if not exists (select 1 from public.profiles where id = auth.uid())          -- never invited
     or exists (select 1 from private.disabled where user_id = auth.uid())
     or private.out_of_place() then
    return false;
  end if;
  -- users who enrolled a second factor must have used it in this session
  return coalesce(auth.jwt() ->> 'aal', '') = 'aal2'
      or not exists (select 1 from auth.mfa_factors f
                     where f.user_id = auth.uid() and f.status::text = 'verified');
end $$;

create or replace function private.is_staff() returns boolean
language sql stable security definer set search_path = '' as $$
  select private.strong() and exists (select 1 from private.staff where user_id = auth.uid())
     and not exists (select 1 from private.disabled where user_id = auth.uid())
     and not private.out_of_place()
$$;

create function private.is_root() returns boolean
language sql stable security definer set search_path = '' as $$
  select private.is_staff() and private.mfa_ok()
     and exists (select 1 from private.staff where user_id = auth.uid() and root)
$$;

create function private.must_root() returns void
language plpgsql stable security definer set search_path = '' as $$
begin
  if not private.is_root() then
    raise exception 'only the root account can do that' using errcode = '42501';
  end if;
end $$;

-- the first root is made by any admin, and after that only by a root
create function admin_set_root(p_user uuid, p_root boolean) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  lock table private.staff in exclusive mode;
  if exists (select 1 from private.staff where root) then perform private.must_root(); end if;
  update private.staff set root = p_root where user_id = p_user;
  if not found then raise exception 'make them an admin first' using errcode = '22023'; end if;
  if p_root then
    -- the apps are signed out; the page this was asked from stays
    delete from public.push_tokens where user_id = p_user;
    delete from auth.sessions where user_id = p_user and id::text is distinct from auth.jwt() ->> 'session_id';
  end if;
  perform private.audit(case when p_root then 'root.added' else 'root.removed' end, p_user);
end $$;

-- otherwise another admin could remove the root and take its place
create function private.guard_root() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if old.root and auth.uid() is not null then perform private.must_root(); end if;
  return old;
end $$;
create trigger guard_root before delete on private.staff for each row execute function private.guard_root();

create function admin_roots() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(user_id), '[]') from private.staff where root);
end $$;

-- every wish not yet got, whoever it was shown to
create function admin_wishes() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_root();
  return (select coalesce(jsonb_agg(x order by x.created_at), '[]') from (
    select w.id, p.display_name as person, w.title, w.author, w.format, w.formats, w.year, w.note, w.scope, w.created_at
      from public.wishlist_items w join public.profiles p on p.id = w.user_id
     where w.got_at is null
     order by w.created_at limit 1000) x);
end $$;

do $$
declare f text;
begin
  foreach f in array array['admin_set_root(uuid, boolean)', 'admin_roots()', 'admin_wishes()'] loop
    execute format('revoke execute on function public.%s from public, anon', f);
    execute format('grant execute on function public.%s to authenticated', f);
  end loop;
end $$;
grant execute on function private.out_of_place(), private.is_root(), private.must_root() to authenticated, service_role;
