-- Moderating circles, removing what was reported, and editing who wrote a book. Run after 027.

create policy moderate on group_posts for delete to authenticated using (private.runs_group(group_id));

-- removes a reported review, post or note and resolves its reports
create function remove_reported(p_report uuid) returns void
language plpgsql security definer set search_path = '' as $$
declare r public.reports;
begin
  select * into r from public.reports where id = p_report;
  if not private.mfa_ok() or r.id is null or not private.handles_report(r.subject_type, r.subject_id) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  case r.subject_type
    when 'review'   then delete from public.reviews where id = r.subject_id;
    when 'post'     then delete from public.group_posts where id = r.subject_id;
    when 'bookmark' then delete from public.bookmarks where id = r.subject_id;
    else raise exception 'this kind of report is handled on the admin page' using errcode = '22023';
  end case;
  update public.reports set resolved_at = now()
   where subject_type = r.subject_type and subject_id = r.subject_id and resolved_at is null;
end $$;

-- the owner makes someone a moderator, or a plain member again
create function set_group_role(p_group uuid, p_user uuid, p_role group_role) returns void
language plpgsql security definer set search_path = '' as $$
begin
  if not private.mfa_ok() or p_role = 'owner'
     or not exists (select 1 from public.groups where id = p_group and owner_id = auth.uid()) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  update public.group_members set role = p_role where group_id = p_group and user_id = p_user and role <> 'owner';
  if not found then raise exception 'not allowed' using errcode = '42501'; end if;
end $$;

-- null leaves that part alone; an empty list or series name clears it
create function set_book_credits(p_book uuid, p_authors text[] default null, p_narrators text[] default null,
                                 p_series text default null, p_sequence numeric default null) returns void
language plpgsql security definer set search_path = '' as $$
declare part record; n text; i int; found_id uuid;
begin
  if not private.mfa_ok() or not (private.owns_book(p_book) or private.is_staff()) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  for part in select * from (values ('author', p_authors), ('narrator', p_narrators)) v(role, names) where v.names is not null loop
    delete from public.book_people where book_id = p_book and role = part.role;
    i := 0;
    foreach n in array part.names loop
      n := btrim(n);
      continue when n = '' or length(n) > 200;
      select id into found_id from public.people where lower(name) = lower(n) order by id limit 1;
      if found_id is null then insert into public.people (name) values (n) returning id into found_id; end if;
      insert into public.book_people values (p_book, found_id, part.role, i) on conflict do nothing;
      i := i + 1;
    end loop;
  end loop;
  if p_series is not null then
    delete from public.book_series where book_id = p_book;
    n := btrim(p_series);
    if n <> '' and length(n) <= 200 then
      select id into found_id from public.series where lower(name) = lower(n) order by id limit 1;
      if found_id is null then insert into public.series (name) values (n) returning id into found_id; end if;
      insert into public.book_series values (p_book, found_id, p_sequence);
    end if;
  end if;
end $$;

revoke execute on function remove_reported(uuid), set_group_role(uuid, uuid, group_role),
  set_book_credits(uuid, text[], text[], text, numeric) from public, anon;
grant execute on function remove_reported(uuid), set_group_role(uuid, uuid, group_role),
  set_book_credits(uuid, text[], text[], text, numeric) to authenticated;
