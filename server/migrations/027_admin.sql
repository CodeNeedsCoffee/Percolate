-- What the admin page does, as functions that check for an admin with a second factor. Admins
-- never get codes, links, tokens or anyone's listening history from here. Run after 026.

-- ---------- audit log ----------
create table private.audit_log (
  id      bigint generated always as identity primary key,
  at      timestamptz not null default now(),
  actor   uuid,
  action  text not null,
  subject uuid,
  detail  jsonb not null default '{}'
);

create function private.must_admin() returns void
language plpgsql stable security definer set search_path = '' as $$
begin
  if not private.is_staff() or not private.mfa_ok() then
    raise exception 'not allowed' using errcode = '42501';
  end if;
end $$;

create function private.audit(p_action text, p_subject uuid default null, p_detail jsonb default '{}') returns void
language sql security definer set search_path = '' as $$
  insert into private.audit_log (actor, action, subject, detail) values (auth.uid(), p_action, p_subject, p_detail)
$$;

-- for what the server does itself on an admin's behalf
create function admin_note(p_action text, p_subject uuid default null) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  perform private.audit(p_action, p_subject);
end $$;

create function admin_audit(p_limit int default 200) returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(x), '[]') from (
    select l.at, a.display_name as actor, l.action, coalesce(s.display_name, k.title) as subject, l.detail
      from private.audit_log l
      left join public.profiles a on a.id = l.actor
      left join public.profiles s on s.id = l.subject
      left join public.books k on k.id = l.subject
     order by l.id desc limit least(greatest(p_limit, 1), 1000)) x);
end $$;

-- ---------- disabling a member ----------
create table private.disabled (
  user_id uuid primary key references public.profiles on delete cascade,
  at      timestamptz not null default now()
);

create or replace function private.mfa_ok() returns boolean
language plpgsql stable security definer set search_path = '' as $$
begin
  if not exists (select 1 from public.profiles where id = auth.uid())          -- never invited
     or exists (select 1 from private.disabled where user_id = auth.uid()) then
    return false;
  end if;
  -- users who enrolled a second factor must have used it in this session
  return coalesce(auth.jwt() ->> 'aal', '') = 'aal2'
      or not exists (select 1 from auth.mfa_factors f
                     where f.user_id = auth.uid() and f.status::text = 'verified');
end $$;

create or replace function private.is_staff() returns boolean
language sql stable security definer set search_path = '' as $$
  select private.strong() and exists (select 1 from private.staff where user_id = auth.uid())
     and not exists (select 1 from private.disabled where user_id = auth.uid())
$$;

create function admin_set_disabled(p_user uuid, p_disabled boolean) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  if p_user = auth.uid() then raise exception 'not yourself' using errcode = '22023'; end if;
  if p_disabled then
    if exists (select 1 from private.staff where user_id = p_user) then
      raise exception 'remove them as an admin first' using errcode = '22023';
    end if;
    insert into private.disabled (user_id) values (p_user) on conflict do nothing;
    delete from auth.sessions where user_id = p_user;
  else
    delete from private.disabled where user_id = p_user;
  end if;
  perform private.audit(case when p_disabled then 'member.disabled' else 'member.enabled' end, p_user);
end $$;

-- ---------- admins ----------
create function admin_set_admin(p_user uuid, p_admin boolean) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  lock table private.staff in exclusive mode;    -- two admins can't remove each other at once
  if p_admin then
    if exists (select 1 from public.account_limits where user_id = p_user)
       or exists (select 1 from private.disabled where user_id = p_user) then
      raise exception 'this account cannot be an admin' using errcode = '22023';
    end if;
    insert into private.staff values (p_user) on conflict do nothing;
  else
    if not exists (select 1 from private.staff where user_id <> p_user) then
      raise exception 'make someone else an admin first' using errcode = '22023';
    end if;
    delete from private.staff where user_id = p_user;
  end if;
  perform private.audit(case when p_admin then 'admin.added' else 'admin.removed' end, p_user);
end $$;

-- ---------- members and their devices ----------
create function admin_members() returns jsonb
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

