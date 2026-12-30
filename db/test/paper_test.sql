-- Paper books (062, 063): who can add, see, finish and share them.
\set ON_ERROR_STOP on
-- a = admin, b = uploader, c = b's friend and circle mate, d = stranger, e = limited child, b's friend
insert into auth.users (id) select ('00000000-0000-0000-0063-00000000000'||x)::uuid from unnest(array['a','b','c','d','e']) x;
insert into profiles (id, username, display_name)
  select ('00000000-0000-0000-0063-00000000000'||x)::uuid, 'p_'||x||x, x from unnest(array['a','b','c','d','e']) x;
insert into private.staff values ('00000000-0000-0000-0063-00000000000a');
insert into member_permissions values ('00000000-0000-0000-0063-00000000000b', true, true, 0);
insert into books (id, owner_id, title, visibility, min_age, isbn) values
  ('20000000-0000-0000-0063-000000000001','00000000-0000-0000-0063-00000000000b','Shared Audio','public',3,'0306406152'),
  ('20000000-0000-0000-0063-000000000002','00000000-0000-0000-0063-00000000000b','Hidden Audio','private',18,'9780306406164');
insert into media_files (book_id, kind, storage_key, mime_type, size_bytes) values
  ('20000000-0000-0000-0063-000000000001','audio','p/1.m4b','audio/mp4',10),
  ('20000000-0000-0000-0063-000000000001','cover','p/1.jpg','image/jpeg',5);
insert into people (id, name) values ('40000000-0000-0000-0063-000000000001','Paper Author');
insert into book_people values ('20000000-0000-0000-0063-000000000001','40000000-0000-0000-0063-000000000001','author',0);
insert into friendships (user_a, user_b, requested_by, accepted_at) values
 ('00000000-0000-0000-0063-00000000000b','00000000-0000-0000-0063-00000000000c','00000000-0000-0000-0063-00000000000b', now()),
 ('00000000-0000-0000-0063-00000000000b','00000000-0000-0000-0063-00000000000e','00000000-0000-0000-0063-00000000000b', now());
insert into account_limits (user_id, guardian_id, max_age) values
 ('00000000-0000-0000-0063-00000000000e','00000000-0000-0000-0063-00000000000a', 12);
insert into groups (id, name, owner_id) values ('30000000-0000-0000-0063-000000000001','Paper Club','00000000-0000-0000-0063-00000000000b');
insert into group_members (group_id, user_id) values
  ('30000000-0000-0000-0063-000000000001','00000000-0000-0000-0063-00000000000c');
insert into group_books (group_id, work_id) select '30000000-0000-0000-0063-000000000001', work_id from books
  where id = '20000000-0000-0000-0063-000000000001';
select set_config('test.shared', (select work_id::text from books where id = '20000000-0000-0000-0063-000000000001'), false);
select set_config('test.hidden', (select work_id::text from books where id = '20000000-0000-0000-0063-000000000002'), false);

create function pg_temp.uid(who text) returns uuid language sql as $$ select ('00000000-0000-0000-0063-00000000000'||who)::uuid $$;
create function pg_temp.book(n int) returns uuid language sql as $$ select ('20000000-0000-0000-0063-'||lpad(n::text, 12, '0'))::uuid $$;
create function pg_temp.login(who text) returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub','00000000-0000-0000-0063-00000000000'||who,'aal','aal2','role','authenticated')::text, false) $$;
create function pg_temp.check(ok boolean, what text) returns void language plpgsql as $$
begin if ok is not true then raise exception 'FAILED: %', what; end if; raise notice 'ok: %', what; end $$;
create function pg_temp.denied(q text, what text) returns void language plpgsql as $$
begin
  begin execute q; exception when insufficient_privilege then raise notice 'ok: %', what; return; end;
  raise exception 'FAILED: %', what;
end $$;
create function pg_temp.pct(n int) returns numeric language sql as $$ select percent from progress where book_id = pg_temp.book(n) and user_id = auth.uid() $$;
create function pg_temp.done(n int) returns boolean language sql as $$ select finished_at is not null from progress where book_id = pg_temp.book(n) and user_id = auth.uid() $$;
grant execute on all functions in schema pg_temp to authenticated, anon;

set role anon;
select pg_temp.denied($q$ select my_paper_books() $q$, 'signed out, there is nothing');
reset role;
set role authenticated;

-- ---------- adding ----------
select pg_temp.login('c');
select add_paper_book(pg_temp.book(11), p_book => pg_temp.book(1), p_pages => 410);
select pg_temp.check((select work_id = current_setting('test.shared')::uuid and title = 'Shared Audio' and is_paper from books where id = pg_temp.book(11)),
  'a member without upload permission adds a copy of a book they can open');
