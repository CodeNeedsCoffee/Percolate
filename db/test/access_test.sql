-- Fails loudly if an access rule is wrong.
\set ON_ERROR_STOP on
insert into auth.users (id) values
 ('00000000-0000-0000-0000-00000000000a'), ('00000000-0000-0000-0000-00000000000b'), ('00000000-0000-0000-0000-00000000000c');
insert into profiles (id, username, display_name) values
 ('00000000-0000-0000-0000-00000000000a','alice','Alice'),
 ('00000000-0000-0000-0000-00000000000b','bob','Bob'),
 ('00000000-0000-0000-0000-00000000000c','carol','Carol');
-- everyone may upload and share unless a test says otherwise (015)
insert into member_permissions select id, true, true, 0 from profiles;
insert into works values ('10000000-0000-0000-0000-000000000001','Dune');
insert into books (id, work_id, owner_id, title) values
 ('20000000-0000-0000-0000-00000000000a','10000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-00000000000a','Dune (A)'),
 ('20000000-0000-0000-0000-00000000000b','10000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-00000000000b','Dune (B)');

create function pg_temp.login(who text) returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub','00000000-0000-0000-0000-00000000000'||who,'aal','aal1','role','authenticated')::text, false) $$;
create function pg_temp.check(ok boolean, what text) returns void language plpgsql as $$
begin if ok is not true then raise exception 'FAILED: %', what; end if; raise notice 'ok: %', what; end $$;
create function pg_temp.denied(q text, what text) returns void language plpgsql as $$
begin
  begin execute q; exception when insufficient_privilege then raise notice 'ok: %', what; return; end;
  raise exception 'FAILED: %', what;
end $$;
-- the one-call list (050) must show exactly what the tables do
create function pg_temp.same_books() returns void language plpgsql as $$
begin
  perform pg_temp.check(
    (select coalesce(array_agg(x ->> 'id' order by x ->> 'id'), '{}') from jsonb_array_elements(my_books()) x)
    = (select coalesce(array_agg(id::text order by id::text), '{}') from books where deleted_at is null),
    'my_books shows the same books');
end $$;
grant execute on all functions in schema pg_temp to authenticated, anon;

set role authenticated;
select pg_temp.login('a');
select pg_temp.check((select count(*) from books) = 1, 'alice sees only her upload');
select pg_temp.same_books();
select pg_temp.check(save_progress('20000000-0000-0000-0000-00000000000a','audio',10, now() - interval '1 minute', 5000), 'progress saved');
select pg_temp.check(not save_progress('20000000-0000-0000-0000-00000000000a','audio',2, now() - interval '1 hour', 100), 'stale device cannot rewind');
select pg_temp.denied($q$select save_progress('20000000-0000-0000-0000-00000000000b','audio',1,now(),1)$q$, 'no progress on a book you cannot read');
select pg_temp.denied($q$insert into media_files (book_id,kind,storage_key,mime_type,size_bytes) values ('20000000-0000-0000-0000-00000000000a','audio','x','audio/mp4',1)$q$, 'clients cannot create file rows');
select pg_temp.denied($q$update books set visibility = 'public'$q$, 'uploader cannot publish to everyone');
select request_friend('00000000-0000-0000-0000-00000000000b');
select request_friend('00000000-0000-0000-0000-00000000000b');
select pg_temp.check((select accepted_at is null from friendships), 'cannot accept your own friend request');

select pg_temp.login('b');
select pg_temp.check((select count(*) from progress) = 0, 'progress is private by default');
select request_friend('00000000-0000-0000-0000-00000000000a');

select pg_temp.login('a');
select set_config('test.tandem', start_tandem('20000000-0000-0000-0000-00000000000a','00000000-0000-0000-0000-00000000000b')::text, false);
select set_config('test.jam', start_jam('20000000-0000-0000-0000-00000000000a')::text, false);
select invite_to_jam(current_setting('test.jam')::uuid, '00000000-0000-0000-0000-00000000000b');
select pg_temp.check((select count(*) from notifications where event in ('jam.invite','tandem.invite')) = 0, 'the sender gets no notice of their own invitation');
insert into listening_sessions (id, user_id, book_id, started_at, listened_ms)
  values ('50000000-0000-0000-0000-000000000001', auth.uid(), '20000000-0000-0000-0000-00000000000a', '2030-01-02T03:00:00Z', 120000);
