-- Any book of mine can be said to be the same story as another, not only a paper one: the same
-- book heard and read sometimes comes in twice under names that don't match.
create or replace function private.move_paper(p_book uuid, p_work uuid) returns void
language plpgsql security definer set search_path = '' as $$
declare w uuid := p_work;
begin
  if not exists (select 1 from public.books where id = p_book and owner_id = auth.uid()) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  if w is null then
    insert into public.works (title) select title from public.books where id = p_book returning id into w;
  end if;
  update public.books set work_id = w where id = p_book;
  -- the triggers copy the new work onto these
  update public.progress set updated_at = updated_at where book_id = p_book;
  update public.bookmarks set note = note where book_id = p_book;
end $$;

-- joining or separating on the admin page takes each member's place along too
create or replace function admin_join_editions(p_book uuid, p_other uuid) returns void
language plpgsql security definer set search_path = '' as $$
declare w uuid;
begin
  perform private.must_admin();
  select work_id into w from public.books where id = p_book;
  update public.books set work_id = w where id = p_other and w is not null;
  if not found then raise exception 'no such book' using errcode = 'P0002'; end if;
  update public.progress set updated_at = updated_at where book_id = p_other;
  update public.bookmarks set note = note where book_id = p_other;
  perform private.audit('book.joined', p_other);
end $$;

create or replace function admin_split_edition(p_book uuid) returns void
language plpgsql security definer set search_path = '' as $$
declare w uuid;
begin
  perform private.must_admin();
  insert into public.works (title) select title from public.books where id = p_book returning id into w;
  if w is null then raise exception 'no such book' using errcode = 'P0002'; end if;
  update public.books set work_id = w where id = p_book;
  update public.progress set updated_at = updated_at where book_id = p_book;
  update public.bookmarks set note = note where book_id = p_book;
  perform private.audit('book.split', p_book);
end $$;
