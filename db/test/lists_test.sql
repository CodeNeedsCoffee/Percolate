-- To be read, shelf order, finished and start over (043), and who sees a title (044).
\set ON_ERROR_STOP on
-- a = admin, b = uploader, c = friend with a grant, d = another member, e = limited child
insert into auth.users (id) select ('00000000-0000-0000-0043-00000000000'||x)::uuid from unnest(array['a','b','c','d','e']) x;
insert into profiles (id, username, display_name)
  select ('00000000-0000-0000-0043-00000000000'||x)::uuid, 'l_'||x||x, x from unnest(array['a','b','c','d','e']) x;
insert into private.staff values ('00000000-0000-0000-0043-00000000000a');
insert into member_permissions values ('00000000-0000-0000-0043-00000000000b', true, true, 0);
insert into books (id, owner_id, title, visibility, min_age) values
  ('20000000-0000-0000-0043-000000000001','00000000-0000-0000-0043-00000000000b','Secret adult book','private',18),
  ('20000000-0000-0000-0043-000000000002','00000000-0000-0000-0043-00000000000b','Second','public',3),
  ('20000000-0000-0000-0043-000000000003','00000000-0000-0000-0043-00000000000b','Third','public',3);
insert into media_files (book_id, kind, storage_key, mime_type, size_bytes) values
  ('20000000-0000-0000-0043-000000000002','audio','l/2.m4b','audio/mp4',1);
insert into people (id, name) values ('40000000-0000-0000-0043-000000000001','Hidden Author');
insert into book_people values ('20000000-0000-0000-0043-000000000001','40000000-0000-0000-0043-000000000001','author',0);
insert into series (id, name) values ('50000000-0000-0000-0043-000000000001','Hidden Series');
insert into book_series values ('20000000-0000-0000-0043-000000000001','50000000-0000-0000-0043-000000000001',1);
insert into friendships (user_a, user_b, requested_by, accepted_at) values
 ('00000000-0000-0000-0043-00000000000b','00000000-0000-0000-0043-00000000000c','00000000-0000-0000-0043-00000000000b', now()),
 ('00000000-0000-0000-0043-00000000000b','00000000-0000-0000-0043-00000000000e','00000000-0000-0000-0043-00000000000b', now());
insert into account_limits (user_id, guardian_id, max_age) values
 ('00000000-0000-0000-0043-00000000000e','00000000-0000-0000-0043-00000000000a', 12);
select set_config('test.secret', (select work_id::text from books where id = '20000000-0000-0000-0043-000000000001'), false);

create function pg_temp.uid(who text) returns uuid language sql as $$ select ('00000000-0000-0000-0043-00000000000'||who)::uuid $$;
create function pg_temp.book(n int) returns uuid language sql as $$ select ('20000000-0000-0000-0043-00000000000'||n)::uuid $$;
create function pg_temp.login(who text) returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub','00000000-0000-0000-0043-00000000000'||who,'aal','aal2','role','authenticated')::text, false) $$;
create function pg_temp.check(ok boolean, what text) returns void language plpgsql as $$
begin if ok is not true then raise exception 'FAILED: %', what; end if; raise notice 'ok: %', what; end $$;
create function pg_temp.denied(q text, what text) returns void language plpgsql as $$
begin
  begin execute q; exception when insufficient_privilege then raise notice 'ok: %', what; return; end;
  raise exception 'FAILED: %', what;
end $$;
-- the titles this person can list, out of the three above
create function pg_temp.titles() returns text language sql as $$
  select coalesce(string_agg(title, ',' order by title), '') from works
   where title in ('Secret adult book', 'Second', 'Third') $$;
create function pg_temp.order_of(list uuid) returns text language sql as $$
  select string_agg(right(book_id::text, 1), '' order by ordinal) from playlist_items where playlist_id = list $$;
grant execute on all functions in schema pg_temp to authenticated, anon;

set role authenticated;

-- ---------- titles ----------
select pg_temp.login('d');
select pg_temp.check(pg_temp.titles() = 'Second,Third', 'a member does not see a private title');
select pg_temp.check(not exists (select 1 from people where name = 'Hidden Author'), 'nor its author');
select pg_temp.check(not exists (select 1 from series where name = 'Hidden Series'), 'nor its series');
select pg_temp.denied(format($q$ insert into reviews (user_id, work_id, rating) values (pg_temp.uid('d'), %L, 3) $q$,
  current_setting('test.secret')), 'and cannot review it to see it');
select pg_temp.denied(format($q$ insert into wishlist_items (user_id, title, format, work_id) values (pg_temp.uid('d'), 'x', 'ebook', %L) $q$,
  current_setting('test.secret')), 'nor wish for it');
