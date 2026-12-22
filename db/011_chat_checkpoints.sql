-- Listen-together chat and reactions, and reading checkpoints in circles. Run after 010.

create table jam_messages (
  id          uuid primary key default gen_random_uuid(),
  jam_id      uuid not null references jam_sessions on delete cascade,
  user_id     uuid not null references profiles on delete cascade,
  body        text check (length(body) between 1 and 500),
  reaction    text check (length(reaction) between 1 and 16),
  position_ms bigint check (position_ms >= 0),           -- where in the book it was sent
  created_at  timestamptz not null default now(),
  check (num_nonnulls(body, reaction) = 1)
);
create index on jam_messages (jam_id, created_at);

-- chat is for people actually in the session, not just invited
create function private.joined_jam(j uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.jam_participants
                  where jam_id = j and user_id = auth.uid() and joined_at is not null)
$$;

create table group_checkpoints (
  id        uuid primary key default gen_random_uuid(),
  group_id  uuid not null,
  work_id   uuid not null,
  label     text not null check (length(label) between 1 and 100),   -- "Chapter 5"
  pct       numeric(6,3) not null check (pct between 0 and 100),     -- how far into the book that is
  due_on    date,
  foreign key (group_id, work_id) references group_books on delete cascade,
  unique (id, group_id)
);
create index on group_checkpoints (group_id, work_id, pct);

alter table group_posts add column checkpoint_id uuid references group_checkpoints on delete set null;

-- a post in a checkpoint's thread stays in its circle and is hidden at least that far
create function private.checkpoint_post() returns trigger
language plpgsql security definer set search_path = '' as $$
declare c public.group_checkpoints;
begin
  if new.checkpoint_id is null then return new; end if;
  select * into c from public.group_checkpoints where id = new.checkpoint_id and group_id = new.group_id;
  if c.id is null then raise exception 'not allowed' using errcode = '42501'; end if;
  new.work_id := c.work_id;
  new.spoiler_pct := greatest(coalesce(new.spoiler_pct, 0), c.pct);
  return new;
end $$;
create trigger checkpoint_post before insert or update of checkpoint_id on group_posts
  for each row execute function private.checkpoint_post();

create function private.runs_group(g uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from public.group_members
                  where group_id = g and user_id = auth.uid() and role in ('owner','moderator'))
$$;

alter table jam_messages enable row level security;
alter table group_checkpoints enable row level security;
revoke all on jam_messages, group_checkpoints from anon;
create policy require_mfa on jam_messages as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy require_mfa on group_checkpoints as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));

create policy read on jam_messages for select to authenticated
  using (private.joined_jam(jam_id) and not private.blocked_with(user_id));
create policy send on jam_messages for insert to authenticated
  with check (user_id = auth.uid() and private.joined_jam(jam_id)
              and exists (select 1 from jam_sessions s where s.id = jam_id and s.ended_at is null));
create policy remove on jam_messages for delete to authenticated
  using (user_id = auth.uid() or exists (select 1 from jam_sessions s where s.id = jam_id and s.host_id = auth.uid()));

create policy read on group_checkpoints for select to authenticated using (private.is_member(group_id));
create policy run on group_checkpoints for all to authenticated
  using (private.runs_group(group_id)) with check (private.runs_group(group_id));

-- live delivery through Supabase Realtime, which applies the read policy above
do $$ begin
  if exists (select 1 from pg_publication where pubname = 'supabase_realtime') then
    alter publication supabase_realtime add table public.jam_messages;
  end if;
end $$;

-- chat is deleted 30 days after its session ends; an abandoned session counts from its last activity
create function private.purge_chat() returns integer
language sql security definer set search_path = '' as $$
  with gone as (
    delete from public.jam_messages m using public.jam_sessions s
     where s.id = m.jam_id
       and coalesce(s.ended_at, greatest(s.anchored_at,
             (select max(created_at) from public.jam_messages where jam_id = s.id))) < now() - interval '30 days'
    returning 1)
  select count(*)::int from gone
$$;
revoke execute on function private.purge_chat() from public, anon, authenticated;

-- run nightly where pg_cron is available (Supabase has it)
do $$ begin
  if exists (select 1 from pg_available_extensions where name = 'pg_cron')
     and current_database() = current_setting('cron.database_name', true) then
    create extension if not exists pg_cron;
    perform cron.schedule('purge-chat', '17 4 * * *', 'select private.purge_chat()');
  end if;
end $$;
