-- Publish year, circle counts, listening now and problem reports (042). Uses its own users.
\set ON_ERROR_STOP on
-- a = admin, b = sharer, c = friend, d = stranger, e = limited child
insert into auth.users (id) select ('00000000-0000-0000-0042-00000000000'||x)::uuid from unnest(array['a','b','c','d','e']) x;
insert into profiles (id, username, display_name)
  select ('00000000-0000-0000-0042-00000000000'||x)::uuid, 'f_'||x||x, x from unnest(array['a','b','c','d','e']) x;
insert into private.staff values ('00000000-0000-0000-0042-00000000000a');
insert into books (id, owner_id, title, visibility) values
  ('20000000-0000-0000-0042-000000000001','00000000-0000-0000-0042-00000000000b','Shared','public');
insert into friendships (user_a, user_b, requested_by, accepted_at) values
 ('00000000-0000-0000-0042-00000000000b','00000000-0000-0000-0042-00000000000c','00000000-0000-0000-0042-00000000000b', now()),
 ('00000000-0000-0000-0042-00000000000b','00000000-0000-0000-0042-00000000000e','00000000-0000-0000-0042-00000000000b', now());
insert into account_limits (user_id, guardian_id) values
 ('00000000-0000-0000-0042-00000000000e','00000000-0000-0000-0042-00000000000a');
insert into groups (id, name, owner_id) values ('30000000-0000-0000-0042-000000000001','Club','00000000-0000-0000-0042-00000000000b');
insert into group_members (group_id, user_id, joined_at)
  select '30000000-0000-0000-0042-000000000001', ('00000000-0000-0000-0042-00000000000'||x)::uuid, now() - interval '1 day'
    from unnest(array['b','c']) x
  on conflict (group_id, user_id) do update set joined_at = excluded.joined_at;

create function pg_temp.uid(who text) returns uuid language sql as $$ select ('00000000-0000-0000-0042-00000000000'||who)::uuid $$;
create function pg_temp.login(who text, level text default 'aal2') returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub','00000000-0000-0000-0042-00000000000'||who,'aal',level,'role','authenticated')::text, false) $$;
create function pg_temp.check(ok boolean, what text) returns void language plpgsql as $$
begin if ok is not true then raise exception 'FAILED: %', what; end if; raise notice 'ok: %', what; end $$;
create function pg_temp.denied(q text, what text) returns void language plpgsql as $$
begin
  begin execute q; exception when insufficient_privilege then raise notice 'ok: %', what; return; end;
  raise exception 'FAILED: %', what;
end $$;
grant execute on all functions in schema pg_temp to authenticated, anon;

set role authenticated;

-- ---------- circle counts ----------
select pg_temp.login('b');
insert into group_posts (group_id, author_id, body) values
  ('30000000-0000-0000-0042-000000000001', pg_temp.uid('b'), 'one'),
  ('30000000-0000-0000-0042-000000000001', pg_temp.uid('b'), 'two');
select pg_temp.check((select count(*) = 0 from circle_new_posts()), 'my own posts are not new to me');
select pg_temp.login('c');
select pg_temp.check((select posts = 2 from circle_new_posts()), 'a member counts posts since joining');
select see_circle('30000000-0000-0000-0042-000000000001');
select pg_temp.check((select count(*) = 0 from circle_new_posts()), 'opening the circle clears the count');
select pg_temp.login('d');
select pg_temp.denied($q$ select see_circle('30000000-0000-0000-0042-000000000001') $q$, 'an outsider cannot mark a circle');

-- ---------- listening now ----------
select pg_temp.login('b');
select listening_beat('20000000-0000-0000-0042-000000000001', 1000);
select pg_temp.login('c');
select pg_temp.check((select count(*) = 0 from friends_listening()), 'nothing is shared until chosen');
select pg_temp.denied('select * from listening_now', 'the table itself is closed');
select pg_temp.login('b');
insert into privacy_settings (user_id, share_listening) values (pg_temp.uid('b'), true)
  on conflict (user_id) do update set share_listening = true;
