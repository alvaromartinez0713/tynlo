-- tynlo bootstrap: the two roles and the two databases of docs/design.md §6.
--
-- The PostgreSQL container executes this file once, on first start, connected
-- as the bootstrap superuser to POSTGRES_DB=postgres. It is never a migration,
-- because creating a role needs CREATEROLE and a migration run must not hold
-- that right.
--
-- The passwords are local development credentials only.

-- Roles. Guards instead of DROP ROLE, so a re-run changes nothing.
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'tynlo_owner') THEN
        -- CREATEDB is what lets the owner recreate tynlo_test (make db-reset-test).
        CREATE ROLE tynlo_owner LOGIN PASSWORD 'tynlo_owner' CREATEDB;
    END IF;
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'tynlo_app') THEN
        CREATE ROLE tynlo_app LOGIN PASSWORD 'tynlo_app';
    END IF;
END
$$;

-- Databases. CREATE DATABASE cannot run inside a transaction or a DO block, so
-- each one is emitted by a query and executed by psql's \gexec.
SELECT 'CREATE DATABASE tynlo OWNER tynlo_owner'
WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'tynlo')\gexec
SELECT 'CREATE DATABASE tynlo_test OWNER tynlo_owner'
WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'tynlo_test')\gexec

GRANT CONNECT ON DATABASE tynlo TO tynlo_app;
GRANT CONNECT ON DATABASE tynlo_test TO tynlo_app;

-- The schema and the default privileges that belong to it are per database,
-- and the default privileges belong to the role that creates the objects: the
-- migrations run as tynlo_owner, so the grant is FOR ROLE tynlo_owner.
\c tynlo
ALTER SCHEMA public OWNER TO tynlo_owner;
GRANT USAGE ON SCHEMA public TO tynlo_app;
ALTER DEFAULT PRIVILEGES FOR ROLE tynlo_owner IN SCHEMA public
    GRANT SELECT, INSERT, UPDATE ON TABLES TO tynlo_app;

\c tynlo_test
ALTER SCHEMA public OWNER TO tynlo_owner;
GRANT USAGE ON SCHEMA public TO tynlo_app;
ALTER DEFAULT PRIVILEGES FOR ROLE tynlo_owner IN SCHEMA public
    GRANT SELECT, INSERT, UPDATE ON TABLES TO tynlo_app;
