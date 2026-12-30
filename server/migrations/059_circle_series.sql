-- A circle can hold several books, such as a series, in an order.
alter table group_books add column position int not null default 0;

create or replace function private.circle_copies(p_group uuid, p_user uuid) returns table (book_id uuid)
language sql stable security definer set search_path = '' as $$
  select b.id from public.books b
   where b.deleted_at is null
     and b.work_id in (select g.work_id from public.group_books g where g.group_id = p_group)
     and (b.owner_id = p_user
          or exists (select 1 from public.progress p where p.user_id = p_user and p.book_id = b.id))
$$;

-- one reminder at a time, however many books arrive together
create or replace function private.ask_to_share(p_group uuid, p_user uuid) returns void
language sql security definer set search_path = '' as $$
  insert into public.notifications (user_id, event, data)
  select p_user, 'circle.share', jsonb_build_object('circle', g.name, 'title', w.title)
    from public.groups g
    join lateral (select b.work_id from public.group_books b where b.group_id = g.id
                   order by b.position, b.starts_on nulls last limit 1) first_book on true
    join public.works w on w.id = first_book.work_id
   where g.id = p_group
     and not exists (select 1 from public.progress_shares s
                      where s.user_id = p_user and s.with_group = p_group)
     and not exists (select 1 from public.notifications n
                      where n.user_id = p_user and n.event = 'circle.share' and n.read_at is null
                        and n.data ->> 'circle' = g.name)
$$;
