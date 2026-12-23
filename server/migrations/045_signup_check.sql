-- Lets the sign-in service refuse new accounts that don't bring an invite, so a stranger can't
-- have it email any address. It does nothing until the host turns the hook on (README).
-- Accounts an admin or the server creates, and Apple or Google sign-ins, which send no email,
-- are not affected; an account without an invite still sees nothing.
create function hook_before_user_created(event jsonb) returns jsonb
language plpgsql security definer set search_path = '' as $$
begin
  if coalesce(event -> 'user' -> 'app_metadata' ->> 'provider', 'email') not in ('email', 'phone')
     or exists (select 1 from public.invites
                 where code_hash = sha256(convert_to(event -> 'user' -> 'user_metadata' ->> 'invite', 'utf8'))
                   and used_at is null and revoked_at is null and expires_at > now()) then
    return '{}'::jsonb;
  end if;
  return jsonb_build_object('error', jsonb_build_object('http_code', 403,
    'message', 'You need an invite to make an account here.'));
end $$;
revoke execute on function hook_before_user_created(jsonb) from public, anon, authenticated;
do $$ begin
  if exists (select 1 from pg_roles where rolname = 'supabase_auth_admin') then
    grant usage on schema public to supabase_auth_admin;
    grant execute on function hook_before_user_created(jsonb) to supabase_auth_admin;
  end if;
end $$;