select pg_temp.check(my_stats(2030) -> 'days' = '["2030-01-02"]' and (my_stats(2030) ->> 'year_ms')::int = 120000, 'my own listening is counted');
select pg_temp.check(my_stats(2030, -300) -> 'days' = '["2030-01-01"]', 'days follow the time zone');
select pg_temp.login('c');
select pg_temp.check((my_stats(2030) ->> 'total_ms')::int = 0, 'nobody else''s listening is counted');
select pg_temp.login('a');
select pg_temp.check((select count(*) from notifications where event = 'friend.accepted') = 1, 'accepting a friend tells the asker');
select pg_temp.login('b');
select pg_temp.check((select count(*) from notifications where event in ('friend.request','jam.invite','tandem.invite')) = 3, 'the invited person is told');
select pg_temp.login('a');

select pg_temp.login('b');
select pg_temp.check((select count(*) from progress) = 0, 'an unaccepted tandem shows nothing');
select accept_tandem(current_setting('test.tandem')::uuid, '20000000-0000-0000-0000-00000000000b');
select pg_temp.check((select percent from progress) = 10, 'tandem partner sees progress');
reset role;
update books set lendable = false where id = '20000000-0000-0000-0000-00000000000a';
set role authenticated;
select pg_temp.login('b');
select pg_temp.denied($q$select join_jam(current_setting('test.jam')::uuid)$q$, 'no lending: joining needs your own access');
reset role;
update books set lendable = true where id = '20000000-0000-0000-0000-00000000000a';
set role authenticated;
select pg_temp.login('b');

select pg_temp.login('c');
select pg_temp.check((select count(*) from progress) = 0, 'stranger sees no progress');
select pg_temp.check((select count(*) from jam_sessions) = 0, 'stranger sees no jam');
select pg_temp.check(control_jam(current_setting('test.jam')::uuid, 0, true, 0) is null, 'stranger cannot control a jam');

select pg_temp.login('a');
select pg_temp.check(control_jam(current_setting('test.jam')::uuid, 0, true, 1000) = 1, 'host controls jam');
select pg_temp.check(control_jam(current_setting('test.jam')::uuid, 0, false, 0) is null, 'stale jam command ignored');
select pg_temp.login('b');
select pg_temp.denied($q$select end_jam(current_setting('test.jam')::uuid)$q$, 'only the host ends a jam');
select pg_temp.login('a');
select set_config('test.jam2', start_jam('20000000-0000-0000-0000-00000000000a')::text, false);
select end_jam(current_setting('test.jam2')::uuid);
select pg_temp.check(control_jam(current_setting('test.jam2')::uuid, 1, true, 0) is null, 'an ended jam takes no commands');
insert into groups (id, name, owner_id) values ('30000000-0000-0000-0000-000000000001','Club','00000000-0000-0000-0000-00000000000a');
insert into group_invites (code, group_id) values ('abc','30000000-0000-0000-0000-000000000001');
insert into bookmarks (user_id, book_id, position_ms, note, scope, group_id) values
 (auth.uid(),'20000000-0000-0000-0000-00000000000a',1,'for the club','group','30000000-0000-0000-0000-000000000001');
select pg_temp.login('c');
select pg_temp.check((select count(*) from bookmarks) = 0, 'group note hidden from non-members');
select join_group('abc');
select pg_temp.check((select count(*) from bookmarks) = 1, 'group note visible after joining');

-- wish list and releases
reset role;
insert into series values ('40000000-0000-0000-0000-000000000001','Saga');
set role authenticated;
select pg_temp.login('b');
insert into follows (user_id, series_id) values (auth.uid(), '40000000-0000-0000-0000-000000000001');
insert into wishlist_items (user_id, title, format) values (auth.uid(), 'Saga 12', 'comic');
select pg_temp.denied($q$insert into releases (source,external_id,format,title) values ('x','1','comic','fake')$q$, 'clients cannot create releases');
select pg_temp.denied($q$select notify_due_releases()$q$, 'clients cannot send release alerts');
select pg_temp.login('c');
select pg_temp.check((select count(*) from wishlist_items) = 0, 'wish list is private by default');
reset role;
insert into releases (source,external_id,format,title,series_id,release_date) values
 ('x','1','comic','Saga 12','40000000-0000-0000-0000-000000000001', current_date + 30);
