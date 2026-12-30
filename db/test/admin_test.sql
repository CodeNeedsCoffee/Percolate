-- The admin page's functions (027). Uses its own users.
\set ON_ERROR_STOP on
-- a = admin, b = member with a book, c = another member, d = child
insert into auth.users (id) select ('00000000-0000-0000-0002-00000000000'||x)::uuid from unnest(array['a','b','c','d']) x;
insert into profiles (id, username, display_name)
  select ('00000000-0000-0000-0002-00000000000'||x)::uuid, 'n_'||x||x, 'n'||x from unnest(array['a','b','c','d']) x;
insert into private.staff values ('00000000-0000-0000-0002-00000000000a');
insert into account_limits (user_id, guardian_id, max_age) values
 ('00000000-0000-0000-0002-00000000000d','00000000-0000-0000-0002-00000000000b', 10);
insert into books (id, work_id, owner_id, title, duration_ms)
  values ('20000000-0000-0000-0002-00000000000b', null, '00000000-0000-0000-0002-00000000000b', 'Zebra Tales', 9000);
insert into auth.sessions (user_id) values ('00000000-0000-0000-0002-00000000000c');
insert into auth.identities (user_id, provider, provider_id, identity_data) values
 ('00000000-0000-0000-0002-00000000000c', 'email', 'c-email', '{}'),
 ('00000000-0000-0000-0002-00000000000c', 'google', 'c-google', '{"email": "c@example.com"}');
update auth.users set raw_app_meta_data = '{"provider": "google", "providers": ["email", "google"]}'
  where id = '00000000-0000-0000-0002-00000000000c';

create function pg_temp.uid(who text) returns uuid language sql as $$ select ('00000000-0000-0000-0002-00000000000'||who)::uuid $$;
create function pg_temp.login(who text, level text default 'aal2') returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub','00000000-0000-0000-0002-00000000000'||who,'aal',level,'role','authenticated')::text, false) $$;
create function pg_temp.check(ok boolean, what text) returns void language plpgsql as $$
begin if ok is not true then raise exception 'FAILED: %', what; end if; raise notice 'ok: %', what; end $$;
create function pg_temp.fails(q text, state text, what text) returns void language plpgsql as $$
begin
  begin execute q; exception when others then
    if sqlstate = state then raise notice 'ok: %', what; return; end if;
    raise exception 'FAILED: % (got % %)', what, sqlstate, sqlerrm;
  end;
  raise exception 'FAILED: %', what;
end $$;
grant execute on all functions in schema pg_temp to authenticated, anon;

set role authenticated;
select pg_temp.login('b');
select pg_temp.check(not admin_check(), 'a member is told they are no admin');
select pg_temp.fails('select admin_members()', '42501', 'a member cannot list members');
select pg_temp.fails('select admin_books()', '42501', 'a member cannot list every book');
select pg_temp.fails($q$select admin_unlink_sign_in(pg_temp.uid('c'), 'google')$q$, '42501', 'a member cannot unlink a sign-in');
select pg_temp.fails($q$select admin_set_admin(auth.uid(), true)$q$, '42501', 'a member cannot make themselves admin');
select pg_temp.fails($q$select private.audit('forged')$q$, '42501', 'the audit log cannot be written directly');
select pg_temp.login('a', 'aal1');
select pg_temp.fails('select admin_members()', '42501', 'an admin needs the second factor');

select pg_temp.login('a');
select pg_temp.check(jsonb_array_length(admin_members()) >= 4, 'an admin lists members');
select pg_temp.check(admin_books('zebra') -> 0 ->> 'owner' = 'nb', 'an admin finds a book they cannot read');
select pg_temp.check((select count(*) from books where id = '20000000-0000-0000-0002-00000000000b') = 0, 'listing a book gives no right to read it');
select admin_edit_books(array['20000000-0000-0000-0002-00000000000b']::uuid[],
  '{"min_age": 16, "tags": ["Scary ", "scary"], "warnings": ["horror"], "authors": ["Ann Writer"], "series": "Stripes", "sequence": 2}');
