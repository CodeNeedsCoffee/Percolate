-- Per-user app preferences, starting with the order of Home sections and which are hidden. Run after 013.

create table preferences (
  user_id     uuid primary key references profiles on delete cascade,
  home_order  text[] not null default '{}',     -- section names, first on top; unlisted keep the default order
  home_hidden text[] not null default '{}',
  updated_at  timestamptz not null default now()
);
alter table preferences enable row level security;
revoke all on preferences from anon;
create policy require_mfa on preferences as restrictive for all to authenticated
  using ((select private.mfa_ok())) with check ((select private.mfa_ok()));
create policy own on preferences for all to authenticated using (user_id = auth.uid()) with check (user_id = auth.uid());