select pg_temp.check((select j->0->'book_people'->0->'people'->>'name' = 'Paper Author' and j->0->>'page_count' = '410' from my_paper_books() j), 'with its author and pages');
select pg_temp.check((select count(*) = 1 from media_files where book_id = pg_temp.book(11) and kind = 'cover'), 'and its cover');
select pg_temp.check((select used_bytes = 0 from my_storage()), 'which is not counted as storage');
select add_paper_book(pg_temp.book(11), 'Something else');
select pg_temp.check((select jsonb_array_length(my_paper_books()) = 1), 'sent twice, it is added once');
select pg_temp.check((select not exists (select 1 from jsonb_array_elements(my_books()) b where b->>'id' = pg_temp.book(11)::text)), 'older apps are not given it');
select pg_temp.denied($q$ select add_paper_book(pg_temp.book(12), p_book => pg_temp.book(2)) $q$, 'not of a book I cannot open');
select pg_temp.denied($q$ select add_paper_book(pg_temp.book(12), p_work => current_setting('test.hidden')::uuid) $q$, 'not of a title I cannot see');
select add_paper_book(pg_temp.book(12), 'Hidden Audio', array['Someone'], 200, '9780306406164');
select pg_temp.check((select work_id <> current_setting('test.hidden')::uuid from books where id = pg_temp.book(12)), 'a hidden match is not joined');
select add_paper_book(pg_temp.book(13), 'By its number', p_isbn => '978-0-306-40615-7');
select pg_temp.check((select work_id = current_setting('test.shared')::uuid from books where id = pg_temp.book(13)), 'a short and a long ISBN are the same book');
select set_paper_story(pg_temp.book(13));
select pg_temp.check((select work_id <> current_setting('test.shared')::uuid from books where id = pg_temp.book(13)), 'and can be split again');
select set_paper_story(pg_temp.book(13), pg_temp.book(1));
select pg_temp.check((select work_id = current_setting('test.shared')::uuid from books where id = pg_temp.book(13)), 'and joined again');
select pg_temp.denied($q$ select set_paper_story(pg_temp.book(13), pg_temp.book(2)) $q$, 'but not to a hidden one');
select trash_book(pg_temp.book(13));
select add_paper_book(pg_temp.book(14), p_work => current_setting('test.shared')::uuid, p_pages => 400, p_page => 100);
select pg_temp.check(pg_temp.pct(14) = 25, 'it can start part way in');
select pg_temp.check((select count(*) = 0 from listening_sessions where user_id = auth.uid()), 'which is not reading done today');
select trash_book(pg_temp.book(14));
do $$ begin
  perform add_paper_book(gen_random_uuid());
  raise exception 'FAILED: added without a title';
exception when sqlstate '22023' then raise notice 'ok: it needs a title';
end $$;
select pg_temp.denied($q$ update books set is_paper = false where id = pg_temp.book(11) $q$, 'paper stays paper');
select pg_temp.denied($q$ insert into books (owner_id, title, is_paper) values (auth.uid(), 'x', true) $q$, 'and is only made by the function');

