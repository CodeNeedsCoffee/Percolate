-- The one notice the home server can't send itself: Supabase sends it, through the
-- server-down Edge Function (supabase/functions).

-- the server records its project's address here at start
create table private.project (
  only_row boolean primary key default true check (only_row),
  url      text not null
);

do $$ begin
  if exists (select 1 from pg_available_extensions where name = 'pg_net') then
    create extension if not exists pg_net;
  end if;
end $$;

-- a failed call must never stop the notice being written
create function private.call_server_down() returns trigger
language plpgsql security definer set search_path = '' as $$
declare target text;
begin
  select url into target from private.project;
  if target like 'https://%' then
    perform net.http_post(url := rtrim(target, '/') || '/functions/v1/server-down', body := '{}'::jsonb);
  end if;
  return null;
exception when others then
  return null;
end $$;
revoke execute on function private.call_server_down() from public, authenticated;

create trigger server_down after insert on public.notifications
  for each row when (new.event = 'server.down') execute function private.call_server_down();
