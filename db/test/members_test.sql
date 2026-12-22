-- Permissions, invites, loans, library rules, pairing and recovery (015 to 017). Uses its own users.
\set ON_ERROR_STOP on
-- k = admin, l = owner, m = host, n = invitee, p = child
insert into auth.users (id) select ('00000000-0000-0000-0001-00000000000'||x)::uuid from unnest(array['a','b','c','d','e']) x;
insert into profiles (id, username, display_name)
  select ('00000000-0000-0000-0001-00000000000'||x)::uuid, 'm_'||x||x, x from unnest(array['a','b','c','d','e']) x;
insert into private.staff values ('00000000-0000-0000-0001-00000000000a');
insert into member_permissions values ('00000000-0000-0000-0001-00000000000b', true, true, 0);
insert into books (id, owner_id, title) values ('20000000-0000-0000-0001-00000000000b','00000000-0000-0000-0001-00000000000b','Owned');
insert into friendships (user_a, user_b, requested_by, accepted_at) values
 ('00000000-0000-0000-0001-00000000000c','00000000-0000-0000-0001-00000000000d','00000000-0000-0000-0001-00000000000c', now());
insert into account_limits (user_id, guardian_id, max_age) values
 ('00000000-0000-0000-0001-00000000000e','00000000-0000-0000-0001-00000000000b', 10);

create function pg_temp.uid(who text) returns uuid language sql as $$ select ('00000000-0000-0000-0001-00000000000'||who)::uuid $$;
create function pg_temp.login(who text, level text default 'aal2') returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub','00000000-0000-0000-0001-00000000000'||who,'aal',level,'role','authenticated')::text, false) $$;
create function pg_temp.check(ok boolean, what text) returns void language plpgsql as $$
begin if ok is not true then raise exception 'FAILED: %', what; end if; raise notice 'ok: %', what; end $$;
create function pg_temp.denied(q text, what text) returns void language plpgsql as $$
begin
  begin execute q; exception when insufficient_privilege then raise notice 'ok: %', what; return; end;
  raise exception 'FAILED: %', what;
end $$;
grant execute on all functions in schema pg_temp to authenticated, anon;

-- ---------- permissions ----------
do $$ begin
  insert into books (id, owner_id, title) values ('20000000-0000-0000-0001-00000000000c',('00000000-0000-0000-0001-00000000000c')::uuid,'Mine');
  insert into media_files (book_id, kind, storage_key, mime_type, size_bytes) values ('20000000-0000-0000-0001-00000000000c','audio','m1','audio/mp4',1);
  raise exception 'FAILED: upload without permission';
exception when insufficient_privilege then raise notice 'ok: uploading needs permission';
end $$;
insert into books (id, owner_id, title) values ('20000000-0000-0000-0001-00000000000c', pg_temp.uid('c'), 'Mine');
set role authenticated;
select pg_temp.login('c');
select pg_temp.denied($q$insert into book_rules (book_id, person_id, allow) values ('20000000-0000-0000-0001-00000000000c',pg_temp.uid('d'), true)$q$, 'sharing needs permission');
select pg_temp.denied($q$select set_member_permissions(auth.uid(), true, true, 5)$q$, 'members cannot grant themselves rights');
select pg_temp.denied($q$select create_invite()$q$, 'no invites by default');
select pg_temp.login('a', 'aal1');
select pg_temp.denied($q$select set_member_permissions(pg_temp.uid('c'), true, true, 9)$q$, 'admin powers need two-factor');

-- ---------- invites ----------
select pg_temp.login('a');
select set_member_permissions(pg_temp.uid('c'), false, false, 1);
select pg_temp.login('c');
select set_config('test.code', create_invite(), false);
select pg_temp.denied($q$select create_invite()$q$, 'the invite limit holds');
select pg_temp.denied($q$select private.redeem_invite(current_setting('test.code'), auth.uid())$q$, 'clients cannot redeem invites');
reset role;
select pg_temp.check(private.redeem_invite(current_setting('test.code'), pg_temp.uid('d')) = pg_temp.uid('c'), 'the server redeems it');
do $$ begin
  perform private.redeem_invite(current_setting('test.code'), pg_temp.uid('d'));
  raise exception 'FAILED: invite used twice';
