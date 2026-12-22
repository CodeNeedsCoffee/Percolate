-- A Supabase account alone gets nothing: only the server creates a profile, after an invite.
-- Run after 017.

drop policy insert_own on profiles;

create or replace function private.mfa_ok() returns boolean
language plpgsql stable security definer set search_path = '' as $$
begin
  if not exists (select 1 from public.profiles where id = auth.uid()) then
    return false;                                   -- never invited
  end if;
  -- users who enrolled a second factor must have used it in this session
  return coalesce(auth.jwt() ->> 'aal', '') = 'aal2'
      or not exists (select 1 from auth.mfa_factors f
                     where f.user_id = auth.uid() and f.status::text = 'verified');
end $$;
