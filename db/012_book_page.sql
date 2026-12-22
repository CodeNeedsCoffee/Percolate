-- Half-star ratings, the recording last used for each story, and ratings from other sites. Run after 011.

alter table reviews drop constraint reviews_rating_check;
alter table reviews alter column rating type numeric(2,1);
alter table reviews add constraint reviews_rating_check check (rating between 0.5 and 5 and rating * 2 = trunc(rating * 2));

create table story_choices (
  user_id uuid not null references profiles on delete cascade,
  work_id uuid not null references works on delete cascade,
  book_id uuid not null references books on delete cascade,
  chosen_at timestamptz not null default now(),
  primary key (user_id, work_id)
);

-- written by the server only, shown per source and never blended into members' ratings
create table external_ratings (
  work_id    uuid not null references works on delete cascade,
  source     text not null check (source in ('openlibrary','hardcover','googlebooks')),
  average    numeric(3,2) not null check (average between 0 and 5),
  votes      integer not null check (votes >= 0),
  url        text not null check (url like 'https://%'),     -- link back to the source
  fetched_at timestamptz not null default now(),
  primary key (work_id, source)
);

alter table story_choices enable row level security;
alter table external_ratings enable row level security;
revoke all on story_choices, external_ratings from anon;
revoke insert, update, delete on external_ratings from authenticated;
create policy require_mfa on story_choices as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy require_mfa on external_ratings as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy own on story_choices for all to authenticated using (user_id = auth.uid())
  with check (user_id = auth.uid() and private.can_read_book(book_id)
              and exists (select 1 from books b where b.id = book_id and b.work_id = story_choices.work_id));
create policy read on external_ratings for select to authenticated
  using (exists (select 1 from works w where w.id = work_id));
