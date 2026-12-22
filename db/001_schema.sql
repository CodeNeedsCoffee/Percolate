-- Audiobook server schema for Supabase (PostgreSQL 17).
-- Audio and ebook bytes live in object storage; only their keys are stored here.
-- Positions are milliseconds for audio and a locator string for ebooks.

create extension if not exists pg_trgm with schema extensions;
create schema if not exists private;          -- not exposed through the API

create type book_visibility as enum ('private', 'public');
create type file_kind       as enum ('audio', 'ebook', 'cover');
create type medium          as enum ('audio', 'ebook');
create type share_scope     as enum ('private', 'friends', 'group', 'public');
create type group_role      as enum ('owner', 'moderator', 'member');
create type jam_control     as enum ('host', 'everyone');

-- ---------- people ----------
create table profiles (
  id           uuid primary key references auth.users on delete cascade,
  username     text not null unique check (username ~ '^[a-z0-9_]{3,30}$'),
  display_name text not null check (length(display_name) between 1 and 80),
  avatar_key   text,
  created_at   timestamptz not null default now()
);

-- one row per pair; requested_by says who asked
create table friendships (
  user_a       uuid not null references profiles on delete cascade,
  user_b       uuid not null references profiles on delete cascade,
  requested_by uuid not null,
  accepted_at  timestamptz,
  primary key (user_a, user_b),
  check (user_a < user_b),
  check (requested_by in (user_a, user_b))
);
create index on friendships (user_b);

create table blocks (
  blocker uuid not null references profiles on delete cascade,
  blocked uuid not null references profiles on delete cascade,
  primary key (blocker, blocked),
  check (blocker <> blocked)
);
create index on blocks (blocked);

create table devices (
  id           uuid primary key default gen_random_uuid(),
  user_id      uuid not null references profiles on delete cascade,
  name         text not null,
  platform     text not null check (platform in ('ios','android','web','koreader','other')),
  last_seen_at timestamptz not null default now()
);
create index on devices (user_id);

-- ---------- catalog ----------
-- A work is the story; a book is one edition (a particular recording or upload).
create table works (
  id    uuid primary key default gen_random_uuid(),
  title text not null
);

create table books (
  id          uuid primary key default gen_random_uuid(),
  work_id     uuid references works on delete set null,
  owner_id    uuid references profiles on delete cascade,   -- null = service catalog
  visibility  book_visibility not null default 'private',
  title       text not null,
  subtitle    text,
  description text,
  language    text,
  duration_ms bigint check (duration_ms >= 0),
  created_at  timestamptz not null default now()
);
create index on books (owner_id);
create index on books (work_id);
create index books_title_trgm on books using gin (title extensions.gin_trgm_ops);

-- access beyond ownership (purchase, loan, explicit share); written by the server only
create table book_grants (
  book_id    uuid not null references books on delete cascade,
  user_id    uuid not null references profiles on delete cascade,
  expires_at timestamptz,
  primary key (book_id, user_id)
);
create index on book_grants (user_id);

create table people (
  id   uuid primary key default gen_random_uuid(),
  name text not null
);
create table book_people (
  book_id   uuid not null references books on delete cascade,
  person_id uuid not null references people,
  role      text not null check (role in ('author','narrator')),
  ordinal   int  not null default 0,
  primary key (book_id, person_id, role)
);
create index on book_people (person_id);

create table series (
  id   uuid primary key default gen_random_uuid(),
  name text not null
);
create table book_series (
  book_id   uuid not null references books on delete cascade,
  series_id uuid not null references series,
  sequence  numeric,
  primary key (book_id, series_id)
);

-- written by the ingestion worker only, so nobody can point a row at another user's object
create table media_files (
  id              uuid primary key default gen_random_uuid(),
  book_id         uuid not null references books on delete cascade,
  kind            file_kind not null,
  ordinal         int not null default 0,
  storage_key     text not null unique,
  mime_type       text not null,
  size_bytes      bigint not null check (size_bytes > 0),
  duration_ms     bigint,
  sha256          bytea,
  koreader_digest text,                       -- KOReader's partial MD5 document id
  unique (book_id, kind, ordinal)
);
create index on media_files (koreader_digest) where koreader_digest is not null;

