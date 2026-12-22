-- The host can end a listen-together session; everyone else just leaves it.
create function end_jam(p_jam uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  update public.jam_sessions set ended_at = now(), playing = false, version = version + 1
   where id = p_jam and host_id = auth.uid() and ended_at is null;
  if not found then raise exception 'not allowed' using errcode = '42501'; end if;
end $$;
revoke execute on function end_jam(uuid) from public, anon;
grant execute on function end_jam(uuid) to authenticated, service_role;