update releases set release_date = current_date;
select notify_due_releases();
select notify_due_releases();
set role authenticated;
select pg_temp.login('b');
select pg_temp.check((select count(*) from notifications where event = 'release.announced') = 1, 'follower told of announcement');
select pg_temp.check((select count(*) from notifications where event = 'release.out') = 1, 'told once on release day');
select pg_temp.check((select count(*) from most_wanted()) = 0, 'private wishes are not counted');
update wishlist_items set scope = 'public';
select pg_temp.login('c');
insert into wishlist_items (user_id, title, format, scope) values (auth.uid(), 'saga 12', 'comic', 'public');
select pg_temp.check((select people from most_wanted()) = 2, 'most wanted counts public lists');
select pg_temp.check((select count(*) from wishlist_items) = 2, 'public wishes are visible');
select pg_temp.denied($q$update books set work_id = null$q$, 'uploader cannot reassign the work');

-- identical uploads can jam
reset role;
insert into media_files (book_id, kind, storage_key, mime_type, size_bytes, sha256) values
 ('20000000-0000-0000-0000-00000000000a','audio','a','audio/mp4',1,'\x01'),
 ('20000000-0000-0000-0000-00000000000b','audio','b','audio/mp4',1,'\x01');
set role authenticated;
select pg_temp.login('b');
select join_jam(current_setting('test.jam')::uuid);
select pg_temp.check((select count(*) from jam_sessions) = 1, 'identical copy can join the jam');

reset role;
insert into auth.mfa_factors (user_id, status) values ('00000000-0000-0000-0000-00000000000a','verified');
set role authenticated;
select pg_temp.login('a');
select pg_temp.check((select count(*) from books) = 0, '2FA user without second factor sees nothing');
select pg_temp.same_books();
select pg_temp.denied($q$select start_jam('20000000-0000-0000-0000-00000000000a')$q$, '2FA also guards functions');
reset role;
set role anon;
select pg_temp.denied('select * from profiles', 'anonymous gets nothing');

-- ---------- privacy (004) ----------
reset role;
delete from auth.mfa_factors;
set role authenticated;
select pg_temp.login('c');
insert into privacy_settings (user_id, accepts_friend_requests) values (auth.uid(), false);
reset role;
insert into auth.users (id) values ('00000000-0000-0000-0000-00000000000d');
insert into profiles (id, username, display_name) values ('00000000-0000-0000-0000-00000000000d','dave','Dave');
set role authenticated;
select pg_temp.login('d');
select pg_temp.check((select count(*) from profiles) = 1, 'strangers cannot browse profiles by default');
select pg_temp.denied($q$select request_friend('00000000-0000-0000-0000-00000000000c')$q$, 'friend requests can be turned off');

select pg_temp.login('a');
insert into progress_shares (user_id, book_id, with_user) values
 (auth.uid(), '20000000-0000-0000-0000-00000000000a', '00000000-0000-0000-0000-00000000000b');
insert into reviews (user_id, work_id, rating, scope) values (auth.uid(), '10000000-0000-0000-0000-000000000001', 5, 'friends');
select pg_temp.login('d');
select pg_temp.check((select count(*) from reviews) = 0, 'a friends-only review is hidden from strangers');
select pg_temp.login('b');
select pg_temp.check((select count(*) from reviews) = 1, 'a friend reads it');
select pg_temp.check((select count(*) from progress where user_id <> auth.uid()) = 1, 'shared progress visible before block');
insert into blocks values (auth.uid(), '00000000-0000-0000-0000-00000000000a');
select pg_temp.check((select count(*) from friendships) = 0, 'blocking ends the friendship');
delete from blocks;
select pg_temp.check((select count(*) from progress where user_id <> auth.uid()) = 0, 'unblocking does not restore shares');
select pg_temp.check((select count(*) from tandems) = 0, 'blocking ends the tandem');
select pg_temp.check(export_my_data() -> 'profiles' -> 0 ->> 'username' = 'bob'
  and jsonb_array_length(export_my_data() -> 'wishlist_items') = 1, 'export returns only my rows');

