-- M1 schema: nodes, servers and usage, as in docs/design.md. Users, roles and
-- the audit log come with auth in M2.

CREATE TABLE nodes (
	id         INTEGER PRIMARY KEY,
	name       TEXT    NOT NULL UNIQUE,
	api_url    TEXT    NOT NULL DEFAULT '',
	token_hash TEXT    NOT NULL DEFAULT ''
) STRICT;

-- v1 runs the node inside the panel process.
INSERT INTO nodes (name) VALUES ('local');

CREATE TABLE servers (
	id           INTEGER PRIMARY KEY,
	name         TEXT    NOT NULL UNIQUE,
	node_id      INTEGER NOT NULL REFERENCES nodes (id),
	dir          TEXT    NOT NULL,
	jar          TEXT    NOT NULL,
	java_path    TEXT    NOT NULL,
	java_args    TEXT    NOT NULL DEFAULT '',
	port         INTEGER NOT NULL,
	mem_limit_mb INTEGER NOT NULL,
	state        TEXT    NOT NULL DEFAULT 'stopped'
		CHECK (state IN ('stopped', 'starting', 'running', 'stopping', 'crashed')),
	created_at   TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;

-- One row per run of a server; stopped_at is NULL while it runs.
CREATE TABLE usage (
	server_id    INTEGER NOT NULL REFERENCES servers (id),
	started_at   TEXT    NOT NULL,
	stopped_at   TEXT,
	mem_limit_mb INTEGER NOT NULL
) STRICT;

CREATE INDEX usage_open ON usage (server_id) WHERE stopped_at IS NULL;
