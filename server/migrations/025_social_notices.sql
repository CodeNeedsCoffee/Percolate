-- In-app notices for things other people do that need an answer or a look.
create function private.tell(p_user uuid, p_event text, p_data jsonb default '{}') returns void
language sql security definer set search_path = '' as $$
  insert into public.notifications (user_id, event, data)
  select p_user, p_event,
         p_data || jsonb_build_object('name', (select display_name from public.profiles where id = auth.uid()))
   where p_user <> auth.uid() and not private.blocked_with(p_user)
$$;

create function private.tell_friend() returns trigger
language plpgsql security definer set search_path = '' as $$
declare other uuid := case when new.user_a = auth.uid() then new.user_b else new.user_a end;
begin
  if tg_op = 'INSERT' and new.accepted_at is null then
    perform private.tell(other, 'friend.request');
  elsif tg_op = 'UPDATE' and old.accepted_at is null and new.accepted_at is not null then
    perform private.tell(other, 'friend.accepted');
  end if;
  return new;
end $$;
create trigger notify after insert or update on friendships for each row
  when (pg_trigger_depth() = 0) execute function private.tell_friend();

create function private.tell_jam() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if new.joined_at is null then perform private.tell(new.user_id, 'jam.invite'); end if;
  return new;
end $$;
create trigger notify after insert on jam_participants for each row execute function private.tell_jam();

create function private.tell_tandem() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if new.joined_at is null then
    perform private.tell(new.user_id, 'tandem.invite', (select jsonb_build_object('title', w.title)
      from public.tandems t join public.works w on w.id = t.work_id where t.id = new.tandem_id));
  end if;
  return new;
end $$;
create trigger notify after insert on tandem_members for each row execute function private.tell_tandem();

create function private.tell_checkpoint() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  perform private.tell(m.user_id, 'checkpoint.added', jsonb_build_object('label', new.label, 'circle', g.name))
     from public.group_members m join public.groups g on g.id = m.group_id
    where m.group_id = new.group_id;
  return new;
end $$;
create trigger notify after insert on group_checkpoints for each row execute function private.tell_checkpoint();
