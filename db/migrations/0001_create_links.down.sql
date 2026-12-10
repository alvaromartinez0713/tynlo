-- 0001_create_links, reversed: drops the links table with every row in it.
--
-- This destroys data. Schema rollback and data recovery are different things:
-- the rows a DROP TABLE takes away do not come back with an up, and restoring
-- them is pg_restore of a backup.

DROP TABLE links;
