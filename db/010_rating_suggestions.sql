-- Readers suggest warnings and spice levels; the book's owner approves. Run after 009.

create table rating_suggestions (
  id         uuid primary key default gen_random_uuid(),
  book_id    uuid not null references books on delete cascade,
  user_id    uuid not null references profiles on delete cascade,
  warning    text references content_warnings,
  spice      smallint check (spice between 0 and 5),
  status     text not null default 'pending' check (status in ('pending','approved','declined')),
  created_at timestamptz not null default now(),
  decided_at timestamptz,
  check (num_nonnulls(warning, spice) = 1)
);
-- one open suggestion per reader for each thing
create unique index on rating_suggestions (book_id, user_id, coalesce(warning, 'spice')) where status = 'pending';
create index on rating_suggestions (book_id) where status = 'pending';

alter table rating_suggestions enable row level security;
revoke all on rating_suggestions from anon;
create policy require_mfa on rating_suggestions as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy read on rating_suggestions for select to authenticated using (user_id = auth.uid() or private.owns_book(book_id));
-- limited accounts don't suggest
create policy suggest on rating_suggestions for insert to authenticated
  with check (user_id = auth.uid() and status = 'pending' and decided_at is null
              and private.can_read_book(book_id) and not private.restricted(auth.uid()));
create policy withdraw on rating_suggestions for delete to authenticated using (user_id = auth.uid() and status = 'pending');

-- the only way a suggestion changes a book
create function decide_suggestion(p_id uuid, p_approve boolean) returns void
language plpgsql security definer set search_path = '' as $$
declare s public.rating_suggestions;
begin
  select * into s from public.rating_suggestions where id = p_id and status = 'pending' for update;
  -- shared catalog books have no owner, so operators (private.staff) decide those
  if not private.mfa_ok() or s.id is null or not (private.owns_book(s.book_id)
      or (private.is_staff() and exists (select 1 from public.books where id = s.book_id and owner_id is null))) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  if p_approve and s.warning is not null then
    insert into public.book_warnings values (s.book_id, s.warning) on conflict do nothing;
  elsif p_approve then
    update public.books set spice = s.spice where id = s.book_id;
  end if;
  update public.rating_suggestions set status = case when p_approve then 'approved' else 'declined' end,
         decided_at = now() where id = p_id;
end $$;
revoke execute on function decide_suggestion(uuid, boolean) from public, anon;
grant execute on function decide_suggestion(uuid, boolean) to authenticated;
create policy catalog on rating_suggestions for select to authenticated
  using (private.is_staff() and exists (select 1 from books where id = book_id and owner_id is null));

create function private.notify_suggestion() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  insert into public.notifications (user_id, event, data)
  select owner_id, 'rating.suggested', jsonb_build_object('suggestion_id', new.id, 'book_id', new.book_id)
    from public.books where id = new.book_id and owner_id is not null and owner_id <> new.user_id;
  return new;
end $$;
create trigger notify after insert on rating_suggestions for each row execute function private.notify_suggestion();