-- ---------- reading ----------
select pg_temp.check(log_paper(pg_temp.book(11), gen_random_uuid(), p_page => 132) = 32.195, 'a page is a percentage of my copy');
select pg_temp.check((select page = 132 and pages = 410 and medium = 'paper' from places(array[current_setting('test.shared')::uuid], array[auth.uid()])), 'and comes back as the page');
select pg_temp.check((select jsonb_array_length(my_stats(2000)->'days') = 1 and my_stats(2000)->>'total_ms' = '0'), 'the day counts, with no time made up');
select pg_temp.check((select (profile_card(auth.uid())->'stats'->>'streak')::int = 1), 'and keeps a streak');
reset role;
update progress set recorded_at = recorded_at - interval '1 hour' where book_id = pg_temp.book(11);
set role authenticated;
select log_paper(pg_temp.book(11), gen_random_uuid(), p_page => 409);
select pg_temp.check(pg_temp.pct(11) > 99 and not pg_temp.done(11), 'the page before the last is not the end');
select log_paper(pg_temp.book(11), gen_random_uuid(), p_page => 5, p_at => now() - interval '2 days');
select pg_temp.check(pg_temp.pct(11) > 99, 'an old log does not wind it back');
reset role;
update progress set recorded_at = recorded_at - interval '1 hour' where book_id = pg_temp.book(11);
set role authenticated;
select log_paper(pg_temp.book(11), gen_random_uuid(), p_page => 410);
select pg_temp.check(pg_temp.done(11), 'the last page is');
select set_finished(pg_temp.book(11), false);
select pg_temp.check(pg_temp.pct(11) between 1 and 99.9 and not pg_temp.done(11), 'taken back, it stands where it was');
select set_finished(pg_temp.book(11));
select pg_temp.check(pg_temp.done(11), 'and it can be finished without a page');
select set_finished(pg_temp.book(11), false);
reset role;
update progress set locator = '100', percent = 24.39, recorded_at = now() - interval '1 hour' where book_id = pg_temp.book(11);
set role authenticated;
update books set page_count = 200 where id = pg_temp.book(11);
select pg_temp.check(pg_temp.pct(11) = 50, 'a corrected length corrects the place');
select log_paper(pg_temp.book(11), pg_temp.book(99), p_percent => 60, p_minutes => 25);
select log_paper(pg_temp.book(11), pg_temp.book(99), p_percent => 60, p_minutes => 25);
select pg_temp.check((select (my_stats(2000)->>'total_ms')::int = 25 * 60000), 'minutes count once, however often they are sent');
select pg_temp.denied($q$ select save_progress(pg_temp.book(11), 'ebook', 99.5, now()) $q$, 'a paper book is not read as an ebook');
select pg_temp.denied($q$ select save_progress(pg_temp.book(1), 'paper', 10, now()) $q$, 'nor another book on paper');

-- ---------- nobody else has it ----------
select pg_temp.denied($q$ select start_jam(pg_temp.book(11)) $q$, 'it cannot be listened to together');
reset role;
do $$ begin
  insert into media_files (book_id, kind, storage_key, mime_type, size_bytes) values (pg_temp.book(11), 'ebook', 'p/x.epub', 'application/epub+zip', 1);
  raise exception 'FAILED: a paper book took a file';
exception when insufficient_privilege then raise notice 'ok: it takes no files';
end $$;
insert into member_permissions values (pg_temp.uid('c'), false, true, 0) on conflict (user_id) do update set can_share = true;
set role authenticated;
insert into libraries (id, owner_id, name, all_books) values (pg_temp.book(70), auth.uid(), 'All', true);
insert into library_access (library_id, person_id) values (pg_temp.book(70), pg_temp.uid('b'));
insert into book_rules (book_id, person_id, allow) values (pg_temp.book(11), pg_temp.uid('b'), true);
select pg_temp.login('b');
select pg_temp.check((select count(*) = 0 from books where id = pg_temp.book(11)), 'sharing a library does not share paper');
select pg_temp.denied($q$ select log_paper(pg_temp.book(11), gen_random_uuid(), 10) $q$, 'nor may anyone else log it');
select pg_temp.check((select count(*) = 0 from places(array[current_setting('test.shared')::uuid], array[pg_temp.uid('c')])), 'its place is private');
select pg_temp.login('a');
select pg_temp.check((select not exists (select 1 from jsonb_array_elements(admin_books('Hidden')) b where b->>'id' = pg_temp.book(12)::text)), 'the admin list leaves it out');

-- ---------- sharing a place ----------
select pg_temp.login('c');
insert into progress_shares (user_id, book_id, with_group) values (auth.uid(), pg_temp.book(11), '30000000-0000-0000-0063-000000000001');
insert into progress_friend_shares values (auth.uid(), pg_temp.book(11));
select pg_temp.login('b');
select pg_temp.check((select percent = 60 and medium = 'paper' from places(array[current_setting('test.shared')::uuid], array[pg_temp.uid('c')])), 'the circle sees a shared place');
select pg_temp.login('c');
select add_paper_book(pg_temp.book(15), p_book => pg_temp.book(1));
select pg_temp.check((select count(*) = 0 from progress_shares where book_id = pg_temp.book(15)), 'another copy is private');
select add_paper_book(pg_temp.book(16), p_book => pg_temp.book(1), p_share => true);
select pg_temp.check((select count(*) = 1 from progress_shares where book_id = pg_temp.book(16))
  and (select count(*) = 1 from progress_friend_shares where book_id = pg_temp.book(16)), 'unless shared like the others');
select pg_temp.login('d');
select pg_temp.denied($q$ select add_paper_book(pg_temp.book(17), 'Mine', p_share => true, p_circle => '30000000-0000-0000-0063-000000000001') $q$, 'not with a circle I am not in');
select pg_temp.check((select count(*) = 0 from books where id = pg_temp.book(17)), 'and then nothing is added');