select pg_temp.login('b');
select pg_temp.check(pg_temp.titles() = 'Second,Secret adult book,Third', 'the uploader does');
select pg_temp.check(exists (select 1 from people where name = 'Hidden Author'), 'with its author');
insert into reviews (user_id, work_id, rating, scope) values (pg_temp.uid('b'), current_setting('test.secret')::uuid, 4, 'friends');
select pg_temp.login('c');
select pg_temp.check(pg_temp.titles() like '%Secret%', 'a friend sees the title of a review shared with them');
select pg_temp.login('d');
select pg_temp.check(pg_temp.titles() not like '%Secret%', 'someone it is not shared with does not');
select pg_temp.login('e');
select pg_temp.check(pg_temp.titles() not like '%Secret%', 'a child never sees a title over their limit');
select pg_temp.check(not exists (select 1 from people where name = 'Hidden Author'), 'or its author');

-- ---------- shelf order ----------
select pg_temp.login('b');
insert into playlists (id, user_id, name, scope) values ('60000000-0000-0000-0043-000000000001', pg_temp.uid('b'), 'Shelf', 'friends');
insert into playlist_items values ('60000000-0000-0000-0043-000000000001', pg_temp.book(1), 0);
insert into playlist_items values ('60000000-0000-0000-0043-000000000001', pg_temp.book(2), 0);
insert into playlist_items values ('60000000-0000-0000-0043-000000000001', pg_temp.book(3), 0);
select pg_temp.check(pg_temp.order_of('60000000-0000-0000-0043-000000000001') = '123', 'books go to the end');
delete from playlist_items where playlist_id = '60000000-0000-0000-0043-000000000001' and book_id = pg_temp.book(2);
insert into playlist_items values ('60000000-0000-0000-0043-000000000001', pg_temp.book(2), 1);
select pg_temp.check((select count(distinct ordinal) = 3 from playlist_items where playlist_id = '60000000-0000-0000-0043-000000000001'),
  'no two share a place');
select reorder_playlist('60000000-0000-0000-0043-000000000001', array[pg_temp.book(2), pg_temp.book(3)]);
select pg_temp.check(pg_temp.order_of('60000000-0000-0000-0043-000000000001') = '231', 'the order given, then the rest');
select pg_temp.login('c');
select pg_temp.check(pg_temp.order_of('60000000-0000-0000-0043-000000000001') = '23', 'a friend sees only what they may read');
select pg_temp.denied($q$ select reorder_playlist('60000000-0000-0000-0043-000000000001', array[pg_temp.book(3)]) $q$,
  'and cannot reorder it');

-- ---------- to be read ----------
select pg_temp.login('d');
select to_be_read(pg_temp.book(2));
select to_be_read(pg_temp.book(3), true, true);
select to_be_read(pg_temp.book(3));
select pg_temp.check((select count(*) = 1 from playlists where user_id = pg_temp.uid('d') and kind = 'tbr' and scope = 'private'),
  'one private list each');
select pg_temp.check((select pg_temp.order_of(id) = '32' from playlists where user_id = pg_temp.uid('d') and kind = 'tbr'),
  'put on top');
select pg_temp.denied('select to_be_read(pg_temp.book(1))', 'only books I may read');
select pg_temp.denied($q$ update playlists set kind = 'shelf' where user_id = pg_temp.uid('d') $q$, 'the mark cannot be changed');
select save_progress(pg_temp.book(2), 'audio', 10, now() - interval '1 hour', 100);
select pg_temp.check((select count(*) = 2 from playlist_items), 'starting keeps it on the list');
select set_finished(pg_temp.book(2));
select pg_temp.check((select finished_at is not null from progress where user_id = pg_temp.uid('d')), 'marked finished');
select pg_temp.check((select pg_temp.order_of(id) = '3' from playlists where user_id = pg_temp.uid('d') and kind = 'tbr'),
  'finishing takes it off');
select set_finished(pg_temp.book(2), false);
select pg_temp.check((select finished_at is null and percent = 10 from progress where user_id = pg_temp.uid('d')),
  'not finished keeps a half-read place');
select start_over(pg_temp.book(2));
select pg_temp.check((select percent = 0 and position_ms = 0 and finished_at is null from progress where user_id = pg_temp.uid('d')),
  'start over');
select set_finished(pg_temp.book(3));
select pg_temp.check((select count(*) = 0 from playlist_items), 'finished with no progress yet');
select to_be_read(pg_temp.book(3), false);

