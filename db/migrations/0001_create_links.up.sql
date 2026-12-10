-- 0001_create_links: the links table of docs/design.md §3.
--
-- The reversal lives beside this file, in 0001_create_links.down.sql; the two
-- are applied and reversed together.
--
-- The schema holds identity and nothing else. There is no CHECK at all: the
-- seven-character base62 format lives in ShortCode, the only constructor of
-- that value, and the 2048-byte limit, the scheme list and the TTL bounds live
-- in the domain and the use case, so rewording one is a code change with tests
-- rather than a migration (ADR-22).
--
-- id is a UUIDv7 filled by the column default uuidv7(), a PostgreSQL 18
-- function verified on the target server before this file was written; there is
-- no sequence, so the serving role needs no USAGE grant on one. created_at is
-- the database's clock, never the application's, and an expiry is computed in
-- the INSERT from that same clock (ADR-17).
--
-- The explicit grants keep what tynlo_app may do to this table visible in the
-- migration that creates it, beside the default privileges the bootstrap sets.

CREATE TABLE links (
    id              uuid        PRIMARY KEY DEFAULT uuidv7(),
    code            text        NOT NULL,
    destination_url text        NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz,
    is_active       boolean     NOT NULL DEFAULT true,

    CONSTRAINT links_code_unique UNIQUE (code)
);

GRANT SELECT, INSERT, UPDATE ON links TO tynlo_app;
