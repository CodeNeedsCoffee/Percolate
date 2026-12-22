-- Identical books can sit in two folders; both paths lead to the one imported book. Run after 019.
alter table private.import_sources drop constraint import_sources_pkey;
alter table private.import_sources add primary key (book_id, path);