create function admin_sign_out(p_user uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  delete from auth.sessions where user_id = p_user;
  delete from public.push_tokens where user_id = p_user;
  perform private.audit('member.signed_out', p_user);
end $$;

create function admin_remove_device(p_device uuid) returns void
language plpgsql security definer set search_path = '' as $$
declare who uuid;
begin
  perform private.must_admin();
  delete from public.devices where id = p_device returning user_id into who;
  if who is null then raise exception 'no such device' using errcode = 'P0002'; end if;
  perform private.audit('device.removed', who);
end $$;

-- null puts the member back on the server's default
create function admin_set_storage(p_user uuid, p_bytes bigint) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  if p_bytes is null then
    delete from public.storage_limits where user_id = p_user;
  else
    insert into public.storage_limits (user_id, limit_bytes) values (p_user, p_bytes)
    on conflict (user_id) do update set limit_bytes = excluded.limit_bytes;
  end if;
  perform private.audit('member.storage', p_user, jsonb_build_object('bytes', p_bytes));
end $$;

-- ---------- invites ----------
create function admin_invites() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(x order by x.created_at desc), '[]') from (
    select i.id, p.display_name as created_by, i.created_at, i.expires_at
      from public.invites i join public.profiles p on p.id = i.created_by
     where i.used_at is null and i.revoked_at is null and i.expires_at > now()) x);
end $$;

