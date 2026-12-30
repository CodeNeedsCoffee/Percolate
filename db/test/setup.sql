-- Stand-in for what Supabase's auth service creates (the bare image lacks some of it).
create table if not exists auth.mfa_factors (id uuid primary key default gen_random_uuid(), user_id uuid, status text);
create or replace function auth.uid() returns uuid language sql stable as
  $$ select (nullif(current_setting('request.jwt.claims', true), '')::jsonb ->> 'sub')::uuid $$;
create or replace function auth.jwt() returns jsonb language sql stable as
  $$ select nullif(current_setting('request.jwt.claims', true), '')::jsonb $$;
alter table auth.users add column if not exists email text;
alter table auth.users add column if not exists last_sign_in_at timestamptz;
create table if not exists auth.sessions (id uuid primary key default gen_random_uuid(), user_id uuid);
alter table auth.users add column if not exists raw_app_meta_data jsonb;
create table if not exists auth.identities (id uuid primary key default gen_random_uuid(), user_id uuid,
  provider text, provider_id text, identity_data jsonb, last_sign_in_at timestamptz);
