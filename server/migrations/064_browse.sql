-- Books found on a Refill server: the plugin that joins one, and what a wish keeps of the book.

alter table plugins drop constraint plugins_kind_check;
alter table plugins add constraint plugins_kind_check
  check (kind in ('backup', 'notify', 'metadata', 'import', 'browse'));

alter table wishlist_items
  -- the forms wanted; empty is any of them, null a wish that only has a format
  add column formats text[] check (formats <@ array['audiobook', 'ebook', 'paperback', 'hardcover'] and cardinality(formats) <= 4),
  add column isbn    text check (isbn ~ '^[0-9]{9}([0-9]{3})?[0-9X]$'),   -- of the edition picked
  add column ref     text check (ref ~ '^[A-Za-z0-9]{1,40}$'),            -- its page there
  add column year    smallint,
  -- other people's apps load this, so it may only lead where the server fetches covers from
  add column cover   text check (length(cover) <= 500
    and cover ~ '^https://([a-z0-9-]+\.)*(mzstatic\.com|covers\.openlibrary\.org)/');

-- an app that doesn't know these columns can still change a wish, and mustn't leave them wrong
create function private.tidy_wish() returns trigger
language plpgsql set search_path = '' as $$
begin
  if new.format <> old.format and new.formats is not distinct from old.formats then
    new.formats := null;
    new.isbn := null;
  end if;
  if new.title <> old.title and new.ref is not distinct from old.ref then
    new.ref := null;
    new.isbn := null;
    new.year := null;
    new.cover := null;
  end if;
  return new;
end $$;
create trigger tidy before update on wishlist_items for each row execute function private.tidy_wish();