select pg_temp.check(listening_beat('20000000-0000-0000-0042-000000000001', 1000) is null, 'nobody has joined yet');
select pg_temp.login('d');
select pg_temp.check((select count(*) = 0 from friends_listening()), 'a stranger sees nothing');
select pg_temp.denied($q$ select * from join_listener('00000000-0000-0000-0042-00000000000b') $q$, 'a stranger cannot join');
select pg_temp.login('e');
select pg_temp.check((select count(*) = 0 from friends_listening()), 'a limited account needs the contact approved');
select pg_temp.login('c');
select pg_temp.check((select title = 'Shared' from friends_listening()), 'a friend sees it');
select pg_temp.check((select book = '20000000-0000-0000-0042-000000000001' from join_listener(pg_temp.uid('b'))), 'a friend can join');
select pg_temp.check((select host_id = pg_temp.uid('b') and control = 'host' from jam_sessions), 'the sharer leads');
select pg_temp.login('b');
select pg_temp.check(listening_beat('20000000-0000-0000-0042-000000000001', 2000) = (select id from jam_sessions),
  'the sharer is told of the join');
insert into blocks (blocker, blocked) values (pg_temp.uid('b'), pg_temp.uid('c'));
select pg_temp.login('c');
select pg_temp.check((select count(*) = 0 from friends_listening()), 'a block hides it');
select pg_temp.login('b');
select listening_stop();

-- ---------- problem reports ----------
select pg_temp.login('c');
insert into reports (reporter_id, subject_type, subject_id, reason)
  values (pg_temp.uid('c'), 'problem', '20000000-0000-0000-0042-000000000001', 'Chapter 2 is silent');
select pg_temp.login('a');
select pg_temp.check((select exists (select 1 from jsonb_array_elements(admin_reports()) r
  where r->>'subject_type' = 'problem' and r->>'content' = 'Shared')), 'the admin sees the problem and its book');
do $$ begin
  perform admin_close_report((select id from reports where subject_type = 'problem'), true);
  raise exception 'FAILED: a problem report removed something';
exception when sqlstate '22023' then raise notice 'ok: there is nothing to remove';
end $$;
select admin_close_report((select id from reports where subject_type = 'problem'), false);
select pg_temp.check((select resolved_at is not null from reports where subject_type = 'problem'), 'dismissed');
reset role;

-- ---------- asking by username (051) ----------
set role authenticated;
select pg_temp.login('d');
select request_friend_by_username(' F_AA ');
select request_friend_by_username('nobody_here');
select pg_temp.check((select count(*) = 1 from friendships where requested_by = pg_temp.uid('d') and accepted_at is null),
  'a private person can be asked by name, and an unknown name says nothing');
insert into privacy_settings (user_id, accepts_friend_requests) values (pg_temp.uid('d'), false)
  on conflict (user_id) do update set accepts_friend_requests = false;
select pg_temp.login('c');
select request_friend_by_username('f_dd');
select pg_temp.check((select count(*) = 0 from friendships where requested_by = pg_temp.uid('c') and accepted_at is null),
  'someone not taking requests gets none, and the asker is not told');
reset role;

-- ---------- shelf icons (052) ----------
set role authenticated;
select pg_temp.login('d');
insert into playlists (user_id, name) values (pg_temp.uid('d'), 'Iconic');
update playlists set icon = 'rocket' where name = 'Iconic';
select pg_temp.check((select icon = 'rocket' from playlists where name = 'Iconic'), 'a shelf keeps its icon');
select pg_temp.login('c');
update playlists set icon = 'star' where name = 'Iconic';
reset role;
select pg_temp.check((select icon = 'rocket' from playlists where name = 'Iconic'), 'only its owner changes it');

-- ---------- profile card (053) ----------
-- earlier tests end with a block between these two
delete from blocks where blocker in (pg_temp.uid('b'), pg_temp.uid('c'));
insert into friendships (user_a, user_b, requested_by, accepted_at)
  values (pg_temp.uid('b'), pg_temp.uid('c'), pg_temp.uid('b'), now())
  on conflict (user_a, user_b) do update set accepted_at = now();