-- ---------- books ----------
create function admin_books(p_query text default '', p_offset int default 0, p_filter text default '') returns jsonb
language plpgsql stable security definer set search_path = '' as $$
declare needle text := '%' || replace(replace(replace(coalesce(p_query, ''), '\', '\\'), '%', '\%'), '_', '\_') || '%';
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(x), '[]') from (
    select k.id, k.title, k.subtitle, k.description, k.language, k.min_age, k.audience, k.spice, k.isbn, k.asin, k.work_id,
      k.visibility, k.deleted_at, k.offered_to_admin, o.display_name as owner,
      coalesce((select jsonb_agg(p.name order by b.ordinal) from public.book_people b join public.people p on p.id = b.person_id
        where b.book_id = k.id and b.role = 'author'), '[]') as authors,
      coalesce((select jsonb_agg(p.name order by b.ordinal) from public.book_people b join public.people p on p.id = b.person_id
        where b.book_id = k.id and b.role = 'narrator'), '[]') as narrators,
      (select s.name from public.book_series bs join public.series s on s.id = bs.series_id where bs.book_id = k.id limit 1) as series,
      (select bs.sequence from public.book_series bs where bs.book_id = k.id limit 1) as sequence,
      coalesce((select jsonb_agg(t.tag order by t.tag) from public.book_tags t where t.book_id = k.id), '[]') as tags,
      coalesce((select jsonb_agg(w.warning order by w.warning) from public.book_warnings w where w.book_id = k.id), '[]') as warnings,
      (select count(*) from public.chapters c where c.book_id = k.id) as chapters
    from public.books k left join public.profiles o on o.id = k.owner_id
    where case p_filter when 'deleted' then k.deleted_at is not null
                        when 'offered' then k.offered_to_admin and k.deleted_at is null
                        when 'unrated' then k.min_age is null and k.deleted_at is null
                        else k.deleted_at is null end
      and (k.title ilike needle
        or exists (select 1 from public.book_people b join public.people p on p.id = b.person_id where b.book_id = k.id and p.name ilike needle)
        or exists (select 1 from public.book_series bs join public.series s on s.id = bs.series_id where bs.book_id = k.id and s.name ilike needle))
    order by lower(k.title), k.id offset greatest(p_offset, 0) limit 50) x);
end $$;

-- Changes only the keys given. The same patch can be applied to many books, except the title.
create function admin_edit_books(p_books uuid[], p_patch jsonb) returns void
language plpgsql security definer set search_path = '' as $$
declare b uuid; n text; i int; found_id uuid; kind text;
begin
  perform private.must_admin();
  if cardinality(p_books) > 1 and p_patch ?| array['title', 'isbn', 'asin', 'sequence'] then
    raise exception 'edit these one book at a time' using errcode = '22023';
  end if;
  foreach b in array p_books loop
    update public.books set
      title       = case when p_patch ? 'title' then p_patch ->> 'title' else title end,
      subtitle    = case when p_patch ? 'subtitle' then nullif(p_patch ->> 'subtitle', '') else subtitle end,
      description = case when p_patch ? 'description' then nullif(p_patch ->> 'description', '') else description end,
      language    = case when p_patch ? 'language' then nullif(p_patch ->> 'language', '') else language end,
      min_age     = case when p_patch ? 'min_age' then (p_patch ->> 'min_age')::smallint else min_age end,
      audience    = case when p_patch ? 'audience' then nullif(p_patch ->> 'audience', '')::public.audience else audience end,
      spice       = case when p_patch ? 'spice' then (p_patch ->> 'spice')::smallint else spice end,
      isbn        = case when p_patch ? 'isbn' then nullif(p_patch ->> 'isbn', '') else isbn end,
      asin        = case when p_patch ? 'asin' then nullif(p_patch ->> 'asin', '') else asin end
    where id = b;
    if not found then raise exception 'no such book' using errcode = 'P0002'; end if;

    if p_patch ? 'tags' then
      delete from public.book_tags where book_id = b;
      insert into public.book_tags
        select distinct b, lower(btrim(t)) from jsonb_array_elements_text(p_patch -> 'tags') t where btrim(t) <> '';
    end if;
    if p_patch ? 'warnings' then
      delete from public.book_warnings where book_id = b;
      insert into public.book_warnings select distinct b, w from jsonb_array_elements_text(p_patch -> 'warnings') w;
    end if;
    foreach kind in array array['authors', 'narrators'] loop
      if p_patch ? kind then
        delete from public.book_people where book_id = b and role = rtrim(kind, 's');
        i := 0;
        for n in select btrim(v) from jsonb_array_elements_text(p_patch -> kind) v where btrim(v) <> '' loop
          select id into found_id from public.people where lower(name) = lower(n) order by id limit 1;
          if found_id is null then insert into public.people (name) values (n) returning id into found_id; end if;
          insert into public.book_people values (b, found_id, rtrim(kind, 's'), i) on conflict do nothing;
          i := i + 1;
        end loop;
      end if;
    end loop;
    if p_patch ? 'series' then
      delete from public.book_series where book_id = b;
      n := btrim(coalesce(p_patch ->> 'series', ''));
      if n <> '' then
        select id into found_id from public.series where lower(name) = lower(n) order by id limit 1;
        if found_id is null then insert into public.series (name) values (n) returning id into found_id; end if;
        insert into public.book_series values (b, found_id, (p_patch ->> 'sequence')::numeric);
      end if;
    elsif p_patch ? 'sequence' then
      update public.book_series set sequence = (p_patch ->> 'sequence')::numeric where book_id = b;
    end if;
    perform private.audit('book.edited', b, jsonb_build_object('fields', (select jsonb_agg(k) from jsonb_object_keys(p_patch) k)));
  end loop;
end $$;

create function admin_trash_book(p_book uuid, p_restore boolean default false) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  update public.books set deleted_at = case when p_restore then null else now() end where id = p_book;
  if not found then raise exception 'no such book' using errcode = 'P0002'; end if;
  perform private.audit(case when p_restore then 'book.restored' else 'book.deleted' end, p_book);
end $$;

-- [{"title": "...", "start_ms": 0}]; each chapter ends where the next begins
create function admin_set_chapters(p_book uuid, p_chapters jsonb) returns void
language plpgsql security definer set search_path = '' as $$
declare total bigint;
begin
  perform private.must_admin();
  select duration_ms into total from public.books where id = p_book;
  if total is null then raise exception 'this book has no known length' using errcode = '22023'; end if;
  delete from public.chapters where book_id = p_book;
  insert into public.chapters (book_id, ordinal, title, start_ms, end_ms)
    select p_book, row_number() over w - 1, c ->> 'title', (c ->> 'start_ms')::bigint,
           coalesce(lead((c ->> 'start_ms')::bigint) over w, total)
      from jsonb_array_elements(p_chapters) c
    window w as (order by (c ->> 'start_ms')::bigint);
  perform private.audit('book.chapters', p_book);
end $$;

create function admin_chapters(p_book uuid) returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(jsonb_build_object('title', title, 'start_ms', start_ms) order by ordinal), '[]')
            from public.chapters where book_id = p_book);
end $$;

