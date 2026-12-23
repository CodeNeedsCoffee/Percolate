-- Publish year, new-post counts on circles, friends listening now, and problem reports.

-- ---------- publish year ----------
alter table books add column published_year smallint check (published_year between 1 and 9999);
grant update (published_year) on books to authenticated;

-- ---------- new posts in circles ----------
create table circle_reads (
  user_id  uuid not null references profiles on delete cascade,
  group_id uuid not null references groups on delete cascade,
  seen_at  timestamptz not null default now(),
  primary key (user_id, group_id)
);
alter table circle_reads enable row level security;
revoke all on circle_reads from anon;
revoke truncate, references, trigger on circle_reads from authenticated;
create policy require_mfa on circle_reads as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy own on circle_reads for all to authenticated
  using (user_id = auth.uid()) with check (user_id = auth.uid() and private.is_member(group_id));

-- runs as the caller, so it counts only posts they can see (blocks and limits apply)
create function circle_new_posts() returns table (group_id uuid, posts int)
language sql stable set search_path = '' as $$
  select m.group_id, count(*)::int
    from public.group_members m
    join public.group_posts p on p.group_id = m.group_id and p.author_id <> m.user_id
    left join public.circle_reads r on r.group_id = m.group_id and r.user_id = m.user_id
   where m.user_id = auth.uid() and p.created_at > coalesce(r.seen_at, m.joined_at)
   group by m.group_id
$$;

create function see_circle(p_group uuid) returns void
language sql set search_path = '' as $$
  insert into public.circle_reads (user_id, group_id) values (auth.uid(), p_group)
  on conflict (user_id, group_id) do update set seen_at = now()
$$;

-- ---------- listening now, only for people who choose to share it ----------
alter table privacy_settings add column share_listening boolean not null default false;

-- no policies: only the functions below read or write it
create table listening_now (
  user_id     uuid primary key references profiles on delete cascade,
  book_id     uuid not null references books on delete cascade,
  position_ms bigint not null check (position_ms >= 0),
  rate        numeric not null default 1 check (rate between 0.25 and 4),
  updated_at  timestamptz not null default now()
);
alter table listening_now enable row level security;
revoke all on listening_now from anon, authenticated;

-- Sent while playing. Returns a session a friend has just joined me in, for my app to lead.
create function listening_beat(p_book uuid, p_position_ms bigint, p_rate numeric default 1) returns uuid
language plpgsql security definer set search_path = '' as $$
begin
  if not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  if not exists (select 1 from public.privacy_settings where user_id = auth.uid() and share_listening)
     or not private.own_access(p_book) then          -- a loan is not mine to pass on
    delete from public.listening_now where user_id = auth.uid();
    return null;
  end if;
  insert into public.listening_now (user_id, book_id, position_ms, rate)
  values (auth.uid(), p_book, greatest(p_position_ms, 0), p_rate)
  on conflict (user_id) do update set book_id = excluded.book_id, position_ms = excluded.position_ms,
    rate = excluded.rate, updated_at = now();
  return (select s.id from public.jam_sessions s
    where s.host_id = auth.uid() and s.book_id = p_book and s.ended_at is null
      and exists (select 1 from public.jam_participants p where p.jam_id = s.id
                   and p.user_id <> s.host_id and p.joined_at > now() - interval '2 minutes')
    order by s.anchored_at desc limit 1);
end $$;

create function listening_stop() returns void
language sql security definer set search_path = '' as $$
  delete from public.listening_now where user_id = auth.uid()
$$;

create function friends_listening() returns table (user_id uuid, name text, book_id uuid, title text)
language sql stable security definer set search_path = '' as $$
  select l.user_id, p.display_name, l.book_id, b.title
    from public.listening_now l
    join public.privacy_settings s on s.user_id = l.user_id and s.share_listening
    join public.profiles p on p.id = l.user_id
    join public.books b on b.id = l.book_id
   where private.mfa_ok() and l.updated_at > now() - interval '1 minute'
     and private.is_friend(l.user_id) and not private.blocked_with(l.user_id)
     and private.approved(auth.uid(), l.user_id) and private.approved(l.user_id, auth.uid())
     and private.can_read_book(l.book_id)
   order by p.display_name
$$;

