-- The root account (067). Uses its own users: a = admin, b = member, e = another admin.
\set ON_ERROR_STOP on
insert into auth.users (id) select ('00000000-0000-0000-0067-00000000000'||x)::uuid from unnest(array['a','b','e']) x;
insert into profiles (id, username, display_name)
  select ('00000000-0000-0000-0067-00000000000'||x)::uuid, 'root_'||x, 'root '||x from unnest(array['a','b','e']) x;
delete from private.staff;
create function pg_temp.uid(who text) returns uuid language sql as $$ select ('00000000-0000-0000-0067-00000000000'||who)::uuid $$;
insert into private.staff values (pg_temp.uid('a')), (pg_temp.uid('e'));
insert into wishlist_items (user_id, title, format, scope) values
  (pg_temp.uid('b'), 'A private wish', 'audiobook', 'private'), (pg_temp.uid('a'), 'My own wish', 'ebook', 'private');
insert into wishlist_items (user_id, title, format, got_at) values (pg_temp.uid('b'), 'Got already', 'ebook', now());

create function pg_temp.login(who text, page text default 'admin') returns void language sql as $$
  select set_config('request.jwt.claims', json_build_object('sub', pg_temp.uid(who), 'aal', 'aal2', 'role', 'authenticated')::text, false),
         set_config('request.headers', case when page = '' then '' else json_build_object('x-percolate-page', page)::text end, false) $$;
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
create function pg_temp.has(title text) returns boolean language sql as $$
  select exists (select 1 from jsonb_array_elements(public.admin_wishes()) w where w ->> 'title' = title) $$;
grant execute on all functions in schema pg_temp to authenticated;

set role authenticated;
select pg_temp.login('b');
select pg_temp.fails($q$select admin_set_root(auth.uid(), true)$q$, '42501', 'a member cannot become root');
select pg_temp.fails('select admin_roots()', '42501', 'a member is not told who root is');
select pg_temp.login('a', '');
select pg_temp.check((select array_agg(title) from wishlist_items where title in ('My own wish', 'A private wish')) = '{My own wish}', 'an admin reads their own things in an app, and no one else''s');
select pg_temp.check(jsonb_array_length(admin_members()) > 0, 'an ordinary admin needs no page');
select pg_temp.login('a');
select pg_temp.fails('select admin_wishes()', '42501', 'an admin who is not root cannot see wishes');
select pg_temp.fails($q$select admin_set_root(pg_temp.uid('b'), true)$q$, '22023', 'root has to be an admin');
select admin_set_root(auth.uid(), true);
select pg_temp.check(admin_roots() = jsonb_build_array(auth.uid()), 'an admin makes the first root');

select pg_temp.check(pg_temp.has('A private wish') and not pg_temp.has('Got already'), 'root sees a private wish, and none already got');
select pg_temp.check(jsonb_array_length(admin_members()) > 0, 'root is still an admin');
select pg_temp.check((select count(*) from wishlist_items where user_id = pg_temp.uid('b')) = 0, 'and reads wishes no other way');
select pg_temp.login('a', '');
select pg_temp.check((select count(*) from wishlist_items) = 0 and (select count(*) from profiles) = 0, 'root reads nothing in an app');
select pg_temp.fails('select admin_members()', '42501', 'root is no admin in an app');
select pg_temp.fails('select admin_wishes()', '42501', 'root sees no wishes in an app');
select pg_temp.login('a', 'steeped');
select pg_temp.fails('select admin_members()', '42501', 'nor under another page''s name');

select pg_temp.login('e');
select pg_temp.fails('select admin_wishes()', '42501', 'naming the page gives another admin nothing');
select pg_temp.fails($q$select admin_set_root(auth.uid(), true)$q$, '42501', 'another admin cannot join root');
select pg_temp.fails($q$select admin_set_root(pg_temp.uid('a'), false)$q$, '42501', 'or take it away');
select pg_temp.fails($q$select admin_set_admin(pg_temp.uid('a'), false)$q$, '42501', 'or remove the root as an admin');
select pg_temp.login('a');
select admin_set_root(auth.uid(), false);
select pg_temp.login('a', '');
select pg_temp.check(exists (select 1 from wishlist_items where title = 'My own wish'), 'no longer root, the account works in the apps again with its things');
select pg_temp.login('a');
select admin_set_root(auth.uid(), true);
reset role;
select set_config('request.jwt.claims', '', false), set_config('request.headers', '', false);
delete from private.staff where root;
select pg_temp.check(not exists (select 1 from private.staff where root), 'the server itself can remove one');
