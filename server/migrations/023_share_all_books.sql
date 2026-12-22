-- "Share all my books": one library per owner that holds everything they own, including later
-- additions. Blocks, per-book rules, child limits and the sharing permission apply as before.

alter table libraries add column all_books boolean not null default false;
create unique index on libraries (owner_id) where all_books;

create or replace function private.own_access(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select private.owns_book(b) or (
    exists (select 1 from public.books k where k.id = b and k.deleted_at is null)
    and private.within_limits(b) and coalesce(
    (select false from public.books k where k.id = b and k.visibility <> 'public' and private.blocked_with(k.owner_id)),
    (select r.allow from public.book_rules r where r.book_id = b and r.person_id = auth.uid()),
    (select bool_and(r.allow) from public.book_rules r where r.book_id = b and private.in_access_group(r.group_id)),
    exists (select 1 from public.books k where k.id = b and k.visibility = 'public')
    or exists (select 1 from public.book_grants g where g.book_id = b and g.user_id = auth.uid()
               and (g.expires_at is null or g.expires_at > now()))
    or exists (select 1 from public.library_books lb where lb.book_id = b and private.library_shared_with_me(lb.library_id))
    or exists (select 1 from public.books k join public.libraries l on l.owner_id = k.owner_id and l.all_books
               where k.id = b and private.library_shared_with_me(l.id))))
$$;
