-- Replaceable distributions, not the gateway's installed registry. A
-- subscription may be removed without deleting any installed script.
CREATE TABLE strategy_sources (
    source_id uuid PRIMARY KEY,
    repository_url text NOT NULL CHECK (repository_url <> ''),
    requested_ref text NOT NULL CHECK (requested_ref <> ''),
    git_ref text NOT NULL CHECK (git_ref <> ''),
    display_name text NOT NULL DEFAULT '',
    commit_id text NOT NULL DEFAULT '',
    synced_ms bigint NOT NULL DEFAULT 0,
    sync_error text NOT NULL DEFAULT '',
    sync_revision bigint NOT NULL DEFAULT 0 CHECK (sync_revision >= 0),
    UNIQUE (repository_url, requested_ref),
    UNIQUE (repository_url, git_ref),
    CHECK ((commit_id = '' AND synced_ms = 0 AND display_name = '')
        OR (commit_id ~ '^([0-9a-f]{40}|[0-9a-f]{64})$' AND synced_ms > 0 AND display_name <> ''))
);

CREATE TABLE strategy_source_revisions (
    source_id uuid NOT NULL REFERENCES strategy_sources(source_id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name <> ''),
    hash text NOT NULL,
    tag text NOT NULL CHECK (tag <> ''),
    contract integer NOT NULL CHECK (contract > 0),
    aliases text[] NOT NULL,
    script bytea NOT NULL CHECK (octet_length(script) BETWEEN 1 AND 1048576),
    CHECK (hash = 'sha256:' || encode(sha256(script), 'hex')),
    PRIMARY KEY (source_id, hash)
);
