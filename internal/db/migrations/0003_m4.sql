-- cblstk: foreign keys off
-- M4, as in docs/design.md and docs/plans/M4.md: servers can sleep, ids are
-- never reused (backups are keyed by id, so a reused id would hand a new
-- server another's backups), and each server has its sleep and backup
-- settings. A CHECK can't be changed in place, so servers is rebuilt with
-- SQLite's 12-step procedure: the header above runs this with foreign keys
-- off, or dropping the old table would cascade into server_roles, and checks
-- every key before the commit.

CREATE TABLE servers_new (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	name            TEXT    NOT NULL UNIQUE,
	node_id         INTEGER NOT NULL REFERENCES nodes (id),
	dir             TEXT    NOT NULL,
	jar             TEXT    NOT NULL,
	java_path       TEXT    NOT NULL,
	java_args       TEXT    NOT NULL DEFAULT '',
	port            INTEGER NOT NULL,
	mem_limit_mb    INTEGER NOT NULL,
	state           TEXT    NOT NULL DEFAULT 'stopped'
		CHECK (state IN ('stopped', 'starting', 'running', 'stopping', 'crashed', 'sleeping')),
	sleep_after_min INTEGER NOT NULL DEFAULT 0 CHECK (sleep_after_min BETWEEN 0 AND 1440),
	backup_every_h  INTEGER NOT NULL DEFAULT 0 CHECK (backup_every_h BETWEEN 0 AND 168),
	backup_keep     INTEGER NOT NULL DEFAULT 7 CHECK (backup_keep BETWEEN 1 AND 100),
	created_at      TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;

INSERT INTO servers_new (id, name, node_id, dir, jar, java_path, java_args, port, mem_limit_mb, state, created_at)
	SELECT id, name, node_id, dir, jar, java_path, java_args, port, mem_limit_mb, state, created_at
	FROM servers;

DROP TABLE servers;
ALTER TABLE servers_new RENAME TO servers;

