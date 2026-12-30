-- Showing my place in a book to all my friends at once, including ones made later.
create table progress_friend_shares (
  user_id uuid not null references profiles on delete cascade,
  book_id uuid not null references books on delete cascade,
  primary key (user_id, book_id)
);
alter table progress_friend_shares enable row level security;
revoke all on progress_friend_shares from anon;
create policy require_mfa on progress_friend_shares as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy own on progress_friend_shares for all to authenticated
  using (user_id = auth.uid()) with check (user_id = auth.uid());
grant select, insert, delete on progress_friend_shares to authenticated;

create or replace function private.can_see_progress(owner uuid, b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select owner = auth.uid() or (not private.blocked_with(owner) and (
    exists (select 1 from public.progress_shares s where s.user_id = owner and s.book_id = b
      and (s.with_user = auth.uid()
           or (private.is_member(s.with_group) and exists (select 1 from public.group_members m
                 where m.group_id = s.with_group and m.user_id = owner))))
    or (private.is_friend(owner) and exists (select 1 from public.progress_friend_shares f
          where f.user_id = owner and f.book_id = b))
    or exists (select 1 from public.tandem_members me
        join public.tandem_members them using (tandem_id)
        where me.user_id = auth.uid() and me.joined_at is not null
          and them.user_id = owner and them.joined_at is not null and them.book_id = b)))
$$;
