-- Listening and reading totals for the signed-in person, counted in their own time zone.
create function my_stats(p_year int, p_utc_offset_minutes int default 0) returns jsonb
language sql stable security definer set search_path = '' as $$
  with mine as (
    select (started_at at time zone 'UTC' + make_interval(mins => p_utc_offset_minutes))::date as day, listened_ms
      from public.listening_sessions where user_id = auth.uid() and private.mfa_ok()
  )
  select jsonb_build_object(
    'total_ms', coalesce((select sum(listened_ms) from mine), 0),
    'year_ms', coalesce((select sum(listened_ms) from mine where extract(year from day) = p_year), 0),
    -- days with at least a minute of listening, newest first
    'days', coalesce((select jsonb_agg(day order by day desc) from (
               select day from mine group by day having sum(listened_ms) >= 60000 order by day desc limit 1000) d), '[]'),
    'finished', (select count(distinct coalesce(work_id, book_id)) from public.progress
                  where user_id = auth.uid() and private.mfa_ok()
                    and extract(year from finished_at at time zone 'UTC' + make_interval(mins => p_utc_offset_minutes)) = p_year),
    'goal', (select books from public.reading_goals where user_id = auth.uid() and year = p_year and private.mfa_ok()))
$$;
revoke execute on function my_stats(int, int) from public, anon;
grant execute on function my_stats(int, int) to authenticated, service_role;