create table chapters (
  book_id  uuid not null references books on delete cascade,
  ordinal  int not null,
  title    text not null,
  start_ms bigint not null,
  end_ms   bigint not null,
  primary key (book_id, ordinal),
  check (end_ms > start_ms)
);

-- audio time <-> ebook place; without this the two percentages drift apart
create table sync_anchors (
  book_id       uuid not null references books on delete cascade,
  audio_ms      bigint not null,
  ebook_percent numeric(6,3) not null check (ebook_percent between 0 and 100),
  ebook_locator text,
  primary key (book_id, audio_ms)
);

-- ---------- progress, bookmarks, notes ----------
create table progress (
  user_id     uuid not null references profiles on delete cascade,
  book_id     uuid not null references books on delete cascade,
  medium      medium not null,
  position_ms bigint check (position_ms >= 0),
  locator     text,
  percent     numeric(6,3) not null check (percent between 0 and 100),
  device_id   uuid references devices on delete set null,
  recorded_at timestamptz not null,           -- when the device was at this position
  updated_at  timestamptz not null default now(),
  finished_at timestamptz,
  primary key (user_id, book_id, medium)
);
create index on progress (book_id);

create table progress_history (
  id          bigint generated always as identity primary key,
  user_id     uuid not null references profiles on delete cascade,
  book_id     uuid not null references books on delete cascade,
  medium      medium not null,
  position_ms bigint,
  locator     text,
  percent     numeric(6,3) not null,
  device_id   uuid,
  recorded_at timestamptz not null
);
create index on progress_history (user_id, book_id, recorded_at desc);

-- ---------- groups ----------
create table groups (
  id          uuid primary key default gen_random_uuid(),
  name        text not null check (length(name) between 1 and 100),
  description text,
  owner_id    uuid not null references profiles on delete cascade,
  is_public   boolean not null default false,
  created_at  timestamptz not null default now()
);

create table group_members (
  group_id  uuid not null references groups on delete cascade,
  user_id   uuid not null references profiles on delete cascade,
  role      group_role not null default 'member',
  joined_at timestamptz not null default now(),
  primary key (group_id, user_id)
);
create index on group_members (user_id);

create table group_invites (
  code       text primary key default replace(gen_random_uuid()::text, '-', ''),
  group_id   uuid not null references groups on delete cascade,
  expires_at timestamptz not null default now() + interval '7 days',
  uses_left  int not null default 10 check (uses_left >= 0)
);

create table group_books (
  group_id  uuid not null references groups on delete cascade,
  work_id   uuid not null references works on delete cascade,
  starts_on date,
  ends_on   date,
  primary key (group_id, work_id)
);

create table bookmarks (
  id          uuid primary key default gen_random_uuid(),
  user_id     uuid not null references profiles on delete cascade,
  book_id     uuid not null references books on delete cascade,
  position_ms bigint,
  locator     text,
  note        text check (length(note) <= 10000),
  scope       share_scope not null default 'private',
  group_id    uuid references groups on delete cascade,
  created_at  timestamptz not null default now(),
  check ((scope = 'group') = (group_id is not null)),
  check (position_ms is not null or locator is not null)
);
create index on bookmarks (user_id, book_id);
create index on bookmarks (book_id, position_ms) where scope <> 'private';

create table group_posts (
  id          uuid primary key default gen_random_uuid(),
  group_id    uuid not null references groups on delete cascade,
  work_id     uuid references works on delete set null,
  author_id   uuid not null references profiles on delete cascade,
  parent_id   uuid references group_posts on delete cascade,
  body        text not null check (length(body) between 1 and 10000),
  spoiler_pct numeric(6,3) check (spoiler_pct between 0 and 100),  -- hide until reader passes this
  created_at  timestamptz not null default now()
);
create index on group_posts (group_id, created_at desc);

-- who may see my progress in a book: a friend, or a group
create table progress_shares (
  id         uuid primary key default gen_random_uuid(),
  user_id    uuid not null references profiles on delete cascade,
  book_id    uuid not null references books on delete cascade,
  with_user  uuid references profiles on delete cascade,
  with_group uuid references groups on delete cascade,
  check (num_nonnulls(with_user, with_group) = 1),
  unique nulls not distinct (user_id, book_id, with_user, with_group)
);
create index on progress_shares (with_user);
create index on progress_shares (with_group);