-- editions of one story share a "work"; joining moves the second book to the first one's
create function admin_join_editions(p_book uuid, p_other uuid) returns void
language plpgsql security definer set search_path = '' as $$
declare w uuid;
begin
  perform private.must_admin();
  select work_id into w from public.books where id = p_book;
  update public.books set work_id = w where id = p_other and w is not null;
  if not found then raise exception 'no such book' using errcode = 'P0002'; end if;
  perform private.audit('book.joined', p_other);
end $$;

create function admin_split_edition(p_book uuid) returns void
language plpgsql security definer set search_path = '' as $$
declare w uuid;
begin
  perform private.must_admin();
  insert into public.works (title) select title from public.books where id = p_book returning id into w;
  if w is null then raise exception 'no such book' using errcode = 'P0002'; end if;
  update public.books set work_id = w where id = p_book;
  perform private.audit('book.split', p_book);
end $$;

-- ---------- the same file stored twice ----------
create function admin_duplicates() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(d.copies), '[]') from (
    select (select jsonb_agg(c) from (
              select k.id, k.title, o.display_name as owner, sum(m2.size_bytes) as size_bytes, min(m2.storage_key) as path
                from public.media_files m2 join public.books k on k.id = m2.book_id
                left join public.profiles o on o.id = k.owner_id
               where m2.sha256 = m.sha256 and k.deleted_at is null
               group by k.id, k.title, o.display_name order by min(k.created_at)) c) as copies
      from public.media_files m join public.books b on b.id = m.book_id
     where m.sha256 is not null and b.deleted_at is null
     group by m.sha256 having count(distinct m.storage_key) > 1 limit 100) d);
end $$;

-- ---------- why can't they see this book? ----------
create function admin_why(p_user uuid, p_book uuid) returns jsonb
language plpgsql security definer set search_path = '' as $$
declare
  was text := current_setting('request.jwt.claims', true);
  k public.books; l public.account_limits; reasons text[] := '{}'; can boolean; age int;
begin
  perform private.must_admin();
  select * into k from public.books where id = p_book;
  if k.id is null then raise exception 'no such book' using errcode = 'P0002'; end if;
  -- ask the real rule as that member, then put the admin back
  perform set_config('request.jwt.claims', json_build_object('sub', p_user, 'role', 'authenticated', 'aal', 'aal2')::text, true);
  can := private.can_read_book(p_book);
  if k.owner_id = p_user then reasons := reasons || 'It is their own book.'::text; end if;
  if k.deleted_at is not null then reasons := reasons || 'The book was deleted.'::text; end if;
  if k.owner_id is distinct from p_user and k.visibility <> 'public' and private.blocked_with(k.owner_id) then
    reasons := reasons || 'One of them has blocked the other.'::text;
  end if;
  if exists (select 1 from public.book_rules r where r.book_id = p_book and not r.allow
              and (r.person_id = p_user or private.in_access_group(r.group_id))) then
    reasons := reasons || 'The owner has blocked this title for them.'::text;
  end if;
  select * into l from public.account_limits where user_id = p_user;
  if l.user_id is not null and not private.within_limits(p_book) then
    age := coalesce(k.min_age, private.suggested_age(p_book));
    reasons := reasons || case when age is null and l.hide_unrated then 'It has no age rating, and unrated books are hidden for them.'
                               when age > l.max_age then format('It is rated %s and up, above their limit of %s.', age, l.max_age)
                               else 'Its spice level, a tag or a warning is outside their limits.' end;
  end if;
  if not can and cardinality(reasons) = 0 then
    reasons := reasons || 'Nothing shares it with them: it is not public and not in a library shared with them.'::text;
  end if;
  if exists (select 1 from private.disabled where user_id = p_user) then
    can := false;
    reasons := reasons || 'Their account is disabled.'::text;
  end if;
  perform set_config('request.jwt.claims', was, true);
  return jsonb_build_object('can_read', can, 'reasons', to_jsonb(reasons));
end $$;

