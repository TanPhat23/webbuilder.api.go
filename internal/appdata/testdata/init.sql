-- Mirrors production bootstrap: nothing is granted to PUBLIC, and the pooled API login
-- is an ordinary role with no privileges of its own.
REVOKE ALL ON DATABASE appdata FROM PUBLIC;
REVOKE ALL ON SCHEMA public FROM PUBLIC;
CREATE ROLE api_login LOGIN PASSWORD 'test' NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT;
GRANT CONNECT ON DATABASE appdata TO api_login;