-- ---------- on a shelf ----------
select pg_temp.login('c');
insert into playlists (id, user_id, name, scope) values (pg_temp.book(80), auth.uid(), 'Shelf', 'friends');
insert into playlist_items (playlist_id, book_id, ordinal) values (pg_temp.book(80), pg_temp.book(12), 0);
select pg_temp.login('b');
select pg_temp.check((select title = 'Hidden Audio' and authors = 'Someone' from shelf_paper(array[pg_temp.book(80)])), 'a friend sees the paper on a shared shelf');
select pg_temp.check(paper_shown(pg_temp.book(12)) and not paper_shown(pg_temp.book(11)), 'and its cover, but no other');
select pg_temp.login('d');
select pg_temp.check((select count(*) = 0 from shelf_paper(array[pg_temp.book(80)])) and not paper_shown(pg_temp.book(12)), 'a stranger sees neither');
select pg_temp.login('c');
update playlists set scope = 'private' where id = pg_temp.book(80);
select pg_temp.login('b');
select pg_temp.check((select count(*) = 0 from shelf_paper(array[pg_temp.book(80)])) and not paper_shown(pg_temp.book(12)), 'nor a friend once it is private');
select pg_temp.login('c');
select set_finished(pg_temp.book(12));
select pg_temp.login('b');
select pg_temp.check((select count(*) = 0 from finished_paper(pg_temp.uid('c'))), 'the Read shelf is private until shared');
select pg_temp.login('c');
insert into privacy_settings (user_id, read_scope) values (auth.uid(), 'friends') on conflict (user_id) do update set read_scope = 'friends';
select pg_temp.login('b');
select pg_temp.check((select title = 'Hidden Audio' from finished_paper(pg_temp.uid('c'))) and paper_shown(pg_temp.book(12)), 'then a friend sees what was finished on paper');
insert into blocks values (pg_temp.uid('b'), pg_temp.uid('c'));
select pg_temp.check((select count(*) = 0 from finished_paper(pg_temp.uid('c'))) and not paper_shown(pg_temp.book(12)), 'a block hides it');

-- ---------- a child ----------
select pg_temp.login('e');
select pg_temp.check((select count(*) = 1 from works where id = current_setting('test.shared')::uuid), 'paper copies do not hide a rated title from a child');
select add_paper_book(pg_temp.book(18), 'My own book', p_pages => 50);
select pg_temp.check((select jsonb_array_length(my_paper_books()) = 1), 'a child may add one of their own');

-- ---------- older apps ----------
select pg_temp.login('d');
insert into manual_progress (user_id, work_id, percent) values (auth.uid(), current_setting('test.shared')::uuid, 40);
select pg_temp.check((select title = 'Shared Audio' and is_paper from books where owner_id = auth.uid()) and
  (select percent = 40 and medium = 'paper' from progress where user_id = auth.uid()), 'a place from an older app becomes a paper copy');
select pg_temp.check((select count(*) = 0 from progress_shares where user_id = auth.uid()), 'a private one');
update manual_progress set percent = 55, updated_at = clock_timestamp() where user_id = auth.uid();
select pg_temp.check((select count(*) = 1 from books where owner_id = auth.uid()), 'the next one moves the same copy');
reset role;

-- ---------- joining copies that aren't paper (065) ----------
set role authenticated;
select pg_temp.login('b');
select set_paper_story(pg_temp.book(2), pg_temp.book(1));
select pg_temp.check((select work_id = current_setting('test.shared')::uuid from books where id = pg_temp.book(2)), 'any book of mine can be joined to another');
select set_paper_story(pg_temp.book(2));
select pg_temp.check((select work_id <> current_setting('test.shared')::uuid from books where id = pg_temp.book(2)), 'and separated');
select pg_temp.login('c');
select pg_temp.denied($q$ select set_paper_story(pg_temp.book(1)) $q$, 'but not somebody else''s');
reset role;

-- ---------- the main copy (066) ----------
set role authenticated;
select pg_temp.login('b');
select set_main_copy(pg_temp.book(1));
select pg_temp.check((select b->>'preferred_at' is not null from jsonb_array_elements(my_books()) b where b->>'id' = pg_temp.book(1)::text), 'the main copy is said with the books');
select pg_temp.login('c');
select pg_temp.denied($q$ select set_main_copy(pg_temp.book(1)) $q$, 'only its owner or an admin chooses it');
select pg_temp.login('a');
select set_main_copy(pg_temp.book(1));
reset role;
