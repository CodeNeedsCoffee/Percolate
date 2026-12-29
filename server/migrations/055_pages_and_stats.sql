-- Pages, and a choice of stats to show off.

-- page_count is what the owner says; page_estimate is what a reader worked out from the ebook.
alter table books
  add column page_count    int check (page_count between 1 and 100000),
  add column page_estimate int check (page_estimate between 1 and 100000);
grant update (page_count) on books to authenticated;

-- an audiobook with neither is taken as about 31 pages an hour (155 words a minute, 300 a page)
create function private.pages(b public.books) returns int
language sql immutable set search_path = '' as $$
  select coalesce(b.page_count, b.page_estimate, nullif(round(b.duration_ms / 3600000.0 * 31), 0)::int)
$$;

create function set_page_estimate(p_book uuid, p_pages int) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if not private.mfa_ok() or not private.can_read_book(p_book) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  update public.books set page_estimate = p_pages
   where id = p_book and page_estimate is null and p_pages between 1 and 100000;
end $$;
revoke execute on function set_page_estimate(uuid, int) from public, anon;
grant execute on function set_page_estimate(uuid, int) to authenticated, service_role;

alter table profiles
  add column stat_picks text[] not null default '{time,pages,finished}'
    check (cardinality(stat_picks) <= 3 and stat_picks <@ array['time', 'pages', 'finished', 'finished_all',
                                  'streak', 'best_streak', 'days', 'per_day', 'authors', 'longest']),
  add column stat_range text not null default 'year' check (stat_range in ('7', '30', '90', 'year', 'all'));

-- p_range looks at another stretch than the one on the page
drop function profile_card(uuid);
create function profile_card(p_user uuid, p_utc_offset_minutes int default 0, p_range text default null)
returns jsonb
language plpgsql stable security definer set search_path = '' as $$
declare
  p public.profiles; shared public.share_scope; counts boolean; span text; since timestamptz;
  shift interval := make_interval(mins => p_utc_offset_minutes);
  today date; stats jsonb;
begin
  if not private.mfa_ok() or not private.can_see_profile(p_user) then return null; end if;
  select * into p from public.profiles where id = p_user;
  if p.id is null then return null; end if;
  select share_stats into shared from public.privacy_settings where user_id = p_user;
  counts := p_user = auth.uid() or (
    not private.blocked_with(p_user)
    and private.approved(auth.uid(), p_user) and private.approved(p_user, auth.uid())
    and (shared = 'public' or (shared = 'friends' and private.is_friend(p_user))));
  span := coalesce(p_range, p.stat_range);
  today := (now() at time zone 'UTC' + shift)::date;
  since := case span
    when 'all' then '-infinity'::timestamptz
    when 'year' then (date_trunc('year', today::timestamp) - shift) at time zone 'UTC'
    else ((today - (span::int - 1))::timestamp - shift) at time zone 'UTC' end;

  if counts then
    with sat as (
      select (started_at at time zone 'UTC' + shift)::date as day, started_at, listened_ms
        from public.listening_sessions where user_id = p_user
    ), days as (
      select day, sum(listened_ms) as ms, bool_or(started_at >= since) as inside
        from sat group by day having sum(listened_ms) >= 60000
    ), runs as (
      select count(*) as length, max(day) as last
        from (select day, day - (row_number() over (order by day))::int as run from days) r group by run
    ), done as (
      select distinct on (coalesce(g.work_id, g.book_id)) g.book_id, private.pages(b) as pages
        from public.progress g join public.books b on b.id = g.book_id
       where g.user_id = p_user and g.finished_at >= since
       order by coalesce(g.work_id, g.book_id), private.pages(b) desc nulls last
    ), moved as (
      -- how far each story got inside the stretch, so a book begun before it counts only in part
      select coalesce(g.work_id, g.book_id) as story,
             max(private.pages(b) * greatest(0,
               case when g.finished_at is not null then 100 else g.percent end
               - coalesce((select h.percent from public.progress_history h
                            where h.user_id = p_user and h.book_id = g.book_id and h.recorded_at < since
                            order by h.recorded_at desc limit 1), 0)) / 100) as pages
        from public.progress g join public.books b on b.id = g.book_id
       where g.user_id = p_user and coalesce(g.finished_at, g.recorded_at) >= since
       group by 1
    ), time_in as (
      select coalesce(sum(listened_ms), 0) as ms from sat where started_at >= since
    )
    select jsonb_build_object(
      'time', (select ms from time_in),
      'pages', coalesce((select round(sum(pages)) from moved), 0),
      'finished', (select count(*) from done),
      'finished_all', (select count(distinct coalesce(work_id, book_id)) from public.progress
                        where user_id = p_user and finished_at is not null),
      'streak', coalesce((select length from runs where last >= today - 1 order by last desc limit 1), 0),
      'best_streak', coalesce((select max(length) from runs), 0),
      'days', (select count(*) from days where inside),
      'per_day', coalesce((select ms from time_in) / nullif((select count(*) from days where inside), 0), 0),
      'authors', (select count(distinct bp.person_id) from done join public.book_people bp
                    on bp.book_id = done.book_id and bp.role = 'author'),
      'longest', coalesce((select max(pages) from done), 0))
    into stats;
  end if;

  return jsonb_build_object(
    'username', p.username, 'display_name', p.display_name, 'bio', p.bio,
    'avatar_emoji', p.avatar_emoji, 'avatar_color', p.avatar_color,
    'hidden', to_jsonb(p.profile_hidden), 'joined', p.created_at,
    'picks', to_jsonb(p.stat_picks), 'range', span, 'stats', stats);
end $$;
revoke execute on function profile_card(uuid, int, text) from public, anon;
grant execute on function profile_card(uuid, int, text) to authenticated, service_role;