exception when insufficient_privilege then raise notice 'ok: an invite works once';
end $$;
update invites set used_at = null, used_by = null, expires_at = now() - interval '1 minute' where created_by = pg_temp.uid('c');
do $$ begin
  perform private.redeem_invite(current_setting('test.code'), pg_temp.uid('d'));
  raise exception 'FAILED: expired invite used';
exception when insufficient_privilege then raise notice 'ok: an invite expires';
end $$;

-- ---------- loans ----------
insert into book_rules (book_id, person_id, allow) values ('20000000-0000-0000-0001-00000000000b', pg_temp.uid('c'), true);
insert into blocks values (pg_temp.uid('b'), pg_temp.uid('d'));
set role authenticated;
select pg_temp.login('d');
select pg_temp.check(book_access('20000000-0000-0000-0001-00000000000b') is null, 'no access before the loan');
select pg_temp.login('c');
select set_config('test.loan', start_jam('20000000-0000-0000-0001-00000000000b')::text, false);
select pg_temp.check((select control = 'everyone' from jam_sessions where id = current_setting('test.loan')::uuid), 'everyone controls by default');
select invite_to_jam(current_setting('test.loan')::uuid, pg_temp.uid('d'));
select pg_temp.login('d');
select join_jam(current_setting('test.loan')::uuid);
select pg_temp.check(book_access('20000000-0000-0000-0001-00000000000b') = 'loan', 'joining lends the book, despite the owner''s block');
select pg_temp.denied($q$select start_jam('20000000-0000-0000-0001-00000000000b')$q$, 'a loan cannot be lent on');
reset role;
update books set lendable = false where id = '20000000-0000-0000-0001-00000000000b';
set role authenticated;
select pg_temp.login('d');
select pg_temp.check(book_access('20000000-0000-0000-0001-00000000000b') is null, 'the no-lending switch stops it');
reset role;
update books set lendable = true where id = '20000000-0000-0000-0001-00000000000b';
insert into book_rules (book_id, person_id, allow) values ('20000000-0000-0000-0001-00000000000b', pg_temp.uid('d'), false);
set role authenticated;
select pg_temp.login('d');
select pg_temp.check(book_access('20000000-0000-0000-0001-00000000000b') is null, 'a deny rule stops it');
reset role;
delete from book_rules where person_id = pg_temp.uid('d');
update jam_sessions set ended_at = now() where id = current_setting('test.loan')::uuid;
set role authenticated;
select pg_temp.login('d');
select pg_temp.check(book_access('20000000-0000-0000-0001-00000000000b') is null, 'the loan ends with the session');

-- ---------- highlights, trash, duplicates ----------
select pg_temp.login('c');
insert into highlights (user_id, book_id, locator, quote) values (auth.uid(),'20000000-0000-0000-0001-00000000000b','p1','mine');
select pg_temp.denied($q$select trash_book('20000000-0000-0000-0001-00000000000b')$q$, 'only the owner or admin deletes');
select pg_temp.login('b');
select pg_temp.check((select count(*) from highlights) = 0, 'highlights are private by default');
select trash_book('20000000-0000-0000-0001-00000000000b');
select pg_temp.login('c');
select pg_temp.check(book_access('20000000-0000-0000-0001-00000000000b') is null, 'a deleted book is hidden from others');
select pg_temp.login('b');
select trash_book('20000000-0000-0000-0001-00000000000b', true);
select pg_temp.login('c');
select pg_temp.check(book_access('20000000-0000-0000-0001-00000000000b') = 'own', 'and can be restored');
reset role;
insert into media_files (book_id, kind, storage_key, mime_type, size_bytes, sha256) values
 ('20000000-0000-0000-0001-00000000000b','audio','shared','audio/mp4',1,'\x01'),
 ('20000000-0000-0000-0001-00000000000b','ebook','shared','application/epub+zip',1,'\x02')
 ;