set role authenticated;
select pg_temp.login('b');
update profiles set bio = 'Hello', avatar_emoji = '🦊', avatar_color = 3 where id = pg_temp.uid('b');
select pg_temp.check((select profile_card(pg_temp.uid('b'))->'stats' <> 'null'::jsonb), 'I see my own stats');
select pg_temp.login('c');
select pg_temp.check((select profile_card(pg_temp.uid('b'))->>'bio' = 'Hello'), 'a friend reads my bio');
select pg_temp.check((select profile_card(pg_temp.uid('b'))->'stats' = 'null'::jsonb), 'stats start private');
select pg_temp.login('b');
insert into privacy_settings (user_id, share_stats) values (pg_temp.uid('b'), 'friends')
  on conflict (user_id) do update set share_stats = 'friends';
select pg_temp.login('c');
select pg_temp.check((select profile_card(pg_temp.uid('b'))->'stats' <> 'null'::jsonb), 'a friend sees shared stats');
select pg_temp.login('d');
select pg_temp.check((select profile_card(pg_temp.uid('b')) is null), 'a stranger gets no card');
update profiles set bio = 'Hacked' where id = pg_temp.uid('b');
reset role;
select pg_temp.check((select bio = 'Hello' from profiles where id = pg_temp.uid('b')), 'only I write my bio');

-- ---------- the Read shelf (054) ----------
insert into books (id, owner_id, title) values ('00000000-0000-0000-0000-0000000000f4', pg_temp.uid('b'), 'Done with');
insert into book_grants (user_id, book_id) values (pg_temp.uid('c'), '00000000-0000-0000-0000-0000000000f4');
insert into progress (user_id, book_id, medium, percent, recorded_at, finished_at)
  values (pg_temp.uid('b'), '00000000-0000-0000-0000-0000000000f4', 'ebook', 100, now(), now());
set role authenticated;
select pg_temp.login('b');
select pg_temp.check((select count(*) >= 1 from finished_books(pg_temp.uid('b'))), 'I see what I finished');
select pg_temp.login('c');
select pg_temp.check((select count(*) = 0 from finished_books(pg_temp.uid('b'))), 'the Read shelf starts private');
select pg_temp.login('b');
update privacy_settings set read_scope = 'friends' where user_id = pg_temp.uid('b');
select pg_temp.login('c');
select pg_temp.check((select count(*) = 1 from finished_books(pg_temp.uid('b'))
  where book_id = '00000000-0000-0000-0000-0000000000f4'), 'a friend sees a shared Read shelf');
select pg_temp.login('d');
select pg_temp.check((select count(*) = 0 from finished_books(pg_temp.uid('b'))), 'a stranger does not');
insert into playlists (user_id, name, kind, scope) values (pg_temp.uid('d'), 'To be read', 'tbr', 'friends');
select pg_temp.check((select scope = 'friends' from playlists where user_id = pg_temp.uid('d') and kind = 'tbr'),
  'a to-be-read list can be shared before anything is on it');
reset role;

-- ---------- pages and stats (055) ----------
update books set duration_ms = 36000000 where id = '00000000-0000-0000-0000-0000000000f4';
set role authenticated;
select pg_temp.login('b');
select pg_temp.check((select (profile_card(pg_temp.uid('b'))->'stats'->>'pages')::int >= 310),
  'ten hours of audio counts as about 310 pages');
update books set page_count = 400 where id = '00000000-0000-0000-0000-0000000000f4';
select pg_temp.check((select (profile_card(pg_temp.uid('b'), 0, 'all')->'stats'->>'longest')::int = 400),
  'the owner''s page count wins');
insert into listening_sessions (id, user_id, book_id, started_at, listened_ms) values
  (gen_random_uuid(), pg_temp.uid('b'), '00000000-0000-0000-0000-0000000000f4', now(), 120000),
  (gen_random_uuid(), pg_temp.uid('b'), '00000000-0000-0000-0000-0000000000f4', now() - interval '40 days', 600000);
select pg_temp.check((select (profile_card(pg_temp.uid('b'), 0, '7')->'stats'->>'time')::bigint <
  (profile_card(pg_temp.uid('b'), 0, '90')->'stats'->>'time')::bigint), 'a shorter stretch holds less time');
