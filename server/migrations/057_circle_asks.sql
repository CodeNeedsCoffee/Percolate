-- Asking friends into a circle. They answer; nobody is added without saying yes.
create table group_asks (
  group_id   uuid not null references groups on delete cascade,
  user_id    uuid not null references profiles on delete cascade,
  asked_by   uuid not null references profiles on delete cascade,
  created_at timestamptz not null default now(),
  primary key (group_id, user_id)
);
create index on group_asks (user_id);
alter table group_asks enable row level security;
revoke all on group_asks from anon, authenticated;

-- the owner's friends, and where each stands with this circle
create function circle_friends(p_group uuid) returns table (user_id uuid, name text, member boolean, asked boolean)
language plpgsql stable security definer set search_path = '' as $$
begin
  if not private.mfa_ok() or not exists (select 1 from public.groups g where g.id = p_group and g.owner_id = auth.uid()) then
    raise exception 'not allowed' using errcode = '42501';
  end if;
  return query
    select p.id, p.display_name,
           exists (select 1 from public.group_members m where m.group_id = p_group and m.user_id = p.id),
           exists (select 1 from public.group_asks a where a.group_id = p_group and a.user_id = p.id)
      from public.friendships f
      join public.profiles p on p.id = case when f.user_a = auth.uid() then f.user_b else f.user_a end
     where auth.uid() in (f.user_a, f.user_b) and f.accepted_at is not null and not private.blocked_with(p.id)
     order by lower(p.display_name), p.id;
end $$;

create function ask_to_circle(p_group uuid, p_people uuid[]) returns int
language plpgsql security definer set search_path = '' as $$
declare circle text; person uuid; asked int := 0;
begin
  select g.name into circle from public.groups g where g.id = p_group and g.owner_id = auth.uid();
  if circle is null or not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  if cardinality(p_people) > 100 then raise exception 'too many at once' using errcode = '22023'; end if;
  foreach person in array p_people loop
    if not private.is_friend(person) or private.blocked_with(person) then
      raise exception 'only friends can be invited' using errcode = '42501';
    end if;
    continue when exists (select 1 from public.group_members m where m.group_id = p_group and m.user_id = person);
    insert into public.group_asks (group_id, user_id, asked_by) values (p_group, person, auth.uid())
      on conflict do nothing;
    if found then
      asked := asked + 1;
      perform private.tell(person, 'circle.invite', jsonb_build_object('circle', circle));
    end if;
  end loop;
  return asked;
end $$;

create function my_circle_asks() returns table (group_id uuid, circle text, name text, members int)
language sql stable security definer set search_path = '' as $$
  select g.id, g.name, p.display_name,
         (select count(*)::int from public.group_members m where m.group_id = g.id)
    from public.group_asks a
    join public.groups g on g.id = a.group_id
    join public.profiles p on p.id = a.asked_by
   where a.user_id = auth.uid() and private.mfa_ok() and not private.blocked_with(a.asked_by)
   order by a.created_at desc
$$;

create function answer_circle_ask(p_group uuid, p_accept boolean) returns void
language plpgsql security definer set search_path = '' as $$
declare asker uuid; circle text;
begin
  if not private.mfa_ok() then raise exception 'not allowed' using errcode = '42501'; end if;
  delete from public.group_asks a where a.group_id = p_group and a.user_id = auth.uid() returning a.asked_by into asker;
  if asker is null or (p_accept and private.blocked_with(asker)) then
    raise exception 'that invite is gone' using errcode = '42501';
  end if;
  if not p_accept then return; end if;
  -- a limited account still needs its guardian's approval: the membership rule says so
  insert into public.group_members (group_id, user_id) values (p_group, auth.uid()) on conflict do nothing;
  select g.name into circle from public.groups g where g.id = p_group;
  perform private.tell(asker, 'circle.joined', jsonb_build_object('circle', circle));
end $$;

-- however someone gets in, a waiting invite has nothing left to ask
create function private.forget_ask() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  delete from public.group_asks where group_id = new.group_id and user_id = new.user_id;
  return new;
end $$;
create trigger forget_ask after insert on group_members for each row execute function private.forget_ask();

revoke execute on function circle_friends(uuid), ask_to_circle(uuid, uuid[]), my_circle_asks(), answer_circle_ask(uuid, boolean) from public, anon;
grant execute on function circle_friends(uuid), ask_to_circle(uuid, uuid[]), my_circle_asks(), answer_circle_ask(uuid, boolean) to authenticated;