reset role;
delete from auth.users where id = '00000000-0000-0000-0000-00000000000a';
select pg_temp.check((select owner_id from groups) = '00000000-0000-0000-0000-00000000000c', 'club passes to another member');
select pg_temp.check(exists (select 1 from private.files_to_delete where storage_key = 'a'), 'deleted account queues its files');
select pg_temp.check(not exists (select 1 from profiles where username = 'alice'), 'account data removed');

-- ---------- libraries and permissions (005) ----------
-- alice was deleted above; bob owns a book, carol and dave are members
insert into friendships (user_a, user_b, requested_by, accepted_at) values
 ('00000000-0000-0000-0000-00000000000b','00000000-0000-0000-0000-00000000000c','00000000-0000-0000-0000-00000000000b', now()),
 ('00000000-0000-0000-0000-00000000000b','00000000-0000-0000-0000-00000000000d','00000000-0000-0000-0000-00000000000b', now());
set role authenticated;
select pg_temp.login('b');
insert into libraries (id, owner_id, name) values ('50000000-0000-0000-0000-000000000001', auth.uid(), 'Home');
insert into library_books values ('50000000-0000-0000-0000-000000000001','20000000-0000-0000-0000-00000000000b');
insert into access_groups (id, owner_id, name) values ('60000000-0000-0000-0000-000000000001', auth.uid(), 'Family');
insert into access_group_members values ('60000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-00000000000c');
insert into library_access (library_id, group_id) values ('50000000-0000-0000-0000-000000000001','60000000-0000-0000-0000-000000000001');

select pg_temp.login('d');
select pg_temp.check((select count(*) from books) = 0, 'someone not picked sees no books');
select pg_temp.same_books();
select pg_temp.login('c');
select pg_temp.check((select count(*) from books) = 1, 'a group member sees the shared library');
select pg_temp.same_books();
select pg_temp.check((select count(*) from access_groups) = 0, 'members cannot see group names');
insert into libraries (id, owner_id, name) values ('50000000-0000-0000-0000-000000000002', auth.uid(), 'Copy');
select pg_temp.denied($q$insert into library_books values ('50000000-0000-0000-0000-000000000002','20000000-0000-0000-0000-00000000000b')$q$, 'a shared book cannot be passed on');

select pg_temp.login('b');
insert into book_rules (book_id, group_id, allow) values ('20000000-0000-0000-0000-00000000000b','60000000-0000-0000-0000-000000000001', false);
select pg_temp.login('c');
select pg_temp.check((select count(*) from books) = 0, 'a group can be blocked from one book');
select pg_temp.same_books();
select pg_temp.denied($q$select save_progress('20000000-0000-0000-0000-00000000000b','audio',1,now(),1)$q$, 'blocked book cannot be read');
select pg_temp.login('b');
insert into book_rules (book_id, person_id, allow) values ('20000000-0000-0000-0000-00000000000b','00000000-0000-0000-0000-00000000000c', true);
insert into book_rules (book_id, person_id, allow) values ('20000000-0000-0000-0000-00000000000b','00000000-0000-0000-0000-00000000000d', true);
select pg_temp.login('c');
select pg_temp.check((select count(*) from books) = 1, 'a rule naming a person beats the group rule');
select pg_temp.same_books();
select pg_temp.login('d');
select pg_temp.check((select count(*) from books) = 1, 'one book can be shared with one person');
select pg_temp.same_books();
select pg_temp.login('b');
update book_rules set allow = false where person_id is not null;
select pg_temp.check((select count(*) from books) = 1, 'the owner always sees their own book');
select pg_temp.same_books();
select pg_temp.login('c');
select pg_temp.check((select count(*) from books) = 0, 'access is removed at once');
select pg_temp.same_books();

select pg_temp.login('b');
update book_rules set allow = true where person_id is not null;
insert into blocks values (auth.uid(), '00000000-0000-0000-0000-00000000000d');
select pg_temp.login('d');
select pg_temp.check((select count(*) from books) = 0, 'blocking overrides a one-book allow');
select pg_temp.same_books();

