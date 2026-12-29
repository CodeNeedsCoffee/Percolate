-- The Read shelf is made from finished books, so it carries its own choice of who sees it.

alter table privacy_settings
  add column read_scope share_scope not null default 'private' check (read_scope <> 'group');

-- What someone has finished, latest first: nothing unless the caller may see it,
-- and only books the caller can open.
create function finished_books(p_user uuid) returns table (book_id uuid, finished_at timestamptz)
language sql stable security definer set search_path = '' as $$
  select p.book_id, max(p.finished_at)
    from public.progress p
   where p.user_id = p_user and p.finished_at is not null
     and private.mfa_ok() and private.can_read_book(p.book_id)
     and (p_user = auth.uid() or (
       private.can_see_profile(p_user) and not private.blocked_with(p_user)
       and private.approved(auth.uid(), p_user) and private.approved(p_user, auth.uid())
       and exists (select 1 from public.privacy_settings s where s.user_id = p_user
                    and (s.read_scope = 'public' or (s.read_scope = 'friends' and private.is_friend(p_user))))))
   group by p.book_id
   order by max(p.finished_at) desc
$$;
revoke execute on function finished_books(uuid) from public, anon;
grant execute on function finished_books(uuid) to authenticated, service_role;
