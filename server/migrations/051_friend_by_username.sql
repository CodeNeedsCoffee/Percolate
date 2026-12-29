-- Asking someone who can't be searched for, by their exact username. The answer is the same
-- whether or not there is such a person and whether or not they take requests, so it can't be
-- used to look people up. Someone who did get the request can be seen by the asker while it
-- waits, as with any pending request.
create function request_friend_by_username(p_username text) returns void
language plpgsql security definer set search_path = '' as $$
declare who uuid;
begin
  if not private.mfa_ok() then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  -- checked before the name is looked up; keeps anyone from trying names in bulk
  if (select count(*) from public.friendships f
      where f.requested_by = auth.uid() and f.accepted_at is null) >= 20 then
    raise exception 'too many friend requests are still waiting';
  end if;
  select id into who from public.profiles where username = lower(btrim(p_username));
  if who is null or who = auth.uid() then
    return;
  end if;
  begin
    perform public.request_friend(who);
  exception when insufficient_privilege then
    null; -- blocked, not taking requests, or not approved by a guardian
  end;
end $$;
revoke execute on function request_friend_by_username(text) from public, anon;
grant execute on function request_friend_by_username(text) to authenticated, service_role;