select pg_temp.check((select (profile_card(pg_temp.uid('b'))->'stats'->>'streak')::int >= 1), 'today keeps a streak');
update profiles set stat_picks = '{streak,pages,authors}', stat_range = '30' where id = pg_temp.uid('b');
select pg_temp.check((select profile_card(pg_temp.uid('b'))->>'range' = '30'), 'the chosen stretch is kept');
select pg_temp.login('c');
select set_page_estimate('00000000-0000-0000-0000-0000000000f4', 250);
select set_page_estimate('00000000-0000-0000-0000-0000000000f4', 999);
reset role;
select pg_temp.check((select page_estimate = 250 from books where id = '00000000-0000-0000-0000-0000000000f4'),
  'the first estimate stays');

-- ---------- asking friends into a circle (057) ----------
insert into groups (id, name, owner_id) values ('30000000-0000-0000-0042-000000000057','Invite club', pg_temp.uid('b'));
insert into friendships (user_a, user_b, requested_by, accepted_at)
  values (least(pg_temp.uid('b'), pg_temp.uid('c')), greatest(pg_temp.uid('b'), pg_temp.uid('c')), pg_temp.uid('b'), now())
  on conflict (user_a, user_b) do update set accepted_at = now();
insert into approved_contacts (user_id, contact_id) values (pg_temp.uid('e'), pg_temp.uid('b')) on conflict do nothing;
insert into friendships (user_a, user_b, requested_by, accepted_at)
  values (least(pg_temp.uid('b'), pg_temp.uid('e')), greatest(pg_temp.uid('b'), pg_temp.uid('e')), pg_temp.uid('b'), now())
  on conflict do nothing;
set role authenticated;
select pg_temp.login('b');
select pg_temp.check((select count(*) = 1 from circle_friends('30000000-0000-0000-0042-000000000057')
  where user_id = pg_temp.uid('c') and not member and not asked), 'the owner sees a friend to ask');
select pg_temp.denied($q$ select ask_to_circle('30000000-0000-0000-0042-000000000057', array[pg_temp.uid('d')]) $q$, 'only friends can be asked');
select pg_temp.check((select ask_to_circle('30000000-0000-0000-0042-000000000057', array[pg_temp.uid('c'), pg_temp.uid('e')]) = 2), 'two friends are asked');
select pg_temp.check((select ask_to_circle('30000000-0000-0000-0042-000000000057', array[pg_temp.uid('c')]) = 0), 'asking again does nothing');
select pg_temp.denied('select * from group_asks', 'the invites table is closed');
select pg_temp.login('c');
select pg_temp.denied($q$ select * from circle_friends('30000000-0000-0000-0042-000000000057') $q$, 'only the owner picks friends');
select pg_temp.check((select count(*) = 1 from my_circle_asks() where circle = 'Invite club' and name = 'b'), 'the friend sees who asked');
select pg_temp.login('d');
select pg_temp.denied($q$ select answer_circle_ask('30000000-0000-0000-0042-000000000057', true) $q$, 'nobody joins uninvited');
select pg_temp.login('e');
select pg_temp.denied($q$ select answer_circle_ask('30000000-0000-0000-0042-000000000057', true) $q$, 'a limited account still needs its guardian');
select pg_temp.check((select count(*) = 1 from my_circle_asks()), 'and its invite stays');
select answer_circle_ask('30000000-0000-0000-0042-000000000057', false);
select pg_temp.check((select count(*) = 0 from my_circle_asks()), 'declining clears it');
select pg_temp.login('c');
select answer_circle_ask('30000000-0000-0000-0042-000000000057', true);
select pg_temp.check((select count(*) = 0 from my_circle_asks()), 'accepting clears it');
reset role;
select pg_temp.check((select count(*) = 1 from group_members where group_id = '30000000-0000-0000-0042-000000000057' and user_id = pg_temp.uid('c')), 'and the friend is in');
select pg_temp.check((select count(*) = 1 from notifications where user_id = pg_temp.uid('b') and event = 'circle.joined'), 'the owner hears back');
select pg_temp.check((select count(*) = 1 from notifications where user_id = pg_temp.uid('c') and event = 'circle.invite' and data ->> 'circle' = 'Invite club'), 'the friend was told once');

