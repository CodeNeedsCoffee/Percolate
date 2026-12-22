-- Storage limit per user. 10 GB unless an operator sets a different figure. Run after 005.
-- The shared catalog (books with no owner) counts against nobody.

create table storage_limits (        -- only rows for exceptions; written by the server
  user_id     uuid primary key references profiles on delete cascade,
  limit_bytes bigint not null check (limit_bytes >= 0)
);
alter table storage_limits enable row level security;
revoke all on storage_limits from anon;
create policy require_mfa on storage_limits as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy read on storage_limits for select to authenticated using (user_id = auth.uid());

create function private.storage_limit(who uuid) returns bigint
language sql stable security definer set search_path = '' as $$
  select coalesce((select limit_bytes from public.storage_limits where user_id = who), 10737418240)  -- 10 GiB
$$;
create function private.storage_used(who uuid) returns bigint
language sql stable security definer set search_path = '' as $$
  select coalesce(sum(f.size_bytes), 0)::bigint
    from public.media_files f join public.books b on b.id = f.book_id where b.owner_id = who
$$;

-- for the app's storage meter, and for the server to check before accepting an upload
create function my_storage() returns table (used_bytes bigint, limit_bytes bigint)
language sql stable security definer set search_path = '' as $$
  select private.storage_used(auth.uid()), private.storage_limit(auth.uid())
   where auth.uid() is not null and private.mfa_ok()
$$;
revoke execute on function my_storage() from public, anon;
grant execute on function my_storage() to authenticated;

-- final guard, even if the server's earlier check is skipped or two uploads race
create function private.enforce_storage_limit() returns trigger
language plpgsql security definer set search_path = '' as $$
declare who uuid;
begin
  select owner_id into who from public.books where id = new.book_id;
  if who is null then return new; end if;
  perform pg_advisory_xact_lock(hashtextextended(who::text, 1));
  if private.storage_used(who) > private.storage_limit(who) then
    raise exception 'storage limit reached' using errcode = '53100';
  end if;
  return new;
end $$;
create trigger storage_limit after insert or update of size_bytes, book_id on media_files
  for each row execute function private.enforce_storage_limit();