delete from media_files where storage_key = 'shared' and kind = 'ebook';
select pg_temp.check(not exists (select 1 from private.files_to_delete where storage_key = 'shared'), 'a file in use is not deleted');

-- ---------- outage ----------
select private.server_heartbeat();
select pg_temp.check(private.check_heartbeat() = 0, 'no alert while the server is up');
update private.heartbeat set last_seen = now() - interval '6 minutes';
select pg_temp.check(private.check_heartbeat() >= 1, 'admins are told it is down');
select pg_temp.check(private.check_heartbeat() = 0, 'only once per outage');

-- ---------- pairing and recovery ----------
set role authenticated;
select pg_temp.login('c');
select pg_temp.denied($q$select create_pairing(pg_temp.uid('e'))$q$, 'only the guardian pairs a child');
select pg_temp.login('b');
select set_config('test.pair', create_pairing(pg_temp.uid('e')), false);
reset role;
select pg_temp.check(private.redeem_pairing(current_setting('test.pair')) = pg_temp.uid('e'), 'pairing names the child');
do $$ begin
  perform private.redeem_pairing(current_setting('test.pair'));
  raise exception 'FAILED: pairing reused';
exception when insufficient_privilege then raise notice 'ok: a pairing code works once';
end $$;
set role authenticated;
select pg_temp.login('c', 'aal1');
select pg_temp.denied($q$select * from create_recovery_codes()$q$, 'recovery codes need a second factor');
select pg_temp.login('c');
select set_config('test.rec', (select * from create_recovery_codes() limit 1), false);
reset role;
select pg_temp.check(private.use_recovery_code(pg_temp.uid('c'), current_setting('test.rec')), 'a recovery code works');
select pg_temp.check(not private.use_recovery_code(pg_temp.uid('c'), current_setting('test.rec')), 'only once');

-- ---------- admin-only tables ----------
set role authenticated;
select pg_temp.login('c');
select pg_temp.check((select count(*) from jobs) = 0 and (select count(*) from server_settings) = 0, 'members see no jobs or settings');
update server_settings set value = '999';
select pg_temp.login('a');
select pg_temp.check((select value = '15' from server_settings where key = 'max_streams'), 'members cannot change settings');

-- ---------- invite only (018) ----------
reset role;
insert into auth.users (id) values ('00000000-0000-0000-0001-0000000000ff');
set role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0001-0000000000ff","aal":"aal2","role":"authenticated"}', false);
select pg_temp.denied($q$insert into profiles (id, username, display_name) values (auth.uid(), 'sneaky', 'x')$q$, 'nobody makes their own profile');
select pg_temp.check((select count(*) from profiles) = 0 and (select count(*) from works) = 0 and (select count(*) from books) = 0, 'an uninvited account sees nothing');

-- ---------- storage defaults (019) ----------
reset role;
select pg_temp.check(private.storage_limit(pg_temp.uid('a')) > 1099511627776, 'an admin is not capped');
select pg_temp.check(private.storage_limit(pg_temp.uid('c')) = 10737418240, 'a member gets the default');
update server_settings set value = '1000' where key = 'default_storage_bytes';
select pg_temp.check(private.storage_limit(pg_temp.uid('c')) = 1000, 'the admin can change the default');
update server_settings set value = '10737418240' where key = 'default_storage_bytes';
insert into storage_limits values (pg_temp.uid('a'), 5);
select pg_temp.check(private.storage_limit(pg_temp.uid('a')) = 5, 'a set limit applies to admins too');
delete from storage_limits where user_id = pg_temp.uid('a');
