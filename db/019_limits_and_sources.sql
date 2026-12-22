-- Admins have no storage cap unless one is set for them; everyone else gets the server's
-- default. Also remembers where imported books came from. Run after 018.

create or replace function private.storage_limit(who uuid) returns bigint
language sql stable security definer set search_path = '' as $$
  select coalesce(
    (select limit_bytes from public.storage_limits where user_id = who),
    (select 4611686018427387904 from private.staff where user_id = who),
    (select (value #>> '{}')::bigint from public.server_settings where key = 'default_storage_bytes'),
    10737418240)
$$;

-- source path of each imported book, so progress can be matched to it
create table private.import_sources (
  book_id uuid primary key references public.books on delete cascade,
  path    text not null
);
create index on private.import_sources (path);
