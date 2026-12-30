-- A circle reads one story together, whatever each member holds it as: audio, ebook or paper.
\set ON_ERROR_STOP on
insert into auth.users (id) select ('00000000-0000-0000-0064-00000000000'||x)::uuid from unnest(array['a','b','c']) x;
insert into profiles (id, username, display_name)
  select ('00000000-0000-0000-0064-00000000000'||x)::uuid, 'c_'||x||x, x from unnest(array['a','b','c']) x;
insert into books (id, owner_id, title) values
  ('20000000-0000-0000-0064-000000000001','00000000-0000-0000-0064-00000000000a','Circle Story'),
  ('20000000-0000-0000-0064-000000000002','00000000-0000-0000-0064-00000000000b','Circle Story (screen)');
-- the second member's ebook under another name, joined to the same story
update books set work_id = (select work_id from books where id = '20000000-0000-0000-0064-000000000001')
 where id = '20000000-0000-0000-0064-000000000002';
insert into books (id, owner_id, title, work_id, is_paper, page_count)
  select '20000000-0000-0000-0064-000000000003','00000000-0000-0000-0064-00000000000c','Circle Story', work_id, true, 400
    from books where id = '20000000-0000-0000-0064-000000000001';
insert into groups (id, name, owner_id) values ('30000000-0000-0000-0064-000000000001','Formats','00000000-0000-0000-0064-00000000000a');
insert into group_members (group_id, user_id) values
  ('30000000-0000-0000-0064-000000000001','00000000-0000-0000-0064-00000000000b'),
  ('30000000-0000-0000-0064-000000000001','00000000-0000-0000-0064-00000000000c');
insert into group_books (group_id, work_id) select '30000000-0000-0000-0064-000000000001', work_id from books
  where id = '20000000-0000-0000-0064-000000000001';
select set_config('test.work', (select work_id::text from books where id = '20000000-0000-0000-0064-000000000001'), false);
insert into progress (user_id, book_id, medium, percent, recorded_at) values
  ('00000000-0000-0000-0064-00000000000a','20000000-0000-0000-0064-000000000001','audio', 30, now()),
  ('00000000-0000-0000-0064-00000000000b','20000000-0000-0000-0064-000000000002','ebook', 50, now()),
  ('00000000-0000-0000-0064-00000000000c','20000000-0000-0000-0064-000000000003','paper', 25, now());

create function pg_temp.login(who text) returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub','00000000-0000-0000-0064-00000000000'||who,'aal','aal2','role','authenticated')::text, false) $$;
create function pg_temp.check(ok boolean, what text) returns void language plpgsql as $$
begin if ok is not true then raise exception 'FAILED: %', what; end if; raise notice 'ok: %', what; end $$;
create function pg_temp.seen() returns text language sql as $$
  select string_agg(medium || ' ' || round(percent)::text, ', ' order by medium)
    from places(array[current_setting('test.work')::uuid],
                array(select ('00000000-0000-0000-0064-00000000000'||x)::uuid from unnest(array['a','b','c']) x)) $$;
grant execute on all functions in schema pg_temp to authenticated;

set role authenticated;
select pg_temp.login('a');
select pg_temp.check(pg_temp.seen() = 'audio 30', 'until they share, I see only my own place');
select pg_temp.check(circle_needs_share('30000000-0000-0000-0064-000000000001'), 'the listener is asked to share');
select share_circle_progress('30000000-0000-0000-0064-000000000001');
select pg_temp.login('b');
select pg_temp.check(share_circle_progress('30000000-0000-0000-0064-000000000001') = 1, 'so is the screen reader');
select pg_temp.login('c');
select pg_temp.check(share_circle_progress('30000000-0000-0000-0064-000000000001') = 1, 'and the paper reader');
select pg_temp.check(pg_temp.seen() = 'audio 30, ebook 50, paper 25', 'every format shows in the circle');
select pg_temp.check((select page = 100 and pages = 400 from places(array[current_setting('test.work')::uuid],
  array['00000000-0000-0000-0064-00000000000c'::uuid])), 'a paper place is a page');
select pg_temp.login('a');
select pg_temp.check(pg_temp.seen() = 'audio 30, ebook 50, paper 25', 'for the listener too');
reset role;