-- ---------- storage limit (006) ----------
reset role;
insert into media_files (book_id, kind, ordinal, storage_key, mime_type, size_bytes) values
 ('20000000-0000-0000-0000-00000000000b','audio',1,'big','audio/mp4', 10737418239);  -- plus the 1 byte already there
set role authenticated;
select pg_temp.login('b');
select pg_temp.check((select used_bytes = limit_bytes from my_storage()), 'exactly 10 GB is allowed');
select pg_temp.denied($q$insert into storage_limits values (auth.uid(), 99999999999)$q$, 'users cannot raise their own limit');
reset role;
do $$ begin
  insert into media_files (book_id, kind, ordinal, storage_key, mime_type, size_bytes)
   values ('20000000-0000-0000-0000-00000000000b','audio',2,'over','audio/mp4',1);
  raise exception 'FAILED: over the limit was accepted';
exception when disk_full then raise notice 'ok: one byte over is refused';
end $$;
insert into storage_limits values ('00000000-0000-0000-0000-00000000000b', 21474836480);
insert into media_files (book_id, kind, ordinal, storage_key, mime_type, size_bytes)
 values ('20000000-0000-0000-0000-00000000000b','audio',2,'over','audio/mp4',1);
set role authenticated;
select pg_temp.login('b');
select pg_temp.check((select limit_bytes from my_storage()) = 21474836480, 'an operator can raise one person''s limit');

-- ---------- child limits (007) ----------
-- carol is the child, bob the guardian and owner of the book
reset role;
-- from here on sessions used a second factor, which guardian powers need (015)
create or replace function pg_temp.login(who text) returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub','00000000-0000-0000-0000-00000000000'||who,'aal','aal2','role','authenticated')::text, false) $$;
delete from blocks;
delete from book_rules;
insert into friendships (user_a, user_b, requested_by, accepted_at) values
 ('00000000-0000-0000-0000-00000000000b','00000000-0000-0000-0000-00000000000c','00000000-0000-0000-0000-00000000000b', now())
 on conflict do nothing;
insert into account_limits (user_id, guardian_id, max_age) values
 ('00000000-0000-0000-0000-00000000000c','00000000-0000-0000-0000-00000000000b', 10);
set role authenticated;
select pg_temp.login('c');
select pg_temp.check((select count(*) from books) = 0, 'unrated books are hidden from a child');
select pg_temp.same_books();
select pg_temp.denied($q$update account_limits set max_age = 18, guardian_id = auth.uid()$q$, 'child cannot change guardian');
update account_limits set max_age = 18;
select pg_temp.check((select max_age from account_limits) = 10, 'child cannot raise their own limit');
select pg_temp.denied($q$insert into limit_exceptions values (auth.uid(),'20000000-0000-0000-0000-00000000000b')$q$, 'child cannot approve a book');
select pg_temp.login('b');
update books set min_age = 8 where id = '20000000-0000-0000-0000-00000000000b';
select pg_temp.login('c');
select pg_temp.check((select count(*) from books) = 1, 'a suitably rated book appears');
select pg_temp.same_books();
select pg_temp.login('b');
update account_limits set blocked_tags = '{horror}';
insert into book_tags values ('20000000-0000-0000-0000-00000000000b','horror');
select pg_temp.login('c');
select pg_temp.check((select count(*) from books) = 0, 'a blocked tag hides it');
select pg_temp.same_books();
select pg_temp.denied($q$select save_progress('20000000-0000-0000-0000-00000000000b','audio',1,now(),1)$q$, 'and it cannot be played');
reset role;
insert into limit_exceptions values ('00000000-0000-0000-0000-00000000000c','20000000-0000-0000-0000-00000000000b');
set role authenticated;
select pg_temp.login('c');
select pg_temp.check((select count(*) from books) = 1, 'a guardian exception shows it again');
select pg_temp.same_books();

