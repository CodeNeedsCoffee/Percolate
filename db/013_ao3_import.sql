-- Details read from an uploaded AO3 download. Nothing here contacts AO3. Run after 012.
-- The server's importer refuses works carrying AO3's "Underage Sex" warning, whatever their rating.

alter table books add column source text check (source in ('ao3'));
alter table books add column source_url text check (source_url like 'https://archiveofourown.org/%');
alter table books add column source_rating text check (source_rating in ('general','teen','mature','explicit'));
alter table books add column word_count integer check (word_count >= 0);
alter table books add column is_complete boolean;
-- fan works belong to their authors: share them with chosen people, never with everyone
alter table books add constraint ao3_not_public check (source is distinct from 'ao3' or visibility <> 'public');

insert into content_warnings values ('not-stated', 'Author chose not to use warnings', 16);

create or replace function private.suggested_age(b uuid) returns smallint
language sql stable security definer set search_path = '' as $$
  select case when k.audience is null and k.source_rating is null and greatest(x.spice_age, x.warning_age) < 16 then null
              else greatest(x.audience_age, x.rating_age, x.spice_age, x.warning_age) end::smallint
    from public.books k,
    lateral (select
      case k.audience when 'children' then 0 when 'middle_grade' then 8 when 'young_adult' then 13
                      when 'new_adult' then 18 when 'adult' then 18 end as audience_age,
      case k.source_rating when 'general' then 0 when 'teen' then 13 when 'mature' then 16 when 'explicit' then 18 end as rating_age,
      case k.spice when 0 then 0 when 1 then 12 when 2 then 14 when 3 then 16 when 4 then 18 when 5 then 18 end as spice_age,
      (select max(w.min_age) from public.book_warnings bw join public.content_warnings w on w.slug = bw.warning
        where bw.book_id = k.id) as warning_age) x
   where k.id = b
$$;