select pg_temp.check(admin_books('stripes') -> 0 @> '{"min_age":16,"tags":["scary"],"authors":["Ann Writer"],"series":"Stripes"}', 'details, tags and series are saved');
select pg_temp.check(admin_why(pg_temp.uid('d'), '20000000-0000-0000-0002-00000000000b') -> 'reasons' ->> 0 like 'It is rated 16%', 'why: above the child''s age');
select pg_temp.check(not (admin_why(pg_temp.uid('c'), '20000000-0000-0000-0002-00000000000b') ->> 'can_read')::boolean, 'why: nothing shares it');
select pg_temp.check(auth.uid() = pg_temp.uid('a'), 'asking why leaves the admin signed in as themselves');
select admin_set_chapters('20000000-0000-0000-0002-00000000000b', '[{"title":"Two","start_ms":4000},{"title":"One","start_ms":0}]');
select pg_temp.check(admin_chapters('20000000-0000-0000-0002-00000000000b') -> 1 ->> 'title' = 'Two', 'chapters are put in order');
select admin_rename('tags', 'scary', 'spooky');
select pg_temp.check(admin_names('tags') @> '[{"name":"spooky"}]', 'a tag is renamed');
select admin_trash_book('20000000-0000-0000-0002-00000000000b');
select pg_temp.check(jsonb_array_length(admin_books('zebra', 0, 'deleted')) = 1, 'a deleted book is listed as deleted');
select admin_trash_book('20000000-0000-0000-0002-00000000000b', true);

select pg_temp.fails($q$select admin_set_admin(pg_temp.uid('d'), true)$q$, '22023', 'a child cannot be an admin');
select pg_temp.fails($q$select admin_set_disabled(auth.uid(), true)$q$, '22023', 'an admin cannot disable themselves');
select admin_set_disabled(pg_temp.uid('c'), true);
select pg_temp.login('c');
select pg_temp.check((select count(*) from profiles) = 0, 'a disabled member sees nothing');
select pg_temp.login('a');
select admin_set_disabled(pg_temp.uid('c'), false);
reset role;
insert into auth.sessions (user_id) values (pg_temp.uid('c'));
set role authenticated;
select pg_temp.check((select m -> 'sign_ins' from jsonb_array_elements(admin_members()) m where m ->> 'id' = pg_temp.uid('c')::text)
  @> '[{"provider":"google","email":"c@example.com"}]', 'an admin sees a linked sign-in');
select pg_temp.check((select jsonb_array_length(m -> 'sign_ins') from jsonb_array_elements(admin_members()) m
  where m ->> 'id' = pg_temp.uid('c')::text) = 1, 'the emailed code is not listed as one');
select pg_temp.fails($q$select admin_unlink_sign_in(pg_temp.uid('c'), 'email')$q$, '22023', 'the emailed code cannot be unlinked');
select pg_temp.fails($q$select admin_unlink_sign_in(pg_temp.uid('c'), 'apple')$q$, 'P0002', 'what is not linked cannot be unlinked');
select admin_unlink_sign_in(pg_temp.uid('c'), 'google');
reset role;
select pg_temp.check((select string_agg(provider, ',') from auth.identities where user_id = pg_temp.uid('c')) = 'email', 'the sign-in is unlinked');
select pg_temp.check((select raw_app_meta_data from auth.users where id = pg_temp.uid('c'))
  = '{"provider": "email", "providers": ["email"]}'::jsonb, 'the account no longer says it uses it');
select pg_temp.check(not exists (select 1 from auth.sessions where user_id = pg_temp.uid('c')), 'unlinking signs them out');
set role authenticated;
reset role;
select pg_temp.check(not exists (select 1 from auth.sessions where user_id = pg_temp.uid('c')), 'disabling signs them out');
set role authenticated;

select admin_save_settings('{"max_streams": 3, "member_defaults": {"can_upload": true, "can_share": false, "invite_limit": 1}}');
select pg_temp.fails($q$select admin_save_settings('{"secret": 1}')$q$, '22023', 'unknown settings are refused');
reset role;
insert into auth.users (id) values (pg_temp.uid('e'));
insert into profiles (id, username, display_name) values (pg_temp.uid('e'), 'n_ee', 'ne');
select pg_temp.check((select can_upload and invite_limit = 1 from member_permissions where user_id = pg_temp.uid('e')), 'new members get the defaults');
update server_settings set value = '{"can_upload": false, "can_share": false, "invite_limit": 0}' where key = 'member_defaults';
update server_settings set value = '15' where key = 'max_streams';
set role authenticated;

