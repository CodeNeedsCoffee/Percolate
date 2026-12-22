-- Outside services (040): what members can and can't reach.
\set ON_ERROR_STOP on
insert into auth.users (id) values ('00000000-0000-0000-0040-00000000000a');
insert into profiles (id, username, display_name) values ('00000000-0000-0000-0040-00000000000a', 'svc_a', 'A');
insert into member_permissions values ('00000000-0000-0000-0040-00000000000a', true, true, 0);
insert into books (id, owner_id, title) values ('20000000-0000-0000-0040-00000000000a', '00000000-0000-0000-0040-00000000000a', 'Mine');
insert into media_files (id, book_id, kind, storage_key, mime_type, size_bytes, original_key)
  values ('30000000-0000-0000-0040-00000000000a', '20000000-0000-0000-0040-00000000000a', 'ebook', 's/a.cbz', 'application/vnd.comicbook+zip', 1, 's/a.cbr');

create function pg_temp.check(ok boolean, what text) returns void language plpgsql as $$
begin if ok is not true then raise exception 'FAILED: %', what; end if; raise notice 'ok: %', what; end $$;
create function pg_temp.denied(q text, what text) returns void language plpgsql as $$
begin
  begin execute q; exception when insufficient_privilege then raise notice 'ok: %', what; return; end;
  raise exception 'FAILED: %', what;
end $$;
grant execute on all functions in schema pg_temp to authenticated, anon;

set role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0040-00000000000a","aal":"aal1","role":"authenticated"}', false);
do $$ begin
  for i in 1..20 loop perform send_to_kindle('30000000-0000-0000-0040-00000000000a'); end loop;
end $$;
select pg_temp.denied($q$select send_to_kindle('30000000-0000-0000-0040-00000000000a')$q$, 'twenty books a day');
select pg_temp.denied($q$select * from koreader_progress$q$, 'e-reader places are the server''s');
select pg_temp.denied($q$select * from koreader_credentials where key_hash <> '' and username <> '' and exists (select 1 from koreader_progress)$q$, 'and can''t be read through a join');
select pg_temp.check(not exists (select 1 from koreader_credentials), 'e-reader keys are not visible');
select pg_temp.denied($q$update notifications set pushed_at = null$q$, 'members can''t queue pushes again');
reset role;

delete from books where id = '20000000-0000-0000-0040-00000000000a';
select pg_temp.check((select count(*) from private.files_to_delete where storage_key in ('s/a.cbz', 's/a.cbr')) = 2,
  'the converted copy and the upload both go');
delete from private.files_to_delete where storage_key like 's/a.%';

-- the server-down notice asks Supabase to send it
insert into private.project values (true, 'https://example.supabase.co');
insert into notifications (user_id, event, data) values ('00000000-0000-0000-0040-00000000000a', 'server.down', '{}');
select pg_temp.check(exists (select 1 from net.http_request_queue
  where url = 'https://example.supabase.co/functions/v1/server-down'), 'a server-down notice calls the sender');
delete from private.project;
