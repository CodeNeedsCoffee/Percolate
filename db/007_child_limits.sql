-- Age and tag limits for children's accounts. Run after 006.
-- A limit applies to every book the child did not upload, however it reached them.

alter table books add column min_age smallint check (min_age between 0 and 18);   -- null = not rated
grant update (min_age) on books to authenticated;                                -- owners rate their own

create table book_tags (
  book_id uuid not null references books on delete cascade,
  tag     text not null check (tag = lower(btrim(tag)) and length(tag) between 1 and 40),
  primary key (book_id, tag)
);

-- created by an operator only; the named guardian can then adjust it
create table account_limits (
  user_id      uuid primary key references profiles on delete cascade,
  guardian_id  uuid not null references profiles on delete restrict,
  max_age      smallint check (max_age between 0 and 18),
  hide_unrated boolean not null default true,
  blocked_tags text[] not null default '{}',
  check (user_id <> guardian_id)
);
create table limit_exceptions (      -- books the guardian has approved anyway
  user_id uuid not null references account_limits on delete cascade,
  book_id uuid not null references books on delete cascade,
  primary key (user_id, book_id)
);

create function private.is_guardian(child uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.account_limits where user_id = child and guardian_id = auth.uid())
$$;

create function private.within_limits(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select not exists (
    select 1 from public.account_limits l, public.books k
     where l.user_id = auth.uid() and k.id = b
       and not exists (select 1 from public.limit_exceptions x where x.user_id = l.user_id and x.book_id = b)
       and ((k.min_age is null and l.hide_unrated)
         or k.min_age > l.max_age
         or exists (select 1 from public.book_tags t where t.book_id = b and t.tag = any (l.blocked_tags))))
$$;

-- same order as 005, with account limits in front of everything but ownership
create or replace function private.can_read_book(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select private.owns_book(b) or (private.within_limits(b) and coalesce(
    (select false from public.books k where k.id = b and k.visibility <> 'public' and private.blocked_with(k.owner_id)),
    (select r.allow from public.book_rules r where r.book_id = b and r.person_id = auth.uid()),
    (select bool_and(r.allow) from public.book_rules r where r.book_id = b and private.in_access_group(r.group_id)),
    exists (select 1 from public.books k where k.id = b and k.visibility = 'public')
    or exists (select 1 from public.book_grants g where g.book_id = b and g.user_id = auth.uid()
               and (g.expires_at is null or g.expires_at > now()))
    or exists (select 1 from public.library_books lb where lb.book_id = b and private.library_shared_with_me(lb.library_id))))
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

create policy read on book_tags for select to authenticated using (private.owns_book(book_id) or private.can_read_book(book_id));
create policy own on book_tags for all to authenticated using (private.owns_book(book_id)) with check (private.owns_book(book_id));
create policy read on account_limits for select to authenticated using (auth.uid() in (user_id, guardian_id));
create policy adjust on account_limits for update to authenticated using (guardian_id = auth.uid()) with check (guardian_id = auth.uid());
revoke update on account_limits from authenticated;
grant update (max_age, hide_unrated, blocked_tags) on account_limits to authenticated;
create policy read on limit_exceptions for select to authenticated using (user_id = auth.uid() or private.is_guardian(user_id));
create policy guardian_add on limit_exceptions for insert to authenticated
  with check (private.is_guardian(user_id) and private.can_read_book(book_id));
create policy guardian_remove on limit_exceptions for delete to authenticated using (private.is_guardian(user_id));
