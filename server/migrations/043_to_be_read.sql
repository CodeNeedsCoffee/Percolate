-- The to-be-read list, shelf order that sticks, and saying a book is or isn't finished.

-- ---------- shelf order ----------
update playlist_items i set ordinal = r.place
  from (select playlist_id, book_id,
               row_number() over (partition by playlist_id order by ordinal, book_id) - 1 as place
          from playlist_items) r
 where r.playlist_id = i.playlist_id and r.book_id = i.book_id and i.ordinal <> r.place;
alter table playlist_items add column added_at timestamptz not null default now();

-- The server chooses the place of what a member adds: always the end. A count sent by the app
-- repeats a place once something has been removed.
create function private.place_at_end() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if current_setting('role', true) = 'authenticated' then
    perform 1 from public.playlists where id = new.playlist_id for no key update;
    select coalesce(max(ordinal) + 1, 0) into new.ordinal
      from public.playlist_items where playlist_id = new.playlist_id;
  end if;
  return new;
end $$;
create trigger place before insert on playlist_items for each row execute function private.place_at_end();

-- the whole order at once; anything left out keeps its order, after the rest
create function reorder_playlist(p_playlist uuid, p_books uuid[]) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform 1 from public.playlists where id = p_playlist and user_id = auth.uid() for no key update;
  if not found or not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  update public.playlist_items i set ordinal = r.place
    from (select x.book_id, row_number() over (order by array_position(p_books, x.book_id) nulls last,
                                                        x.ordinal, x.book_id) - 1 as place
            from public.playlist_items x where x.playlist_id = p_playlist) r
   where i.playlist_id = p_playlist and i.book_id = r.book_id;
end $$;

-- someone else's shelf shows only the books I may read myself
drop policy read on playlist_items;
create policy read on playlist_items for select to authenticated using (
  exists (select 1 from playlists p where p.id = playlist_id) and private.can_read_book(book_id));

-- ---------- to be read ----------
alter table playlists add column kind text not null default 'shelf' check (kind in ('shelf', 'tbr'));
create unique index one_tbr_each on playlists (user_id) where kind = 'tbr';
revoke update on playlists from authenticated;
grant update (name, scope) on playlists to authenticated;

-- puts a book on my list (making the list the first time) or takes it off; returns the list
create function to_be_read(p_book uuid, p_on boolean default true, p_top boolean default false) returns uuid
language plpgsql security definer set search_path = '' as $$
declare list uuid;
begin
  if auth.uid() is null or not private.mfa_ok() or (p_on and not private.can_read_book(p_book)) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  insert into public.playlists (user_id, name, kind) values (auth.uid(), 'To be read', 'tbr')
  on conflict (user_id) where kind = 'tbr' do nothing;
  select id into list from public.playlists where user_id = auth.uid() and kind = 'tbr';
  if not p_on then
    delete from public.playlist_items where playlist_id = list and book_id = p_book;
    return list;
  end if;
  insert into public.playlist_items (playlist_id, book_id, ordinal) values (list, p_book, 0)
  on conflict (playlist_id, book_id) do nothing;
  if p_top then
    update public.playlist_items set ordinal =
        (select min(ordinal) - 1 from public.playlist_items where playlist_id = list)
     where playlist_id = list and book_id = p_book;
  end if;
  return list;
end $$;

-- a book leaves the list when it is finished, in any edition
create function private.off_the_list(p_user uuid, p_work uuid, p_book uuid) returns void
language sql security definer set search_path = '' as $$
  delete from public.playlist_items i using public.playlists p, public.books b
   where p.id = i.playlist_id and p.user_id = p_user and p.kind = 'tbr'
     and b.id = i.book_id and (b.id = p_book or b.work_id = p_work)
$$;
create function private.finished_reading() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if tg_table_name = 'progress' then
    if new.finished_at is not null and (tg_op = 'INSERT' or old.finished_at is null) then
      perform private.off_the_list(new.user_id, new.work_id, new.book_id);
    end if;
  elsif new.percent >= 100 and (tg_op = 'INSERT' or old.percent < 100) then
    perform private.off_the_list(new.user_id, new.work_id, null);
  end if;
  return null;
end $$;
create trigger finished after insert or update on progress
  for each row execute function private.finished_reading();
create trigger finished after insert or update on manual_progress
  for each row execute function private.finished_reading();

-- ---------- finished, not finished, start over ----------
create function set_finished(p_book uuid, p_finished boolean default true) returns void
language plpgsql security definer set search_path = '' as $$
declare what public.medium;
begin
  if auth.uid() is null or not private.mfa_ok() or not private.can_read_book(p_book) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  if p_finished then
    update public.progress set finished_at = coalesce(finished_at, now()), recorded_at = now(), updated_at = now()
     where user_id = auth.uid() and book_id = p_book;
    if not found then
      select case when bool_or(kind = 'audio') then 'audio' else 'ebook' end::public.medium into what
        from public.media_files where book_id = p_book;
      insert into public.progress (user_id, book_id, medium, percent, recorded_at, finished_at)
      values (auth.uid(), p_book, coalesce(what, 'ebook'), 100, now(), now());
    end if;
  else
    -- one that stood at the end goes back to the start, or it would finish itself again
    update public.progress set finished_at = null, recorded_at = now(), updated_at = now(),
      percent = case when percent >= 99 then 0 else percent end,
      position_ms = case when percent >= 99 then 0 else position_ms end,
      locator = case when percent >= 99 then null else locator end
     where user_id = auth.uid() and book_id = p_book;
    delete from public.manual_progress m using public.books b
     where b.id = p_book and m.work_id = b.work_id and m.user_id = auth.uid() and m.percent >= 100;
  end if;
end $$;

create function start_over(p_book uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if auth.uid() is null or not private.mfa_ok() or not private.can_read_book(p_book) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  update public.progress set position_ms = case when medium = 'audio' then 0 end, locator = null, percent = 0,
         finished_at = null, recorded_at = now(), updated_at = now()
   where user_id = auth.uid() and book_id = p_book;
end $$;

-- ---------- a circle's finish date ----------
revoke update on group_books from authenticated;
grant update (starts_on, ends_on) on group_books to authenticated;
create policy owner_dates on group_books for update to authenticated
  using (exists (select 1 from groups g where g.id = group_id and g.owner_id = auth.uid()))
  with check (exists (select 1 from groups g where g.id = group_id and g.owner_id = auth.uid()));

revoke execute on function reorder_playlist(uuid, uuid[]), to_be_read(uuid, boolean, boolean),
  set_finished(uuid, boolean), start_over(uuid) from public, anon;
grant execute on function reorder_playlist(uuid, uuid[]), to_be_read(uuid, boolean, boolean),
  set_finished(uuid, boolean), start_over(uuid) to authenticated, service_role;
