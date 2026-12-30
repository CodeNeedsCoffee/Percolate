-- Which Google or Apple accounts are linked to each member, and unlinking one. The sign-in service
-- links them itself, by verified email address, and has no admin call to take one away.

create or replace function admin_members() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(x order by x.display_name), '[]') from (
    select p.id, p.username, p.display_name, p.created_at, u.email,
      exists (select 1 from private.staff s where s.user_id = p.id) as admin,
      l.user_id is not null as child, g.display_name as guardian, l.max_age, l.max_spice, l.social_open,
      exists (select 1 from private.disabled d where d.user_id = p.id) as disabled,
      exists (select 1 from auth.mfa_factors f where f.user_id = p.id and f.status::text = 'verified') as second_factor,
      coalesce(m.can_upload, false) as can_upload, coalesce(m.can_share, false) as can_share,
      coalesce(m.invite_limit, 0) as invite_limit,
      exists (select 1 from public.library_access a join public.libraries lib on lib.id = a.library_id
        where lib.all_books and lib.owner_id = auth.uid() and a.person_id = p.id) as sees_my_books,
      coalesce((select jsonb_agg(jsonb_build_object('provider', i.provider, 'email', i.identity_data ->> 'email',
                  'last_used', i.last_sign_in_at) order by i.provider)
                from auth.identities i where i.user_id = p.id and i.provider not in ('email', 'phone')), '[]') as sign_ins,
      private.storage_used(p.id) as storage_used,
      nullif(private.storage_limit(p.id), 4611686018427387904) as storage_limit,
      greatest(u.last_sign_in_at, (select max(d.last_seen_at) from public.devices d where d.user_id = p.id)) as last_seen,
      coalesce((select jsonb_agg(jsonb_build_object('id', d.id, 'name', d.name, 'platform', d.platform, 'last_seen', d.last_seen_at)
                  order by d.last_seen_at desc) from public.devices d where d.user_id = p.id), '[]') as devices
    from public.profiles p
    join auth.users u on u.id = p.id
    left join public.member_permissions m on m.user_id = p.id
    left join public.account_limits l on l.user_id = p.id
    left join public.profiles g on g.id = l.guardian_id) x);
end $$;

-- Signs them out too, or whoever was using that account would stay in.
create function admin_unlink_sign_in(p_user uuid, p_provider text) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  if p_provider in ('email', 'phone') then
    raise exception 'the emailed code can''t be unlinked' using errcode = '22023';
  end if;
  delete from auth.identities where user_id = p_user and provider = p_provider;
  if not found then raise exception 'not linked' using errcode = 'P0002'; end if;
  update auth.users u set raw_app_meta_data = u.raw_app_meta_data
      || jsonb_build_object('providers', coalesce(u.raw_app_meta_data -> 'providers', '[]') - p_provider)
      || case when u.raw_app_meta_data ->> 'provider' = p_provider then '{"provider": "email"}'::jsonb else '{}' end
    where u.id = p_user;
  delete from auth.sessions where user_id = p_user;
  delete from public.push_tokens where user_id = p_user;
  perform private.audit('member.unlinked', p_user, jsonb_build_object('provider', p_provider));
end $$;

revoke execute on function admin_unlink_sign_in(uuid, text) from public, anon;
grant execute on function admin_unlink_sign_in(uuid, text) to authenticated, service_role;