-- ---------- reports ----------
create function admin_reports() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(x order by x.created_at), '[]') from (
    select r.id, r.subject_type, r.subject_id, r.reason, r.created_at, p.display_name as reporter,
      case r.subject_type
        when 'review'   then (select body from public.reviews where id = r.subject_id)
        when 'post'     then (select body from public.group_posts where id = r.subject_id)
        when 'bookmark' then (select note from public.bookmarks where id = r.subject_id)
        when 'profile'  then (select display_name || ' (@' || username || ')' from public.profiles where id = r.subject_id)
        when 'book'     then (select title from public.books where id = r.subject_id)
        when 'plugin'   then (select name from public.plugins where id = r.subject_id) end as content,
      case r.subject_type
        when 'review'   then (select a.display_name from public.reviews s join public.profiles a on a.id = s.user_id where s.id = r.subject_id)
        when 'post'     then (select a.display_name from public.group_posts s join public.profiles a on a.id = s.author_id where s.id = r.subject_id)
        when 'bookmark' then (select a.display_name from public.bookmarks s join public.profiles a on a.id = s.user_id where s.id = r.subject_id)
        when 'book'     then (select a.display_name from public.books s join public.profiles a on a.id = s.owner_id where s.id = r.subject_id) end as author
    from public.reports r join public.profiles p on p.id = r.reporter_id
    where r.resolved_at is null) x);
end $$;

-- resolves a report, first removing what was reported if asked
create function admin_close_report(p_report uuid, p_remove boolean) returns void
language plpgsql security definer set search_path = '' as $$
declare r public.reports;
begin
  perform private.must_admin();
  select * into r from public.reports where id = p_report;
  if r.id is null then raise exception 'no such report' using errcode = 'P0002'; end if;
  if p_remove then
    case r.subject_type
      when 'review'   then delete from public.reviews where id = r.subject_id;
      when 'post'     then delete from public.group_posts where id = r.subject_id;
      when 'bookmark' then delete from public.bookmarks where id = r.subject_id;
      when 'book'     then update public.books set deleted_at = now() where id = r.subject_id;
      when 'plugin'   then update public.plugins set approved_at = null where id = r.subject_id;
      else raise exception 'disable or remove the member instead' using errcode = '22023';
    end case;
  end if;
  update public.reports set resolved_at = now()
   where subject_type = r.subject_type and subject_id = r.subject_id and (p_remove or id = r.id) and resolved_at is null;
  perform private.audit(case when p_remove then 'report.removed' else 'report.dismissed' end, r.subject_id,
                        jsonb_build_object('type', r.subject_type));
end $$;

-- ---------- settings ----------
insert into public.server_settings values
  ('server_name', '""'), ('contact', '""'), ('notice', '""'), ('nightly_hour', '3'),
  ('member_defaults', '{"can_upload": false, "can_share": false, "invite_limit": 0}')
on conflict do nothing;

create function admin_settings() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select jsonb_object_agg(key, value) from public.server_settings);
end $$;

create function admin_save_settings(p_settings jsonb) returns void
language plpgsql security definer set search_path = '' as $$
declare k text; v jsonb;
begin
  perform private.must_admin();
  for k, v in select * from jsonb_each(p_settings) loop
    if not (case
        when k = 'max_streams' then jsonb_typeof(v) = 'number' and v::text::numeric between 1 and 1000
        when k = 'default_storage_bytes' then jsonb_typeof(v) = 'number' and v::text::numeric >= 0
        when k = 'nightly_hour' then jsonb_typeof(v) = 'number' and v::text::numeric between 0 and 23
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

-- what members may read of the settings
create function server_notice() returns jsonb
language sql stable security definer set search_path = '' as $$
  select coalesce(jsonb_object_agg(key, value), '{}') from public.server_settings
   where key in ('notice', 'contact') and private.mfa_ok()
$$;

create function private.apply_member_defaults() returns trigger
language plpgsql security definer set search_path = '' as $$
declare d jsonb;
begin
  select value into d from public.server_settings where key = 'member_defaults';
  -- no row already means none of these
  if (d ->> 'can_upload')::boolean or (d ->> 'can_share')::boolean or (d ->> 'invite_limit')::int > 0 then
    insert into public.member_permissions
    values (new.id, (d ->> 'can_upload')::boolean, (d ->> 'can_share')::boolean, (d ->> 'invite_limit')::int)
    on conflict do nothing;
  end if;
  return new;
end $$;
create trigger member_defaults after insert on public.profiles for each row execute function private.apply_member_defaults();
-- a child account starts with nothing, whatever the defaults say
create function private.no_child_permissions() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  delete from public.member_permissions where user_id = new.user_id;
  return new;
end $$;
create trigger no_permissions after insert on public.account_limits for each row execute function private.no_child_permissions();

-- ---------- jobs ----------
create function admin_job(p_job uuid, p_action text) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  if p_action = 'cancel' then
    update public.jobs set status = 'failed', error = 'cancelled', finished_at = now() where id = p_job and status = 'queued';
  elsif p_action = 'retry' then
    insert into public.jobs (kind, detail, created_by)
      select kind, detail, auth.uid() from public.jobs where id = p_job and status = 'failed';
  end if;
  if not found then raise exception 'not allowed for this job' using errcode = '22023'; end if;
  perform private.audit('job.' || p_action);
end $$;

create function private.tell_job_failed() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if new.status = 'failed' and old.status = 'running' then
    insert into public.notifications (user_id, event, data)
    select s.user_id, 'job.failed', jsonb_build_object('kind', new.kind) from private.staff s;
  end if;
  return new;
end $$;
create trigger tell_job_failed after update of status on public.jobs for each row execute function private.tell_job_failed();

create function admin_test_notice() returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  insert into public.notifications (user_id, event) values (auth.uid(), 'admin.test');
end $$;

-- ---------- release dates by hand, plugin approval ----------
create function admin_releases() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(x), '[]') from (
    select r.id, r.title, r.format, r.release_date, r.publisher, r.source, s.name as series, p.name as author
      from public.releases r left join public.series s on s.id = r.series_id left join public.people p on p.id = r.person_id
     order by r.release_date desc nulls first limit 200) x);
