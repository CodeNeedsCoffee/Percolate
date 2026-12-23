-- What the admin page needs: one book by id with where its files are, covers, and a note on
-- an invite so they can be told apart.

create function private.admin_book(p_id uuid) returns jsonb
language sql stable security definer set search_path = '' as $$
  select to_jsonb(x) from (
    select k.id, k.title, k.subtitle, k.description, k.language, k.min_age, k.audience, k.spice, k.isbn, k.asin, k.work_id,
      k.visibility, k.deleted_at, k.offered_to_admin, o.display_name as owner,
      coalesce((select jsonb_agg(p.name order by b.ordinal) from public.book_people b join public.people p on p.id = b.person_id
        where b.book_id = k.id and b.role = 'author'), '[]') as authors,
      coalesce((select jsonb_agg(p.name order by b.ordinal) from public.book_people b join public.people p on p.id = b.person_id
        where b.book_id = k.id and b.role = 'narrator'), '[]') as narrators,
      (select s.name from public.book_series bs join public.series s on s.id = bs.series_id where bs.book_id = k.id limit 1) as series,
      (select bs.sequence from public.book_series bs where bs.book_id = k.id limit 1) as sequence,
      coalesce((select jsonb_agg(t.tag order by t.tag) from public.book_tags t where t.book_id = k.id), '[]') as tags,
      coalesce((select jsonb_agg(w.warning order by w.warning) from public.book_warnings w where w.book_id = k.id), '[]') as warnings,
      (select count(*) from public.chapters c where c.book_id = k.id) as chapters,
      exists (select 1 from public.media_files m where m.book_id = k.id and m.kind = 'cover') as cover,
      coalesce((select jsonb_agg(distinct regexp_replace(m.storage_key, '/[^/]*$', '')) from public.media_files m
        where m.book_id = k.id and m.kind <> 'cover'), '[]') as folders
    from public.books k left join public.profiles o on o.id = k.owner_id
    where k.id = p_id) x
$$;
revoke execute on function private.admin_book(uuid) from public, anon, authenticated;

create function admin_books_by_id(p_ids uuid[]) returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(private.admin_book(k.id) order by lower(k.title), k.id), '[]')
    from public.books k where k.id = any (p_ids));
end $$;

create or replace function admin_books(p_query text default '', p_offset int default 0, p_filter text default '') returns jsonb
language plpgsql stable security definer set search_path = '' as $$
declare needle text := '%' || replace(replace(replace(coalesce(p_query, ''), '\', '\\'), '%', '\%'), '_', '\_') || '%';
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(private.admin_book(x.id) order by x.place), '[]') from (
    select k.id, row_number() over (order by lower(k.title), k.id) as place from public.books k
    where case p_filter when 'deleted' then k.deleted_at is not null
                        when 'offered' then k.offered_to_admin and k.deleted_at is null
                        when 'unrated' then k.min_age is null and k.deleted_at is null
                        else k.deleted_at is null end
      and (k.title ilike needle
        or exists (select 1 from public.book_people b join public.people p on p.id = b.person_id where b.book_id = k.id and p.name ilike needle)
        or exists (select 1 from public.book_series bs join public.series s on s.id = bs.series_id where bs.book_id = k.id and s.name ilike needle))
    order by lower(k.title), k.id offset greatest(p_offset, 0) limit 50) x);
end $$;

-- ---------- invites ----------
alter table invites add column note text check (length(note) <= 100);

create function admin_create_invite(p_note text default '') returns text
language plpgsql security definer set search_path = '' as $$
declare code text;
begin
  perform private.must_admin();
  code := public.create_invite();
  update public.invites set note = nullif(btrim(p_note), '') where code_hash = sha256(convert_to(code, 'utf8'));
  return code;
end $$;

create or replace function admin_invites() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(x order by x.created_at desc), '[]') from (
    select i.id, i.note, p.display_name as created_by, i.created_at, i.expires_at
      from public.invites i join public.profiles p on p.id = i.created_by
     where i.used_at is null and i.revoked_at is null and i.expires_at > now()) x);
end $$;

revoke execute on function admin_books_by_id(uuid[]), admin_create_invite(text) from public, anon;
grant execute on function admin_books_by_id(uuid[]), admin_create_invite(text) to authenticated, service_role;
