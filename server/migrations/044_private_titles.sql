-- A title, an author or a series is seen only by someone who may see a book that has it, or who
-- meets it in something shared with them. Before this, every member could list all of them.

-- A child's limits also hide the title of a book they may not read, however it is mentioned.
create function private.limited_from(w uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.account_limits where user_id = auth.uid())
     and exists (select 1 from public.books b where b.work_id = w and not private.within_limits(b.id))
$$;

-- Runs as the person asking, so each table below applies its own rules.
create function private.can_see_work(w uuid) returns boolean
language sql stable set search_path = '' as $$
  select exists (select 1 from public.books where work_id = w)
      or (not private.limited_from(w) and (
           exists (select 1 from public.reviews where work_id = w)
        or exists (select 1 from public.wishlist_items where work_id = w)
        or exists (select 1 from public.group_books where work_id = w)
        or exists (select 1 from public.group_posts where work_id = w)
        or exists (select 1 from public.tandems where work_id = w)
        or exists (select 1 from public.progress where work_id = w)
        or exists (select 1 from public.manual_progress where work_id = w)))
$$;

drop policy read on works;
create policy read on works for select to authenticated using (private.can_see_work(id));
drop policy read on work_external_ids;
create policy read on work_external_ids for select to authenticated
  using (exists (select 1 from works w where w.id = work_id));
drop policy read on people;
create policy read on people for select to authenticated using (
  exists (select 1 from book_people b where b.person_id = people.id)
  or exists (select 1 from releases r where r.person_id = people.id)
  or exists (select 1 from follows f where f.person_id = people.id));
drop policy read on series;
create policy read on series for select to authenticated using (
  exists (select 1 from book_series b where b.series_id = series.id)
  or exists (select 1 from releases r where r.series_id = series.id)
  or exists (select 1 from follows f where f.series_id = series.id));

-- Nobody can make a hidden title visible to themselves by mentioning its id. A trigger, since a
-- policy that read works from these tables would refer to itself.
create function private.must_see_work() returns trigger
language plpgsql set search_path = '' as $$
begin
  if current_setting('role', true) = 'authenticated' and new.work_id is not null
     and not exists (select 1 from public.works w where w.id = new.work_id) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  return new;
end $$;
create trigger see_work before insert or update of work_id on reviews
  for each row execute function private.must_see_work();
create trigger see_work before insert or update of work_id on wishlist_items
  for each row execute function private.must_see_work();
create trigger see_work before insert or update of work_id on manual_progress
  for each row execute function private.must_see_work();
create trigger see_work before insert or update of work_id on group_books
  for each row execute function private.must_see_work();
create trigger see_work before insert or update of work_id on group_posts
  for each row execute function private.must_see_work();
grant execute on function private.limited_from(uuid), private.can_see_work(uuid), private.must_see_work() to authenticated, service_role;
