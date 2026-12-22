-- M5, as in docs/design.md and docs/plans/M5.md: a server knows what it was
-- created from, and a deleted server's hours of use outlive it.

-- loader is '' for a server added with a jar of its own.
ALTER TABLE servers ADD COLUMN loader TEXT NOT NULL DEFAULT ''
	CHECK (loader IN ('', 'vanilla', 'fabric', 'paper', 'forge', 'neoforge'));
ALTER TABLE servers ADD COLUMN game_version TEXT NOT NULL DEFAULT '';
ALTER TABLE servers ADD COLUMN build TEXT NOT NULL DEFAULT '';

-- The usage rows of deleted servers, for quotas and billing. server_id
-- references nothing: the server is gone, and its id is never reused.
CREATE TABLE deleted_usage (
	server_id    INTEGER NOT NULL,
	server_name  TEXT    NOT NULL,
	owners       TEXT    NOT NULL, -- the owners' usernames at the deletion, separated by commas
	started_at   TEXT    NOT NULL,
	stopped_at   TEXT    NOT NULL,
	mem_limit_mb INTEGER NOT NULL
) STRICT;