-- joins a friend who shares what they are listening to; they lead
create function join_listener(p_user uuid) returns table (jam uuid, book uuid)
language plpgsql security definer set search_path = '' as $$
declare j uuid; b uuid;
begin
  if not exists (select 1 from public.friends_listening() f where f.user_id = p_user) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  select l.book_id into b from public.listening_now l where l.user_id = p_user;
  select s.id into j from public.jam_sessions s
   where s.host_id = p_user and s.book_id = b and s.ended_at is null
     and s.anchored_at > now() - interval '10 minutes'
   order by s.anchored_at desc limit 1;
  if j is null then
    insert into public.jam_sessions (host_id, book_id, control, playing, position_ms, rate, anchored_at)
    select p_user, b, 'host', true,
           l.position_ms + (extract(epoch from now() - l.updated_at) * 1000 * l.rate)::bigint, l.rate, now()
      from public.listening_now l where l.user_id = p_user
    returning id into j;
    insert into public.jam_participants values (j, p_user, now());
  end if;
  insert into public.jam_participants values (j, auth.uid(), now())
  on conflict (jam_id, user_id) do update set joined_at = now();
  return query select j, b;
end $$;

revoke execute on function circle_new_posts(), see_circle(uuid), listening_beat(uuid, bigint, numeric),
  listening_stop(), friends_listening(), join_listener(uuid) from public, anon;
grant execute on function circle_new_posts(), see_circle(uuid), listening_beat(uuid, bigint, numeric),
  listening_stop(), friends_listening(), join_listener(uuid) to authenticated, service_role;

-- ---------- reporting a problem with a book ----------
-- Unlike a report of the book itself, there is nothing to remove: the admin reads it and dismisses it.
alter table reports drop constraint reports_subject_type_check;
alter table reports add constraint reports_subject_type_check
  check (subject_type in ('review', 'post', 'bookmark', 'profile', 'book', 'plugin', 'problem'));

create or replace function admin_reports() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(x order by x.created_at), '[]') from (
    select r.id, r.subject_type, r.subject_id, r.reason, r.created_at, p.display_name as reporter,
      case r.subject_type
        when 'review'   then (select body from public.reviews where id = r.subject_id)
        when 'post'     then (select body from public.group_posts where id = r.subject_id)
        when 'bookmark' then (select note from public.bookmarks where id = r.subject_id)
        when 'profile'  then (select display_name || ' (@' || username || ')' from public.profiles where id = r.subject_id)
        when 'book'     then (select title from public.books where id = r.subject_id)
        when 'problem'  then (select title from public.books where id = r.subject_id)
        when 'plugin'   then (select name from public.plugins where id = r.subject_id) end as content,
      case r.subject_type
        when 'review'   then (select a.display_name from public.reviews s join public.profiles a on a.id = s.user_id where s.id = r.subject_id)
        when 'post'     then (select a.display_name from public.group_posts s join public.profiles a on a.id = s.author_id where s.id = r.subject_id)
        when 'bookmark' then (select a.display_name from public.bookmarks s join public.profiles a on a.id = s.user_id where s.id = r.subject_id)
        when 'book'     then (select a.display_name from public.books s join public.profiles a on a.id = s.owner_id where s.id = r.subject_id) end as author
    from public.reports r join public.profiles p on p.id = r.reporter_id
    where r.resolved_at is null) x);
end $$;

-- resolves a report, first removing what was reported if asked
create or replace function admin_close_report(p_report uuid, p_remove boolean) returns void
language plpgsql security definer set search_path = '' as $$
declare r public.reports;
begin
  perform private.must_admin();
  select * into r from public.reports where id = p_report;
  if r.id is null then raise exception 'no such report' using errcode = 'P0002'; end if;
  if p_remove then
    case r.subject_type
      when 'review'   then delete from public.reviews where id = r.subject_id;
      when 'post'     then delete from public.group_posts where id = r.subject_id;
      when 'bookmark' then delete from public.bookmarks where id = r.subject_id;
      when 'book'     then update public.books set deleted_at = now() where id = r.subject_id;
      when 'plugin'   then update public.plugins set approved_at = null where id = r.subject_id;
      when 'problem' then raise exception 'there is nothing to remove' using errcode = '22023';
      else raise exception 'disable or remove the member instead' using errcode = '22023';
    end case;
  end if;
  update public.reports set resolved_at = now()
   where subject_type = r.subject_type and subject_id = r.subject_id and (p_remove or id = r.id) and resolved_at is null;
  perform private.audit(case when p_remove then 'report.removed' else 'report.dismissed' end, r.subject_id,
                        jsonb_build_object('type', r.subject_type));
end $$;

