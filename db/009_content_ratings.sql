-- Spice level, audience, content warnings, and a suggested age worked out from them. Run after 008.

create type audience as enum ('children','middle_grade','young_adult','new_adult','adult');

alter table books add column audience audience;
-- 0 none, 1 kissing, 2 closed door, 3 some open door, 4 explicit, 5 very explicit; null = not said
alter table books add column spice smallint check (spice between 0 and 5);
grant update (audience, spice) on books to authenticated;

create table content_warnings (        -- a fixed list, so filtering is reliable
  slug    text primary key,
  label   text not null,
  min_age smallint not null check (min_age between 0 and 18)
);
insert into content_warnings values
 ('strong-language','Strong language',13), ('violence','Violence',12), ('graphic-violence','Graphic violence',16),
 ('death','Death and grief',10), ('animal-death','Animal death or harm',10), ('horror','Horror',14),
 ('bigotry','Racism or other bigotry',12), ('drug-use','Drug or alcohol misuse',16),
 ('eating-disorder','Eating disorders',14), ('pregnancy-loss','Pregnancy loss',16),
 ('abuse','Abuse',16), ('child-abuse','Child abuse',16), ('self-harm','Self-harm',16),
 ('suicide','Suicide',16), ('sexual-assault','Sexual assault',18);

create table book_warnings (
  book_id uuid not null references books on delete cascade,
  warning text not null references content_warnings,
  primary key (book_id, warning)
);

alter table account_limits add column max_spice smallint not null default 0 check (max_spice between 0 and 5);
grant update (max_spice) on account_limits to authenticated;       -- guardian only, by the 007 policy

-- Suggested from the categories. Without an audience it only ever raises a book to 16 or more,
-- so a mild warning alone can't make an unrated book look safe for a child.
create function private.suggested_age(b uuid) returns smallint
language sql stable security definer set search_path = '' as $$
  select case when k.audience is null and greatest(x.spice_age, x.warning_age) < 16 then null
              else greatest(x.audience_age, x.spice_age, x.warning_age) end::smallint
    from public.books k,
    lateral (select
      case k.audience when 'children' then 0 when 'middle_grade' then 8 when 'young_adult' then 13
                      when 'new_adult' then 18 when 'adult' then 18 end as audience_age,
      case k.spice when 0 then 0 when 1 then 12 when 2 then 14 when 3 then 16 when 4 then 18 when 5 then 18 end as spice_age,
      (select max(w.min_age) from public.book_warnings bw join public.content_warnings w on w.slug = bw.warning
        where bw.book_id = k.id) as warning_age) x
   where k.id = b
$$;

-- what the app shows: the owner's own figure if set, otherwise the suggestion
create function book_age(p_book uuid) returns table (suggested smallint, effective smallint)
language sql stable security definer set search_path = '' as $$
  select private.suggested_age(p_book), coalesce(k.min_age, private.suggested_age(p_book))
    from public.books k where k.id = p_book and private.mfa_ok() and private.can_read_book(p_book)
$$;
revoke execute on function book_age(uuid) from public, anon;
grant execute on function book_age(uuid) to authenticated;

create or replace function private.within_limits(b uuid) returns boolean
language sql stable security definer set search_path = '' as $$
  select not exists (
    select 1 from public.account_limits l, public.books k
     where l.user_id = auth.uid() and k.id = b
       and not exists (select 1 from public.limit_exceptions x where x.user_id = l.user_id and x.book_id = b)
       and ((coalesce(k.min_age, private.suggested_age(b)) is null and l.hide_unrated)
         or coalesce(k.min_age, private.suggested_age(b)) > l.max_age
         or k.spice > l.max_spice                                    -- applies whatever the age says
         or exists (select 1 from public.book_tags t where t.book_id = b and t.tag = any (l.blocked_tags))
         or exists (select 1 from public.book_warnings w where w.book_id = b and w.warning = any (l.blocked_tags))))
$$;

alter table content_warnings enable row level security;
alter table book_warnings enable row level security;
revoke all on content_warnings, book_warnings from anon;
create policy require_mfa on content_warnings as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy require_mfa on book_warnings as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy read on content_warnings for select to authenticated using (true);
create policy read on book_warnings for select to authenticated using (private.owns_book(book_id) or private.can_read_book(book_id));
create policy own on book_warnings for all to authenticated using (private.owns_book(book_id)) with check (private.owns_book(book_id));