-- ---------- places and the nudge to share (058) ----------
reset role;
insert into works (id, title) values ('40000000-0000-0000-0042-000000000058','Nudge book');
insert into books (id, owner_id, title, work_id, duration_ms) values
  ('20000000-0000-0000-0042-000000000058','00000000-0000-0000-0042-00000000000c','Nudge book','40000000-0000-0000-0042-000000000058', 7200000);
insert into progress (user_id, book_id, medium, position_ms, percent, recorded_at) values
  ('00000000-0000-0000-0042-00000000000c','20000000-0000-0000-0042-000000000058','audio', 3600000, 50, now());
delete from notifications where event = 'circle.share';
select pg_temp.login('b');  -- the one who picks the book
delete from group_books where group_id = '30000000-0000-0000-0042-000000000001';
insert into group_books (group_id, work_id) values ('30000000-0000-0000-0042-000000000001','40000000-0000-0000-0042-000000000058');
select pg_temp.check((select count(*) = 1 from notifications where user_id = pg_temp.uid('c') and event = 'circle.share'
  and data ->> 'title' = 'Nudge book'), 'a member not sharing is reminded');
set role authenticated;
select pg_temp.login('b');
select pg_temp.check((select count(*) = 0 from places(array['40000000-0000-0000-0042-000000000058']::uuid[], array[pg_temp.uid('c')])), 'an unshared place stays hidden');
select pg_temp.login('d');
select pg_temp.check((select not circle_needs_share('30000000-0000-0000-0042-000000000001')), 'an outsider is not asked');
select pg_temp.denied($q$ select share_circle_progress('30000000-0000-0000-0042-000000000001') $q$, 'an outsider cannot share into a circle');
select pg_temp.login('c');
select pg_temp.check((select circle_needs_share('30000000-0000-0000-0042-000000000001')), 'the circle screen asks too');
select pg_temp.check((select share_circle_progress('30000000-0000-0000-0042-000000000001') = 1), 'one tap shares');
select pg_temp.check((select not circle_needs_share('30000000-0000-0000-0042-000000000001')), 'and the asking stops');
select pg_temp.login('b');
select pg_temp.check((select count(*) = 1 from places(array['40000000-0000-0000-0042-000000000058']::uuid[], array[pg_temp.uid('c')])
  where position_ms = 3600000 and duration_ms = 7200000 and percent = 50 and medium = 'audio'), 'the circle sees how far in');
reset role;

-- ---------- several books in a circle (059) ----------
insert into works (id, title) values ('40000000-0000-0000-0042-000000000059','Nudge book two');
insert into books (id, owner_id, title, work_id, visibility) values
  ('20000000-0000-0000-0042-000000000059','00000000-0000-0000-0042-00000000000c','Nudge book two','40000000-0000-0000-0042-000000000059','public');
set role authenticated;
select pg_temp.login('b');
insert into group_books (group_id, work_id, position) values ('30000000-0000-0000-0042-000000000001','40000000-0000-0000-0042-000000000059', 1);
select pg_temp.login('c');
select pg_temp.check((select circle_needs_share('30000000-0000-0000-0042-000000000001')), 'a new book in the series is asked about');
select pg_temp.check((select share_circle_progress('30000000-0000-0000-0042-000000000001') = 1), 'sharing covers the rest of the series');
select pg_temp.check((select count(*) = 2 from group_books where group_id = '30000000-0000-0000-0042-000000000001'), 'a circle holds both books');
reset role;

-- ---------- my place shown to all friends (060) ----------
reset role;
delete from progress_shares where user_id = pg_temp.uid('c');
set role authenticated;
select pg_temp.login('c');
insert into progress_friend_shares (user_id, book_id) values (pg_temp.uid('c'), '20000000-0000-0000-0042-000000000058');
select pg_temp.login('b');
select pg_temp.check((select count(*) = 1 from progress where user_id = pg_temp.uid('c') and book_id = '20000000-0000-0000-0042-000000000058'), 'a friend sees the place');
select pg_temp.check((select count(*) = 0 from progress_friend_shares), 'but not my sharing choices');
select pg_temp.login('d');
select pg_temp.check((select count(*) = 0 from progress where user_id = pg_temp.uid('c')), 'a stranger still sees nothing');
reset role;