-- ---------- child social (008): carol is the child, bob the guardian, dave a stranger ----------
reset role;
delete from blocks;
insert into reviews (user_id, work_id, rating) values ('00000000-0000-0000-0000-00000000000d','10000000-0000-0000-0000-000000000001',3);
set role authenticated;
select pg_temp.login('c');
select pg_temp.check((select count(*) from reviews where user_id = '00000000-0000-0000-0000-00000000000d') = 0, 'child does not see strangers'' reviews');
select pg_temp.check((select count(*) from most_wanted()) = 0, 'child gets no public wish titles');
select pg_temp.denied($q$select request_friend('00000000-0000-0000-0000-00000000000d')$q$, 'child needs approval to add a friend');
select pg_temp.denied($q$insert into groups (name, owner_id) values ('mine', auth.uid())$q$, 'child cannot start a club');
insert into wishlist_items (user_id, title, format, scope) values (auth.uid(), 'Kids book', 'print', 'public');
select pg_temp.check((select scope = 'friends' from wishlist_items where title = 'Kids book'), 'child posts are never public');
select pg_temp.login('d');
select pg_temp.denied($q$select request_friend('00000000-0000-0000-0000-00000000000c')$q$, 'strangers cannot add a child');
select pg_temp.login('b');
insert into approved_contacts values ('00000000-0000-0000-0000-00000000000c','00000000-0000-0000-0000-00000000000d');
select pg_temp.login('c');
select request_friend('00000000-0000-0000-0000-00000000000d');
select pg_temp.check((select count(*) from reviews where user_id = '00000000-0000-0000-0000-00000000000d') = 1, 'an approved contact is visible');

-- ---------- ratings (009): bob's book, carol limited to age 10 ----------
reset role;
delete from limit_exceptions;
delete from book_tags;
update account_limits set blocked_tags = '{}';
update books set min_age = null where id = '20000000-0000-0000-0000-00000000000b';
set role authenticated;
select pg_temp.login('b');
insert into book_warnings values ('20000000-0000-0000-0000-00000000000b','violence');
select pg_temp.check((select suggested from book_age('20000000-0000-0000-0000-00000000000b')) is null, 'a mild warning alone does not rate a book');
update books set audience = 'middle_grade', spice = 0 where id = '20000000-0000-0000-0000-00000000000b';
select pg_temp.check((select suggested from book_age('20000000-0000-0000-0000-00000000000b')) = 12, 'age suggested from the highest category');
delete from book_warnings;
select pg_temp.login('c');
select pg_temp.check((select count(*) from books) = 1, 'a suggested age lets a suitable book through');
select pg_temp.same_books();
select pg_temp.login('b');
update books set spice = 2, min_age = 8 where id = '20000000-0000-0000-0000-00000000000b';
select pg_temp.login('c');
select pg_temp.check((select count(*) from books) = 0, 'spice limit holds even when the age is set low');
select pg_temp.same_books();
select pg_temp.login('b');
update books set spice = 0 where id = '20000000-0000-0000-0000-00000000000b';
insert into book_warnings values ('20000000-0000-0000-0000-00000000000b','death');
update account_limits set blocked_tags = '{death}';
select pg_temp.login('c');
select pg_temp.check((select count(*) from books) = 0, 'a guardian can block a content warning');
select pg_temp.same_books();

-- ---------- suggestions (010): bob owns, dave reads, carol is limited ----------
reset role;
insert into book_rules (book_id, person_id, allow) values ('20000000-0000-0000-0000-00000000000b','00000000-0000-0000-0000-00000000000d', true);
set role authenticated;
select pg_temp.login('c');
select pg_temp.denied($q$insert into rating_suggestions (book_id,user_id,spice) values ('20000000-0000-0000-0000-00000000000b',auth.uid(),5)$q$, 'limited accounts cannot suggest');
select pg_temp.login('d');
insert into rating_suggestions (book_id, user_id, spice) values ('20000000-0000-0000-0000-00000000000b', auth.uid(), 3);
select pg_temp.denied($q$select decide_suggestion((select id from rating_suggestions), true)$q$, 'readers cannot approve their own');
select pg_temp.check((select spice from books where id = '20000000-0000-0000-0000-00000000000b') = 0, 'a suggestion changes nothing until approved');
select pg_temp.same_books();
select pg_temp.login('b');
select pg_temp.check((select count(*) from notifications where event = 'rating.suggested') = 1, 'owner is told');
select decide_suggestion((select id from rating_suggestions where status = 'pending'), true);
select pg_temp.check((select spice from books where id = '20000000-0000-0000-0000-00000000000b') = 3, 'approval applies it');
select pg_temp.same_books();

