-- Nothing backs up on its own until an admin turns backups on. The setting starts off on new
-- servers and on ones that were backing up before it existed.

insert into public.server_settings values ('backups_on', 'false') on conflict (key) do nothing;

create or replace function admin_save_settings(p_settings jsonb) returns void
language plpgsql security definer set search_path = '' as $$
declare k text; v jsonb;
begin
  perform private.must_admin();
  for k, v in select * from jsonb_each(p_settings) loop
    if not (case
        when k = 'max_streams' then jsonb_typeof(v) = 'number' and v::text::numeric between 1 and 1000
        when k = 'default_storage_bytes' then jsonb_typeof(v) = 'number' and v::text::numeric >= 0
        when k = 'nightly_hour' then jsonb_typeof(v) = 'number' and v::text::numeric between 0 and 23
        when k = 'backups_on' then jsonb_typeof(v) = 'boolean'
        when k in ('server_name', 'contact') then jsonb_typeof(v) = 'string' and length(v #>> '{}') <= 200
        when k = 'notice' then jsonb_typeof(v) = 'string' and length(v #>> '{}') <= 2000
        when k = 'member_defaults' then jsonb_typeof(v -> 'can_upload') = 'boolean'
             and jsonb_typeof(v -> 'can_share') = 'boolean' and jsonb_typeof(v -> 'invite_limit') = 'number'
        else false end) then
      raise exception 'that setting is not valid' using errcode = '22023';
    end if;
    insert into public.server_settings values (k, v) on conflict (key) do update set value = excluded.value;
  end loop;
  perform private.audit('settings.changed', null, p_settings);
end $$;
