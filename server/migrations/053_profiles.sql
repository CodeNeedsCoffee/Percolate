-- A profile worth visiting, and more say over who sees what on it.

alter table profiles
  add column bio            text check (length(bio) <= 500),
  add column avatar_emoji   text check (length(avatar_emoji) between 1 and 16),
  add column avatar_color   smallint check (avatar_color between 0 and 7),
  -- sections the owner leaves off their page: tidiness, not access control
  add column profile_hidden text[] not null default '{}'
    check (profile_hidden <@ array['stats', 'reading', 'shelves', 'reviews', 'wishes']);

-- share_stats is enforced by profile_card below. The other three are only what the
-- apps start a new review, shelf or wish with; each item still carries its own scope.
alter table privacy_settings
  add column share_stats  share_scope not null default 'private' check (share_stats <> 'group'),
  add column review_scope share_scope not null default 'public'  check (review_scope <> 'group'),
  add column shelf_scope  share_scope not null default 'private' check (shelf_scope <> 'group'),
  add column wish_scope   share_scope not null default 'private' check (wish_scope <> 'group');

-- The top of someone's page. Null when the caller may not see them; stats are
-- left out unless the owner shares them with the caller.
create function profile_card(p_user uuid) returns jsonb
language plpgsql stable security definer set search_path = '' as $$
declare p public.profiles; shared public.share_scope; counts boolean;
begin
  if not private.mfa_ok() or not private.can_see_profile(p_user) then return null; end if;
  select * into p from public.profiles where id = p_user;
  if p.id is null then return null; end if;
  select share_stats into shared from public.privacy_settings where user_id = p_user;
  counts := p_user = auth.uid() or (
    not private.blocked_with(p_user)
    and private.approved(auth.uid(), p_user) and private.approved(p_user, auth.uid())
    and (shared = 'public' or (shared = 'friends' and private.is_friend(p_user))));
  return jsonb_build_object(
    'username', p.username, 'display_name', p.display_name, 'bio', p.bio,
    'avatar_emoji', p.avatar_emoji, 'avatar_color', p.avatar_color,
    'hidden', to_jsonb(p.profile_hidden), 'joined', p.created_at,
    'stats', case when counts then jsonb_build_object(
      'year_ms', coalesce((select sum(listened_ms) from public.listening_sessions
                            where user_id = p_user and started_at >= date_trunc('year', now())), 0),
      'finished_year', (select count(distinct coalesce(work_id, book_id)) from public.progress
                         where user_id = p_user and finished_at >= date_trunc('year', now())),
      'finished', (select count(distinct coalesce(work_id, book_id)) from public.progress
                    where user_id = p_user and finished_at is not null)) end);
end $$;
revoke execute on function profile_card(uuid) from public, anon;
grant execute on function profile_card(uuid) to authenticated, service_role;