-- ---------- chat and checkpoints (011): bob hosts and owns, dave joins, carol is outside ----------
reset role;
delete from blocks;
insert into jam_sessions (id, host_id, book_id) values ('40000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-00000000000b','20000000-0000-0000-0000-00000000000b');
insert into jam_participants values ('40000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-00000000000b', now()),
  ('40000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-00000000000d', null);
insert into groups (id, name, owner_id) values ('30000000-0000-0000-0000-000000000011','readers','00000000-0000-0000-0000-00000000000b');
insert into group_members (group_id, user_id) values ('30000000-0000-0000-0000-000000000011','00000000-0000-0000-0000-00000000000d');
insert into group_books (group_id, work_id) values ('30000000-0000-0000-0000-000000000011','10000000-0000-0000-0000-000000000001');
set role authenticated;
select pg_temp.login('d');
select pg_temp.denied($q$insert into jam_messages (jam_id,user_id,body) values ('40000000-0000-0000-0000-000000000001',auth.uid(),'hi')$q$, 'invited is not joined: no chat');
reset role;
update jam_participants set joined_at = now() where jam_id = '40000000-0000-0000-0000-000000000001';
set role authenticated;
select pg_temp.login('d');
insert into jam_messages (jam_id, user_id, reaction, position_ms) values ('40000000-0000-0000-0000-000000000001', auth.uid(), '😮', 5000);
select pg_temp.login('b');
select pg_temp.check((select count(*) from jam_messages) = 1, 'joined people see reactions');
select pg_temp.login('c');
select pg_temp.check((select count(*) from jam_messages) = 0, 'outsiders see no chat');
select pg_temp.login('d');
select pg_temp.denied($q$insert into group_checkpoints (group_id,work_id,label,pct) values ('30000000-0000-0000-0000-000000000011','10000000-0000-0000-0000-000000000001','x',10)$q$, 'members cannot set checkpoints');
select pg_temp.login('b');
insert into group_checkpoints (id, group_id, work_id, label, pct) values ('50000000-0000-0000-0000-000000000001','30000000-0000-0000-0000-000000000011','10000000-0000-0000-0000-000000000001','Chapter 5', 30);
select pg_temp.login('d');
insert into group_posts (group_id, author_id, body, spoiler_pct, checkpoint_id) values ('30000000-0000-0000-0000-000000000011', auth.uid(), 'wow', 0, '50000000-0000-0000-0000-000000000001');
select pg_temp.check((select spoiler_pct from group_posts where body = 'wow') = 30, 'checkpoint posts hide until that point');
select pg_temp.check(jsonb_array_length(export_my_data() -> 'jam_messages') = 1, 'chat is in the data export');

-- chat cleanup
reset role;
update jam_sessions set ended_at = now() - interval '29 days' where id = '40000000-0000-0000-0000-000000000001';
select pg_temp.check(private.purge_chat() = 0, 'chat is kept for 30 days');
update jam_sessions set ended_at = now() - interval '31 days' where id = '40000000-0000-0000-0000-000000000001';
select pg_temp.check(private.purge_chat() = 1, 'then deleted');

-- ---------- book page (012) ----------
reset role;
insert into external_ratings (work_id, source, average, votes, url) values ('10000000-0000-0000-0000-000000000001','openlibrary',3.95,124,'https://openlibrary.org/');
set role authenticated;
select pg_temp.login('d');
update reviews set rating = 3.5 where user_id = auth.uid();
select pg_temp.check((select rating from reviews where user_id = auth.uid()) = 3.5, 'half stars are saved');
do $$ begin
  update reviews set rating = 3.3 where user_id = auth.uid();
  raise exception 'FAILED: 3.3 stars was accepted';
