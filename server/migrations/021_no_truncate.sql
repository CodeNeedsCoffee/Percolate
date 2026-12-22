-- Truncate ignores row rules, and apps never need it, or to add references or triggers.
revoke truncate, references, trigger on all tables in schema public from anon, authenticated;
alter default privileges in schema public revoke truncate, references, trigger on tables from anon, authenticated;
