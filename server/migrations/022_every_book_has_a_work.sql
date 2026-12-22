-- Reviews, circles and tandem reads hang off a work, so a book added without one (an upload)
-- gets its own.
create function private.ensure_work() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if new.work_id is null then
    insert into public.works (title) values (new.title) returning id into new.work_id;
  end if;
  return new;
end $$;
create trigger ensure_work before insert on books for each row execute function private.ensure_work();

do $$
declare b record; w uuid;
begin
  for b in select id, title from public.books where work_id is null loop
    insert into public.works (title) values (b.title) returning id into w;
    update public.books set work_id = w where id = b.id;
  end loop;
end $$;
