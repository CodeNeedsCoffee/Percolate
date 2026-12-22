-- What the server needs to work with outside services: Kindle mail, KOReader, conversion,
-- push and plugins. Run after 026 (numbers 027 to 039 are free for other changes).

-- ---------- Send to Kindle ----------
alter table ebook_deliveries add column attempts int not null default 0;
alter table ebook_deliveries add column next_attempt_at timestamptz not null default now();
alter table ebook_deliveries add column sent_at timestamptz;
create index on ebook_deliveries (next_attempt_at) where status = 'queued';

-- the server sends from one mail account, so one member can't use it up
create function private.limit_deliveries() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  perform pg_advisory_xact_lock(hashtextextended(new.user_id::text, 3));
  if (select count(*) from public.ebook_deliveries
       where user_id = new.user_id and created_at > now() - interval '24 hours') >= 20 then
    raise exception 'too many books sent today' using errcode = '42501';
  end if;
  return new;
end $$;
create trigger daily_limit before insert on ebook_deliveries for each row execute function private.limit_deliveries();

-- ---------- converted files ----------
-- the uploaded file is kept beside its converted copy, and goes when the book goes
alter table media_files add column original_key text;
alter table media_files add column convert_error text;
create function private.queue_original_delete() returns trigger
language plpgsql security definer set search_path = '' as $$
begin
  if old.original_key is not null
     and not exists (select 1 from public.media_files where original_key = old.original_key and id <> old.id) then
    insert into private.files_to_delete (storage_key) values (old.original_key) on conflict do nothing;
  end if;
  return old;
end $$;
create trigger queue_original_delete after delete on media_files
  for each row execute function private.queue_original_delete();

-- ---------- KOReader ----------
-- what each e-reader last said, by KOReader's document id. Server only.
create table koreader_progress (
  user_id    uuid not null references profiles on delete cascade,
  document   text not null check (length(document) between 1 and 100),
  progress   text not null check (length(progress) <= 2000),
  percentage numeric(8,6) not null check (percentage between 0 and 1),
  device     text not null default '' check (length(device) <= 200),
  device_id  text not null default '' check (length(device_id) <= 200),
  updated_at timestamptz not null default now(),
  primary key (user_id, document)
);
alter table koreader_progress enable row level security;
revoke all on koreader_progress from anon, authenticated;

-- ---------- push ----------
alter table notifications add column pushed_at timestamptz;
update notifications set pushed_at = now();   -- nothing old is sent when push is first set up
create index on notifications (created_at) where pushed_at is null;

-- ---------- plugins ----------
-- a plugin found on the server runs only once an admin approves those exact files
alter table plugins add column kind text check (kind in ('backup','notify','metadata','import'));
alter table plugins add column code_sha256 text;