exception when check_violation then raise notice 'ok: only whole and half stars';
end $$;
select pg_temp.check((select count(*) from external_ratings) = 1, 'outside ratings are readable');
select pg_temp.denied($q$update external_ratings set average = 5$q$, 'members cannot change outside ratings');
insert into story_choices (user_id, work_id, book_id) values (auth.uid(),'10000000-0000-0000-0000-000000000001','20000000-0000-0000-0000-00000000000b');
select pg_temp.check((select count(*) from story_choices) = 1, 'the chosen recording is remembered');
select pg_temp.login('b');
select pg_temp.check((select count(*) from story_choices) = 0, 'and is private');

-- ---------- AO3 import (013) ----------
reset role;
delete from book_warnings;
update books set audience = null, spice = null, source = 'ao3', source_rating = 'teen', visibility = 'private'
 where id = '20000000-0000-0000-0000-00000000000b';
select pg_temp.check(private.suggested_age('20000000-0000-0000-0000-00000000000b') = 13, 'the AO3 rating sets the age');
do $$ begin
  update books set visibility = 'public' where id = '20000000-0000-0000-0000-00000000000b';
  raise exception 'FAILED: an AO3 work was made public';
exception when check_violation then raise notice 'ok: an AO3 work cannot be public';
end $$;
set role authenticated;
select pg_temp.login('b');
select pg_temp.denied($q$update books set source = null$q$, 'the owner cannot remove the AO3 mark');

-- ---------- preferences (014) ----------
reset role;
set role authenticated;
select pg_temp.login('b');
insert into preferences (user_id, home_order, home_hidden) values (auth.uid(), '{new,continue}', '{friends}');
select pg_temp.login('d');
select pg_temp.check((select count(*) from preferences) = 0, 'preferences are private');

-- ---------- no truncate (021) ----------
reset role;
select pg_temp.check(not exists (select 1 from pg_class where relnamespace = 'public'::regnamespace
  and relkind in ('r', 'p') and has_table_privilege('authenticated', oid, 'truncate, references, trigger')),
  'signed-in users cannot truncate any table');

-- ---------- every book has a work (022) ----------
reset role;
insert into books (id, title) values ('20000000-0000-0000-0000-0000000000f2', 'Loose');
select pg_temp.check((select work_id is not null from books where id = '20000000-0000-0000-0000-0000000000f2'),
  'a book added without a work gets one');

-- ---------- share all my books (023) ----------
reset role;
insert into auth.users (id) values ('00000000-0000-0000-0000-0000000000e8'), ('00000000-0000-0000-0000-0000000000e9');
insert into profiles (id, username, display_name) values
 ('00000000-0000-0000-0000-0000000000e8', 'owner23', 'Owner'), ('00000000-0000-0000-0000-0000000000e9', 'newcomer', 'Newcomer');
insert into member_permissions values ('00000000-0000-0000-0000-0000000000e8', true, true, 0);
insert into books (id, owner_id, title) values
 ('20000000-0000-0000-0000-0000000000e1', '00000000-0000-0000-0000-0000000000e8', 'Before');
set role authenticated;
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000e8","aal":"aal1","role":"authenticated"}', false);
insert into libraries (id, owner_id, name, all_books) values
 ('30000000-0000-0000-0000-0000000000aa', auth.uid(), 'All my books', true);
select set_config('request.jwt.claims', '{"sub":"00000000-0000-0000-0000-0000000000e9","aal":"aal1","role":"authenticated"}', false);
select pg_temp.check((select count(*) from books where title in ('Before', 'After')) = 0, 'not shared yet');
select pg_temp.same_books();
reset role;
insert into library_access (library_id, person_id) values
 ('30000000-0000-0000-0000-0000000000aa', '00000000-0000-0000-0000-0000000000e9');
insert into books (id, owner_id, title) values
 ('20000000-0000-0000-0000-0000000000e2', '00000000-0000-0000-0000-0000000000e8', 'After');
set role authenticated;
select pg_temp.check((select count(*) from books where title in ('Before', 'After')) = 2, 'sharing all books covers later ones');
select pg_temp.same_books();
reset role;
insert into book_rules (book_id, person_id, allow) values
 ('20000000-0000-0000-0000-0000000000e2', '00000000-0000-0000-0000-0000000000e9', false);
set role authenticated;
select pg_temp.check((select count(*) from books where title in ('Before', 'After')) = 1, 'a book rule still hides one');
select pg_temp.same_books();
reset role;
