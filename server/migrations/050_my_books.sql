-- The whole book list in one call. Read table by table, the access rules ask "may this person
-- see this book?" again for every author, series, file and tag row: seconds for a small
-- library. This asks once per book, with the same rule, and gives back the same shape.
create function my_books() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  if not private.mfa_ok() then     -- what require_mfa does for the tables
    return '[]';
  end if;
  return (
    with mine as materialized (
      select k.* from public.books k
       where k.deleted_at is null and (k.owner_id = auth.uid() or private.can_read_book(k.id)))
    select coalesce(jsonb_agg(jsonb_build_object(
      'id', k.id, 'work_id', k.work_id, 'owner_id', k.owner_id, 'title', k.title,
      'duration_ms', k.duration_ms, 'audience', k.audience, 'spice', k.spice, 'created_at', k.created_at,
      'book_people', (select coalesce(jsonb_agg(jsonb_build_object('role', bp.role,
          'people', jsonb_build_object('name', p.name)) order by bp.ordinal), '[]')
        from public.book_people bp join public.people p on p.id = bp.person_id where bp.book_id = k.id),
      'book_series', (select coalesce(jsonb_agg(jsonb_build_object('sequence', bs.sequence,
          'series', jsonb_build_object('name', s.name)) order by s.name), '[]')
        from public.book_series bs join public.series s on s.id = bs.series_id where bs.book_id = k.id),
      'media_files', (select coalesce(jsonb_agg(jsonb_build_object('kind', m.kind, 'mime_type', m.mime_type)
          order by m.kind, m.ordinal), '[]')
        from public.media_files m where m.book_id = k.id),
      'book_tags', (select coalesce(jsonb_agg(jsonb_build_object('tag', t.tag) order by t.tag), '[]')
        from public.book_tags t where t.book_id = k.id)
    ) order by k.title, k.id), '[]')
    from mine k);
end $$;
revoke execute on function my_books() from public, anon;
grant execute on function my_books() to authenticated, service_role;
