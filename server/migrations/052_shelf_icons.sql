-- The icon someone picks for a shelf of their own: a name the apps know how to draw.
alter table playlists add column icon text check (icon ~ '^[a-z_]{1,32}$');
grant update (icon) on playlists to authenticated;
