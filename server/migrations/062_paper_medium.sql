-- Reading on paper is a third way to be in a book. A new value can't be used in the transaction
-- that adds it, so it has a file of its own.
alter type medium add value if not exists 'paper';
