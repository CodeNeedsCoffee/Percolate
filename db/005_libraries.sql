-- Shared libraries and permission groups. Run after 004.
-- Separate from book clubs: joining a club never gives access to anyone's books.

create table libraries (
  id         uuid primary key default gen_random_uuid(),
  owner_id   uuid not null references profiles on delete cascade,
  name       text not null check (length(name) between 1 and 100),
  created_at timestamptz not null default now()
);
create index on libraries (owner_id);
create table library_books (
  library_id uuid not null references libraries on delete cascade,
  book_id    uuid not null references books on delete cascade,
  primary key (library_id, book_id)
);
create index on library_books (book_id);

create table access_groups (          -- "Family", "Kids"; only the owner sees names and members
  id       uuid primary key default gen_random_uuid(),
  owner_id uuid not null references profiles on delete cascade,
  name     text not null check (length(name) between 1 and 100),
  unique (owner_id, name)
);
create table access_group_members (
  group_id  uuid not null references access_groups on delete cascade,
  member_id uuid not null references profiles on delete cascade,
  primary key (group_id, member_id)
);
create index on access_group_members (member_id);

-- who a library is shared with
create table library_access (
  id         uuid primary key default gen_random_uuid(),
  library_id uuid not null references libraries on delete cascade,
  person_id  uuid references profiles on delete cascade,
  group_id   uuid references access_groups on delete cascade,
  check (num_nonnulls(person_id, group_id) = 1),
  unique nulls not distinct (library_id, person_id, group_id)
);
-- exceptions for one book
create table book_rules (
  id        uuid primary key default gen_random_uuid(),
  book_id   uuid not null references books on delete cascade,
  person_id uuid references profiles on delete cascade,
  group_id  uuid references access_groups on delete cascade,
  allow     boolean not null,
  check (num_nonnulls(person_id, group_id) = 1),
  unique nulls not distinct (book_id, person_id, group_id)
);

create function private.in_access_group(g uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.access_group_members where group_id = g and member_id = auth.uid())
$$;
create function private.owns_book(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.books where id = b and owner_id = auth.uid())
$$;
create function private.owns_library(l uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.libraries where id = l and owner_id = auth.uid())
$$;
create function private.owns_access_group(g uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.access_groups where id = g and owner_id = auth.uid())
$$;
create function private.library_shared_with_me(l uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.library_access a join public.libraries lib on lib.id = a.library_id
    where a.library_id = l and not private.blocked_with(lib.owner_id)
      and (a.person_id = auth.uid() or private.in_access_group(a.group_id)))
$$;

-- Order: your own book, then a rule naming you, then a rule for your group (block wins),
-- then public, a server grant, or a shared library. Everything else is hidden.
create or replace function private.can_read_book(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select private.owns_book(b) or coalesce(
    -- a block between you and the owner overrides any rule; public books stay public
    (select false from public.books k where k.id = b and k.visibility <> 'public' and private.blocked_with(k.owner_id)),
    (select r.allow from public.book_rules r where r.book_id = b and r.person_id = auth.uid()),
    (select bool_and(r.allow) from public.book_rules r where r.book_id = b and private.in_access_group(r.group_id)),
    exists (select 1 from public.books k where k.id = b and k.visibility = 'public')
    or exists (select 1 from public.book_grants g where g.book_id = b and g.user_id = auth.uid()
               and (g.expires_at is null or g.expires_at > now()))
    or exists (select 1 from public.library_books lb where lb.book_id = b and private.library_shared_with_me(lb.library_id)))
$$;

do $$
declare t text;
begin
  for t in select tablename from pg_tables where schemaname = 'public' and not rowsecurity loop
    execute format('alter table public.%I enable row level security', t);
    execute format('revoke all on public.%I from anon', t);
    execute format('create policy require_mfa on public.%I as restrictive for all to authenticated
                    using ((select private.mfa_ok())) with check ((select private.mfa_ok()))', t);
  end loop;
end $$;

create policy read on libraries for select to authenticated using (owner_id = auth.uid() or private.library_shared_with_me(id));
create policy own on libraries for all to authenticated using (owner_id = auth.uid()) with check (owner_id = auth.uid());
create policy read on library_books for select to authenticated
  using (private.owns_library(library_id) or private.can_read_book(book_id) and private.library_shared_with_me(library_id));
-- only your own books, so nobody can pass on a book that was shared with them
create policy own on library_books for all to authenticated using (private.owns_library(library_id))
  with check (private.owns_library(library_id) and private.owns_book(book_id));
create policy own on access_groups for all to authenticated using (owner_id = auth.uid()) with check (owner_id = auth.uid());
create policy own on access_group_members for all to authenticated using (private.owns_access_group(group_id))
  with check (private.owns_access_group(group_id) and private.can_see_profile(member_id));
create policy own on library_access for all to authenticated using (private.owns_library(library_id))
  with check (private.owns_library(library_id)
    and (person_id is null or private.can_see_profile(person_id))
    and (group_id is null or private.owns_access_group(group_id)));
create policy own on book_rules for all to authenticated using (private.owns_book(book_id))
  with check (private.owns_book(book_id)
    and (person_id is null or private.can_see_profile(person_id))
    and (group_id is null or private.owns_access_group(group_id)));