-- ---------- a circle's finish date ----------
select pg_temp.login('b');
insert into groups (id, name, owner_id) values ('30000000-0000-0000-0043-000000000001', 'Club', pg_temp.uid('b'));
insert into group_books (group_id, work_id)
  select '30000000-0000-0000-0043-000000000001', work_id from books where id = pg_temp.book(2);
update group_books set ends_on = current_date + 30 where group_id = '30000000-0000-0000-0043-000000000001';
select pg_temp.check((select ends_on is not null from group_books where group_id = '30000000-0000-0000-0043-000000000001'),
  'the owner sets a finish date');
reset role;

-- ---------- sign-up check (045) ----------
insert into invites (code_hash, created_by) values (sha256(convert_to('letmein', 'utf8')), pg_temp.uid('b'));
select pg_temp.check(hook_before_user_created('{"user":{"app_metadata":{"provider":"email"},"user_metadata":{"invite":"letmein"}}}') = '{}'::jsonb,
  'an invite may make an account');
select pg_temp.check(hook_before_user_created('{"user":{"app_metadata":{"provider":"email"},"user_metadata":{}}}') ? 'error',
  'an email without one may not');
select pg_temp.check(hook_before_user_created('{"user":{"app_metadata":{"provider":"google"},"user_metadata":{}}}') = '{}'::jsonb,
  'Google sign-in is left alone');
set role authenticated;
select pg_temp.denied($q$ select hook_before_user_created('{}') $q$, 'members cannot call the hook');
reset role;

-- ---------- the admin page (046) ----------
set role authenticated;
select pg_temp.login('d');
select pg_temp.denied($q$ select admin_books_by_id(array[pg_temp.book(1)]) $q$, 'only an admin looks a book up');
select pg_temp.denied($q$ select private.admin_book(pg_temp.book(1)) $q$, 'not even by the helper');
select pg_temp.denied($q$ select admin_create_invite('x') $q$, 'or notes an invite');
select pg_temp.login('a');
select pg_temp.check(admin_books_by_id(array[pg_temp.book(2)]) -> 0 -> 'folders' = '["l"]'::jsonb, 'with where its files are');
select pg_temp.check(admin_books('Secret') -> 0 ->> 'title' = 'Secret adult book', 'searching still works');
select length(admin_create_invite('For Sam')) \gset
select pg_temp.check(admin_invites() -> 0 ->> 'note' = 'For Sam', 'an invite keeps its note');
select pg_temp.check((admin_settings() ->> 'backups_on') = 'false', 'backups start off');
select admin_save_settings('{"backups_on": true}');
select pg_temp.check((admin_settings() ->> 'backups_on') = 'true', 'an admin turns them on');
select admin_save_settings('{"backups_on": false}');
reset role;

-- ---------- wishes for books found elsewhere (064) ----------
create function pg_temp.invalid(q text, what text) returns void language plpgsql as $$
begin
  begin execute q; exception when check_violation then raise notice 'ok: %', what; return; end;
  raise exception 'FAILED: %', what;
end $$;
set role authenticated;
select pg_temp.login('d');
insert into wishlist_items (user_id, title, author, format, formats, isbn, ref, year, cover)
  values (auth.uid(), 'Found', 'An Author', 'print', '{paperback,hardcover}', '9780000000002', 'OL9W', 1999, 'https://covers.openlibrary.org/b/id/1-L.jpg');
select pg_temp.invalid($q$ insert into wishlist_items (user_id, title, format, cover) values (auth.uid(), 'x', 'ebook', 'https://evil.example/x.jpg') $q$,
  'a cover comes only from where books are looked up');
select pg_temp.invalid($q$ insert into wishlist_items (user_id, title, format, cover) values (auth.uid(), 'x', 'ebook', 'https://covers.openlibrary.org@evil.example/x.jpg') $q$,
  'nor from an address dressed up as one');
select pg_temp.invalid($q$ insert into wishlist_items (user_id, title, format, formats) values (auth.uid(), 'x', 'ebook', '{scroll}') $q$, 'formats are the known ones');
update wishlist_items set got_at = now() where title = 'Found';
select pg_temp.check((select formats = '{paperback,hardcover}' and ref = 'OL9W' from wishlist_items where title = 'Found'), 'ticking it keeps the rest');
-- what an app from before this sends
update wishlist_items set title = 'Found', author = 'An Author', format = 'ebook' where title = 'Found';
select pg_temp.check((select formats is null and isbn is null and ref = 'OL9W' from wishlist_items where title = 'Found'), 'another format drops the forms chosen before');
update wishlist_items set title = 'Another' where title = 'Found';
select pg_temp.check((select ref is null and cover is null and year is null from wishlist_items where title = 'Another'), 'another title drops the book it was');
delete from wishlist_items where title = 'Another';
reset role;
