-- Where one story is held twice in the same format, one copy can be the main one. Whoever may
-- open several of them is shown that one; whoever may open only another is shown theirs.
alter table books add column preferred_at timestamptz;   -- the latest chosen wins

create function set_main_copy(p_book uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if auth.uid() is null or not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  update public.books set preferred_at = now()
   where id = p_book and deleted_at is null and (owner_id = auth.uid() or private.is_staff());
  if not found then raise exception 'not allowed' using errcode = '42501'; end if;
end $$;
revoke execute on function set_main_copy(uuid) from public, anon;
grant execute on function set_main_copy(uuid) to authenticated, service_role;

-- an admin may join or separate copies for the whole library, so that two members' uploads of
-- one book count as one
create or replace function private.move_paper(p_book uuid, p_work uuid) returns void
language plpgsql security definer set search_path = '' as $$
declare w uuid := p_work;
begin
  if not exists (select 1 from public.books where id = p_book and (owner_id = auth.uid() or private.is_staff())) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  if w is null then
    insert into public.works (title) select title from public.books where id = p_book returning id into w;
  end if;
  update public.books set work_id = w where id = p_book;
  -- the triggers copy the new work onto these
  update public.progress set updated_at = updated_at where book_id = p_book;
  update public.bookmarks set note = note where book_id = p_book;
end $$;

create or replace function my_books() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  if not private.mfa_ok() then     -- what require_mfa does for the tables
    return '[]';
  end if;
  return (
    with mine as materialized (
      select k.* from public.books k
       where k.deleted_at is null and not k.is_paper and (k.owner_id = auth.uid() or private.can_read_book(k.id)))
    select coalesce(jsonb_agg(jsonb_build_object(
      'id', k.id, 'work_id', k.work_id, 'owner_id', k.owner_id, 'title', k.title,
      'duration_ms', k.duration_ms, 'page_count', k.page_count, 'page_estimate', k.page_estimate, 'audience', k.audience, 'spice', k.spice, 'created_at', k.created_at, 'preferred_at', k.preferred_at,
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

create or replace function my_paper_books() returns jsonb
language sql stable security definer set search_path = '' as $$
  select coalesce(jsonb_agg(jsonb_build_object(
      'id', k.id, 'work_id', k.work_id, 'owner_id', k.owner_id, 'title', k.title, 'is_paper', true,
      'page_count', k.page_count, 'isbn', k.isbn, 'audience', k.audience, 'spice', k.spice, 'created_at', k.created_at, 'preferred_at', k.preferred_at,
      'book_people', (select coalesce(jsonb_agg(jsonb_build_object('role', bp.role,
          'people', jsonb_build_object('name', p.name)) order by bp.ordinal), '[]')
        from public.book_people bp join public.people p on p.id = bp.person_id where bp.book_id = k.id),
      'book_series', (select coalesce(jsonb_agg(jsonb_build_object('sequence', bs.sequence,
          'series', jsonb_build_object('name', s.name)) order by s.name), '[]')
        from public.book_series bs join public.series s on s.id = bs.series_id where bs.book_id = k.id),
      'media_files', '[]'::jsonb,
      'book_tags', (select coalesce(jsonb_agg(jsonb_build_object('tag', t.tag) order by t.tag), '[]')
        from public.book_tags t where t.book_id = k.id)
    ) order by k.title, k.id), '[]')
    from public.books k
   where k.owner_id = auth.uid() and k.is_paper and k.deleted_at is null and private.mfa_ok()
$$;