select pg_temp.login('b');
insert into reports (reporter_id, subject_type, subject_id, reason) values (auth.uid(), 'book', '20000000-0000-0000-0002-00000000000b', 'test');
select pg_temp.login('a');
select admin_close_report((admin_reports() -> 0 ->> 'id')::uuid, false);
select pg_temp.check(jsonb_array_length(admin_reports()) = 0 or admin_reports() -> 0 ->> 'subject_type' <> 'book', 'a dismissed report leaves the list');
select pg_temp.check(jsonb_array_length(admin_audit()) > 5, 'admin actions are logged');
select admin_test_notice();
select pg_temp.check((select count(*) from notifications where event = 'admin.test') = 1, 'a test notice arrives');
select admin_save_release('Next one', 'audiobook', '2031-01-01', 'Stripes', 'Ann Writer');
select pg_temp.check(admin_releases() @> '[{"series":"Stripes"}]', 'a release can be added by hand');
select admin_deliveries(), admin_invites(), admin_settings();
reset role;
-- duplicates: e and f are copies; g shares one file with them; h has no checksum yet
insert into books (id, title) select ('20000000-0000-0000-0002-0000000000d'||x)::uuid, 'Copy '||x from unnest(array['1','2','3','4']) x;
insert into media_files (book_id, kind, ordinal, storage_key, mime_type, size_bytes, sha256)
select ('20000000-0000-0000-0002-0000000000d'||b)::uuid, 'audio', n, 'd/'||b||'/'||n, 'audio/mp4', 1, sha256(convert_to(s, 'utf8'))
  from (values ('1',0,'one'), ('1',1,'two'), ('2',0,'one'), ('2',1,'two'), ('3',0,'one'), ('3',1,'other')) t(b, n, s);
insert into media_files (book_id, kind, storage_key, mime_type, size_bytes) values
 ('20000000-0000-0000-0002-0000000000d4','audio','d/4/0','audio/mp4',1);
set role authenticated;
select pg_temp.check(jsonb_array_length(admin_duplicates()) = 1
  and admin_duplicates() -> 0 @> '[{"title":"Copy 1"},{"title":"Copy 2"}]'
  and jsonb_array_length(admin_duplicates() -> 0) = 2, 'only books whose files all match are duplicates');
select pg_temp.check(admin_shared_files() @> '[{"files":1,"books":["Copy 1","Copy 3"]},{"files":1,"books":["Copy 2","Copy 3"]}]'
  and not exists (select 1 from jsonb_array_elements(admin_shared_files()) f where f -> 'books' = '["Copy 1","Copy 2"]'),
  'a shared file is reported, not offered for deletion');
reset role;
delete from books where id::text like '20000000-0000-0000-0002-0000000000d_';
set role authenticated;
select admin_set_storage(pg_temp.uid('b'), 1000);
select admin_set_storage(pg_temp.uid('b'), null);
select admin_split_edition('20000000-0000-0000-0002-00000000000b');
select admin_sign_out(pg_temp.uid('b'));
select admin_set_admin(pg_temp.uid('b'), true);
select admin_set_admin(pg_temp.uid('b'), false);
reset role;
delete from private.staff where user_id <> pg_temp.uid('a');
set role authenticated;
select pg_temp.fails($q$select admin_set_admin(auth.uid(), false)$q$, '22023', 'the last admin stays');

-- ---------- moderation and credits (028) ----------
reset role;
insert into groups (id, name, owner_id) values ('30000000-0000-0000-0002-000000000001', 'Circle', pg_temp.uid('b'));
insert into group_members (group_id, user_id, role) values
 ('30000000-0000-0000-0002-000000000001', pg_temp.uid('b'), 'owner'),
 ('30000000-0000-0000-0002-000000000001', pg_temp.uid('c'), 'member') on conflict do nothing;
insert into group_posts (id, group_id, author_id, body) values
 ('30000000-0000-0000-0002-000000000002', '30000000-0000-0000-0002-000000000001', pg_temp.uid('b'), 'hello');
set role authenticated;
select pg_temp.login('c');
select pg_temp.fails($q$select set_group_role('30000000-0000-0000-0002-000000000001', auth.uid(), 'moderator')$q$, '42501', 'a member cannot promote themselves');
select pg_temp.fails($q$select set_book_credits('20000000-0000-0000-0002-00000000000b', '{x}')$q$, '42501', 'only the owner or an admin edits credits');
insert into reports (reporter_id, subject_type, subject_id, reason) values (auth.uid(), 'post', '30000000-0000-0000-0002-000000000002', 'test');
reset role;
create temp table rep as select id from reports where subject_id = '30000000-0000-0000-0002-000000000002';
grant select on rep to authenticated;
set role authenticated;
select pg_temp.fails('select remove_reported(id) from rep', '42501', 'a plain member cannot remove a reported post');
select pg_temp.login('b');
select set_group_role('30000000-0000-0000-0002-000000000001', pg_temp.uid('c'), 'moderator');
select pg_temp.login('c');
select remove_reported(id) from rep;
select pg_temp.check((select count(*) from group_posts where id = '30000000-0000-0000-0002-000000000002') = 0, 'a moderator removes a reported post');
select pg_temp.login('b');
select set_book_credits('20000000-0000-0000-0002-00000000000b', array['New Author'], null, 'Stripes', 3);
select pg_temp.check((select count(*) from book_people b join people p on p.id = b.person_id where p.name = 'New Author') = 1, 'the owner sets the author');
