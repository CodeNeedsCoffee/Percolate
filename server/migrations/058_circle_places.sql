-- How far people are (time or page, not only a percentage), and a nudge for circle members who haven't shared.

-- the places I am allowed to see, for these stories and these people: the further of reading and listening
create function places(p_works uuid[], p_people uuid[])
returns table (user_id uuid, work_id uuid, percent numeric, medium text,
               position_ms bigint, duration_ms bigint, page int, pages int)
language sql stable security definer set search_path = '' as $$
  select distinct on (p.user_id, p.work_id) p.user_id, p.work_id, p.percent, p.medium::text,
         p.position_ms, b.duration_ms,
         round(private.pages(b) * p.percent / 100)::int, private.pages(b)
    from public.progress p join public.books b on b.id = p.book_id
   where private.mfa_ok() and p.work_id = any(p_works) and p.user_id = any(p_people)
     and private.can_see_progress(p.user_id, p.book_id)
   order by p.user_id, p.work_id, p.percent desc
$$;

-- a member's copies of the circle's current book: ones they have started, and their own
create function private.circle_copies(p_group uuid, p_user uuid) returns table (book_id uuid)
language sql stable security definer set search_path = '' as $$
  select b.id from public.books b
   where b.deleted_at is null
     and b.work_id = (select g.work_id from public.group_books g where g.group_id = p_group
                       order by g.starts_on desc nulls last limit 1)
     and (b.owner_id = p_user
          or exists (select 1 from public.progress p where p.user_id = p_user and p.book_id = b.id))
$$;

-- whether I have a copy of the circle's book that the circle can't see my place in
create function circle_needs_share(p_group uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select private.mfa_ok() and private.is_member(p_group) and exists (
    select 1 from private.circle_copies(p_group, auth.uid()) c
     where not exists (select 1 from public.progress_shares s
                        where s.user_id = auth.uid() and s.book_id = c.book_id and s.with_group = p_group))
$$;

create function share_circle_progress(p_group uuid) returns int
language plpgsql security definer set search_path = '' as $$
declare shared int;
begin
  if not private.mfa_ok() or not private.is_member(p_group) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  insert into public.progress_shares (user_id, book_id, with_group)
    select auth.uid(), c.book_id, p_group from private.circle_copies(p_group, auth.uid()) c
    on conflict do nothing;
  get diagnostics shared = row_count;
  return shared;
end $$;

-- not private.tell: that never tells the person who caused it, and here they are the one to remind
create function private.ask_to_share(p_group uuid, p_user uuid) returns void
language sql security definer set search_path = '' as $$
  insert into public.notifications (user_id, event, data)
  select p_user, 'circle.share', jsonb_build_object('circle', g.name, 'title', w.title)
    from public.groups g
    join lateral (select b.work_id from public.group_books b where b.group_id = g.id
                   order by b.starts_on desc nulls last limit 1) now_reading on true
    join public.works w on w.id = now_reading.work_id
   where g.id = p_group
     and not exists (select 1 from public.progress_shares s join public.books b on b.id = s.book_id
                      where s.user_id = p_user and s.with_group = p_group and b.work_id = w.id)
$$;

create function private.tell_circle_book() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  -- whoever picked the book is offered sharing there and then
  perform private.ask_to_share(new.group_id, m.user_id) from public.group_members m
    where m.group_id = new.group_id and m.user_id is distinct from auth.uid();
  return new;
end $$;
create trigger tell_circle_book after insert on group_books for each row execute function private.tell_circle_book();

create function private.tell_circle_joiner() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  perform private.ask_to_share(new.group_id, new.user_id)
    from public.groups g where g.id = new.group_id and g.owner_id <> new.user_id;
  return new;
end $$;
create trigger tell_circle_joiner after insert on group_members for each row execute function private.tell_circle_joiner();

revoke execute on function places(uuid[], uuid[]), circle_needs_share(uuid), share_circle_progress(uuid) from public, anon;
grant execute on function places(uuid[], uuid[]), circle_needs_share(uuid), share_circle_progress(uuid) to authenticated;

-- once, for circles already reading something
select private.ask_to_share(group_id, user_id) from public.group_members;