end $$;

create function admin_save_release(p_title text, p_format public.release_format, p_date date default null,
                                   p_series text default null, p_author text default null) returns void
language plpgsql security definer set search_path = '' as $$
declare s uuid; a uuid;
begin
  perform private.must_admin();
  if btrim(coalesce(p_series, '')) <> '' then
    select id into s from public.series where lower(name) = lower(btrim(p_series)) order by id limit 1;
    if s is null then insert into public.series (name) values (btrim(p_series)) returning id into s; end if;
  end if;
  if btrim(coalesce(p_author, '')) <> '' then
    select id into a from public.people where lower(name) = lower(btrim(p_author)) order by id limit 1;
    if a is null then insert into public.people (name) values (btrim(p_author)) returning id into a; end if;
  end if;
  insert into public.releases (source, external_id, format, title, release_date, series_id, person_id)
  values ('manual', gen_random_uuid()::text, p_format, p_title, p_date, s, a);
  perform private.audit('release.added');
end $$;

create function admin_delete_release(p_release uuid) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  delete from public.releases where id = p_release and source = 'manual';
  if not found then raise exception 'only releases added by hand can be removed' using errcode = '22023'; end if;
  perform private.audit('release.removed');
end $$;

create function admin_plugins() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return (select coalesce(jsonb_agg(x order by x.name), '[]') from (
    select p.id, p.slug, p.name, p.webhook_url, p.scopes, p.approved_at,
           (select count(*) from public.plugin_installs i where i.plugin_id = p.id) as installs
      from public.plugins p) x);
end $$;

create function admin_approve_plugin(p_plugin uuid, p_approved boolean) returns void
language plpgsql security definer set search_path = '' as $$
begin
  perform private.must_admin();
  update public.plugins set approved_at = case when p_approved then now() end where id = p_plugin;
  if not found then raise exception 'no such plugin' using errcode = 'P0002'; end if;
  perform private.audit(case when p_approved then 'plugin.approved' else 'plugin.withdrawn' end);
end $$;

-- ---------- tidying names ----------
-- kind: 'people', 'series' or 'tags'
create function admin_names(p_kind text) returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  if p_kind = 'people' then
    return (select coalesce(jsonb_agg(x order by lower(x.name)), '[]') from (
      select p.id::text as id, p.name, (select count(*) from public.book_people b where b.person_id = p.id) as books from public.people p) x);
  elsif p_kind = 'series' then
    return (select coalesce(jsonb_agg(x order by lower(x.name)), '[]') from (
      select s.id::text as id, s.name, (select count(*) from public.book_series b where b.series_id = s.id) as books from public.series s) x);
  end if;
  return (select coalesce(jsonb_agg(x order by x.name), '[]') from (
    select tag as id, tag as name, count(*) as books from public.book_tags group by tag) x);
