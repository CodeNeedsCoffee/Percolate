-- A duplicate is a book whose files, covers aside, all match another's. One shared file used to
-- be enough, which offered to delete whole books that were nothing alike.

-- sets of books with exactly the same content, oldest first. A file with no checksum yet keeps
-- its book out, as there is no telling whether it matches.
create function private.duplicate_sets() returns table (books uuid[])
language sql stable security definer set search_path = '' as $$
  select array_agg(x.id order by x.created_at, x.id) from (
    select b.id, b.created_at, array_agg(m.sha256 order by m.sha256) as content
      from public.books b join public.media_files m on m.book_id = b.id
     where b.deleted_at is null and m.kind <> 'cover'
     group by b.id having count(*) = count(m.sha256)) x
   group by x.content having count(*) > 1
$$;
revoke execute on function private.duplicate_sets() from public, anon, authenticated;

create or replace function admin_duplicates() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(d.copies), '[]') from (
    select (select jsonb_agg(c order by array_position(s.books, c.id)) from (
              select k.id, k.title, o.display_name as owner, sum(m.size_bytes) as size_bytes, min(m.storage_key) as path
                from public.books k join public.media_files m on m.book_id = k.id and m.kind <> 'cover'
                left join public.profiles o on o.id = k.owner_id
               where k.id = any (s.books)
               group by k.id, k.title, o.display_name) c) as copies
      from private.duplicate_sets() s limit 100) d);
end $$;

-- files that turn up in two different books, or twice in one: something to look into, since a
-- book may hold the wrong tracks. Nothing here is safe to delete on this evidence alone.
create function admin_shared_files() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (with f as materialized (
      select m.book_id, m.sha256, m.storage_key from public.media_files m join public.books b on b.id = m.book_id
       where b.deleted_at is null and m.kind <> 'cover' and m.sha256 is not null),
    found as (
      select array[x.book_id, y.book_id] as books, count(distinct x.sha256) as files
        from f x join f y on y.sha256 = x.sha256 and y.book_id > x.book_id
       where not exists (select 1 from private.duplicate_sets() s where x.book_id = any (s.books) and y.book_id = any (s.books))
       group by x.book_id, y.book_id
      union all
      select array[r.book_id], count(*) from (
        select book_id from f group by book_id, sha256 having count(distinct storage_key) > 1) r
       group by r.book_id)
    select coalesce(jsonb_agg(jsonb_build_object('files', l.files, 'books',
             (select jsonb_agg(k.title order by k.title) from public.books k where k.id = any (l.books))) order by l.files desc, l.books), '[]')
      from (select * from found order by files desc, books limit 200) l);
end $$;
revoke execute on function admin_shared_files() from public, anon;
grant execute on function admin_shared_files() to authenticated;
