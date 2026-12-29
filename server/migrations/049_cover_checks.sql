-- Book files the server has already searched for cover art, so none is read twice.
create table private.cover_checks (
  media_id uuid primary key references public.media_files on delete cascade
);