end $$;

-- renames one; giving the name of another merges the two
create function admin_rename(p_kind text, p_id text, p_name text) returns void
language plpgsql security definer set search_path = '' as $$
declare new_name text := btrim(p_name); old uuid; keep uuid;
begin
  perform private.must_admin();
  if new_name = '' then raise exception 'a name is needed' using errcode = '22023'; end if;
  if p_kind = 'tags' then
    new_name := lower(new_name);
    if new_name = p_id then return; end if;
    insert into public.book_tags select book_id, new_name from public.book_tags where tag = p_id on conflict do nothing;
    delete from public.book_tags where tag = p_id;
  elsif p_kind = 'people' then
    old := p_id::uuid;
    select id into keep from public.people where lower(name) = lower(new_name) and id <> old order by id limit 1;
    if keep is null then
      update public.people set name = new_name where id = old;
    else
      insert into public.book_people select book_id, keep, role, ordinal from public.book_people where person_id = old on conflict do nothing;
      delete from public.book_people where person_id = old;
      insert into public.follows (user_id, person_id) select user_id, keep from public.follows where person_id = old on conflict do nothing;
      update public.releases set person_id = keep where person_id = old;
      delete from public.people where id = old;
    end if;
  elsif p_kind = 'series' then
    old := p_id::uuid;
    select id into keep from public.series where lower(name) = lower(new_name) and id <> old order by id limit 1;
    if keep is null then
      update public.series set name = new_name where id = old;
    else
      insert into public.book_series select book_id, keep, sequence from public.book_series where series_id = old on conflict do nothing;
      delete from public.book_series where series_id = old;
      insert into public.follows (user_id, series_id) select user_id, keep from public.follows where series_id = old on conflict do nothing;
      update public.releases set series_id = keep where series_id = old;
      delete from public.series where id = old;
    end if;
  else
    raise exception 'unknown kind' using errcode = '22023';
  end if;
  perform private.audit('names.renamed', null, jsonb_build_object('kind', p_kind, 'name', new_name));
end $$;

-- ---------- KOReader logins and Kindle sends ----------
create function admin_deliveries() returns jsonb
language plpgsql stable security definer set search_path = '' as $$
begin
  perform private.must_admin();
  return jsonb_build_object(
    'kindle', (select coalesce(jsonb_agg(x), '[]') from (
      select d.id, p.display_name as member, k.title, d.status, d.error, d.created_at
        from public.ebook_deliveries d join public.profiles p on p.id = d.user_id
        join public.media_files m on m.id = d.file_id join public.books k on k.id = m.book_id
       where d.status <> 'sent' order by d.created_at desc limit 100) x),
    'koreader', (select coalesce(jsonb_agg(x), '[]') from (
      select c.username, c.user_id, c.device_id, p.display_name as member, d.name as device, c.revoked_at
        from public.koreader_credentials c join public.profiles p on p.id = c.user_id
        join public.devices d on d.id = c.device_id order by p.display_name) x));
end $$;

create function admin_revoke_koreader(p_username text) returns void
language plpgsql security definer set search_path = '' as $$
declare who uuid;
begin
  perform private.must_admin();
  update public.koreader_credentials set revoked_at = now() where username = p_username and revoked_at is null returning user_id into who;
  if who is null then raise exception 'no such login' using errcode = 'P0002'; end if;
  perform private.audit('koreader.revoked', who);
end $$;

-- so the page can tell someone who isn't an admin, before asking them for a second factor
create function admin_check() returns boolean
language sql stable security definer set search_path = '' as $$
  select exists (select 1 from private.staff where user_id = auth.uid())
$$;

-- signed-in members may call these; each of the others checks for an admin itself
do $$
declare f text;
begin
  for f in select p.oid::regprocedure::text from pg_proc p join pg_namespace n on n.oid = p.pronamespace
            where n.nspname = 'public' and (p.proname like 'admin\_%' or p.proname = 'server_notice') loop
    execute format('revoke execute on function %s from public, anon', f);
    execute format('grant execute on function %s to authenticated', f);
  end loop;
end $$;
revoke execute on function private.audit(text, uuid, jsonb) from public, authenticated;
