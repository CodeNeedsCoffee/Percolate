-- A service plugin that brings books. The wish a book was brought for moves to the to-be-read list
-- of whoever made it, and they are told.

alter table plugins add column books_to text;      -- whose books they become: an account's id or username

-- the book that filled it. Such a wish is out of its owner's wish list, and back if the book goes.
alter table wishlist_items add column book_id uuid references books on delete set null;
create index on wishlist_items (book_id) where book_id is not null;
create policy moved on wishlist_items as restrictive for select to authenticated using (book_id is null);

-- Books are one book in the forms it came in. False when the wish is gone, or was got before.
create function private.fill_wish(p_wish uuid, p_books uuid[]) returns boolean
language plpgsql security definer set search_path = '' as $$
declare
  wish public.wishlist_items;
  book uuid;
  list uuid;
  before text := coalesce(current_setting('request.jwt.claims', true), '');
begin
  select * into wish from public.wishlist_items where id = p_wish and got_at is null for update;
  if not found then return false; end if;
  select b.id into book from unnest(p_books) with ordinality x(id, n) join public.books b on b.id = x.id
   order by (case when exists (select 1 from public.media_files m where m.book_id = b.id and m.kind = 'audio')
                  then 'audiobook' else 'ebook' end) = any (coalesce(wish.formats, array[wish.format::text])) desc, x.n
   limit 1;
  if book is null then return false; end if;
  update public.wishlist_items set got_at = now(), book_id = book where id = p_wish;

  -- what they may read is worked out for whoever is asking
  perform set_config('request.jwt.claims', json_build_object('sub', wish.user_id, 'role', 'authenticated')::text, true);
  if not private.can_read_book(book) then
    insert into public.book_grants (book_id, user_id) values (book, wish.user_id)
    on conflict (book_id, user_id) do update set expires_at = null;
  end if;
  insert into public.playlists (user_id, name, kind) values (wish.user_id, 'To be read', 'tbr')
  on conflict (user_id) where kind = 'tbr' do nothing;
  select id into list from public.playlists where user_id = wish.user_id and kind = 'tbr' for no key update;
  insert into public.playlist_items (playlist_id, book_id, ordinal)
  select list, book, coalesce(max(ordinal) + 1, 0) from public.playlist_items where playlist_id = list
  on conflict (playlist_id, book_id) do nothing;
  -- A child's limits, or a block, can still hide it. It then shows on their list once they may read it.
  if private.can_read_book(book) then
    insert into public.notifications (user_id, event, data)
    select wish.user_id, 'wish.filled', jsonb_build_object('title', title, 'book_id', id) from public.books where id = book;
  end if;
  perform set_config('request.jwt.claims', before, true);
  return true;
end $$;
revoke execute on function private.fill_wish(uuid, uuid[]) from public, anon, authenticated;