-- ---------- tandem reading (own pace) ----------
create table tandems (
  id         uuid primary key default gen_random_uuid(),
  work_id    uuid not null references works on delete cascade,
  created_by uuid not null references profiles on delete cascade,
  created_at timestamptz not null default now()
);
create table tandem_members (
  tandem_id uuid not null references tandems on delete cascade,
  user_id   uuid not null references profiles on delete cascade,
  book_id   uuid references books on delete set null,   -- the edition this member uses
  joined_at timestamptz,                                -- null = invited
  primary key (tandem_id, user_id)
);
create index on tandem_members (user_id);

-- ---------- jam sessions (played in step) ----------
create table jam_sessions (
  id           uuid primary key default gen_random_uuid(),
  host_id      uuid not null references profiles on delete cascade,
  book_id      uuid not null references books on delete cascade,
  group_id     uuid references groups on delete set null,
  control      jam_control not null default 'host',
  playing      boolean not null default false,
  position_ms  bigint not null default 0,
  rate         numeric(3,2) not null default 1.0 check (rate between 0.5 and 3.0),
  anchored_at  timestamptz not null default now(),      -- server time position_ms was true
  version      bigint not null default 0,
  ended_at     timestamptz
);
create table jam_participants (
  jam_id    uuid not null references jam_sessions on delete cascade,
  user_id   uuid not null references profiles on delete cascade,
  joined_at timestamptz,                                -- null = invited
  primary key (jam_id, user_id)
);
create index on jam_participants (user_id);

-- ---------- reviews and moderation ----------
create table reviews (
  id         uuid primary key default gen_random_uuid(),
  user_id    uuid not null references profiles on delete cascade,
  work_id    uuid not null references works on delete cascade,
  rating     smallint not null check (rating between 1 and 5),
  body       text check (length(body) <= 20000),
  spoiler    boolean not null default false,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  unique (user_id, work_id)
);
create index on reviews (work_id);

create table reports (
  id           uuid primary key default gen_random_uuid(),
  reporter_id  uuid not null references profiles on delete cascade,
  subject_type text not null check (subject_type in ('review','post','bookmark','profile','book','plugin')),
  subject_id   uuid not null,
  reason       text not null check (length(reason) between 1 and 2000),
  created_at   timestamptz not null default now(),
  resolved_at  timestamptz
);

-- ---------- plugins (out of process: scoped API access and webhooks) ----------
create table plugins (
  id           uuid primary key default gen_random_uuid(),
  slug         text not null unique,
  name         text not null,
  developer_id uuid references profiles on delete set null,
  webhook_url  text check (webhook_url like 'https://%'),
  scopes       text[] not null default '{}',
  approved_at  timestamptz
);
create table plugin_installs (
  plugin_id    uuid not null references plugins on delete cascade,
  user_id      uuid not null references profiles on delete cascade,
  scopes       text[] not null,
  settings     jsonb not null default '{}',
  installed_at timestamptz not null default now(),
  primary key (plugin_id, user_id)
);
create table plugin_deliveries (
  id              bigint generated always as identity primary key,
  plugin_id       uuid not null references plugins on delete cascade,
  user_id         uuid not null references profiles on delete cascade,
  event           text not null,
  payload         jsonb not null,
  attempts        int not null default 0,
  next_attempt_at timestamptz not null default now(),
  delivered_at    timestamptz
);
create index on plugin_deliveries (next_attempt_at) where delivered_at is null;

-- ---------- e-readers ----------
create table kindle_targets (
  user_id      uuid primary key references profiles on delete cascade,
  kindle_email text not null check (kindle_email ~* '^[^@\s]+@kindle\.com$')
);
create table ebook_deliveries (
  id         uuid primary key default gen_random_uuid(),
  user_id    uuid not null references profiles on delete cascade,
  file_id    uuid not null references media_files on delete cascade,
  status     text not null default 'queued' check (status in ('queued','sent','failed')),
  error      text,
  created_at timestamptz not null default now()
);
-- separate revocable credential: KOReader's protocol cannot do 2FA
create table koreader_credentials (
  user_id    uuid not null references profiles on delete cascade,
  device_id  uuid not null references devices on delete cascade,
  username   text not null unique,
  key_hash   text not null,
  revoked_at timestamptz,
  primary key (user_id, device_id)
);
