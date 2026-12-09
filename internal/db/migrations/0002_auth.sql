-- M2: accounts, sessions, server roles and the audit log, as in
-- docs/design.md and docs/plans/M2.md. Times are UTC text with
-- milliseconds, as in 0001.

-- Users are disabled, never deleted: the audit log keeps referring to them.
-- Usernames are unique whatever their case, so no look-alike "Admin" can sit
-- beside "admin".
-- totp_secret is NULL while TOTP is off; totp_last_step is the step of the
-- last code accepted, so no code works twice.
CREATE TABLE users (
	id             INTEGER PRIMARY KEY,
	username       TEXT    NOT NULL UNIQUE COLLATE NOCASE,
	password_hash  TEXT    NOT NULL,
	totp_secret    TEXT,
	totp_last_step INTEGER NOT NULL DEFAULT 0,
	oidc_sub       TEXT    UNIQUE,
	is_admin       INTEGER NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1)),
	disabled       INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0, 1)),
	created_at     TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
	CHECK (totp_secret IS NOT NULL OR totp_last_step = 0)
) STRICT;

-- token_hash is the SHA-256 of the cookie's token; the token itself is
-- never stored.
CREATE TABLE sessions (
	token_hash   BLOB    PRIMARY KEY CHECK (length(token_hash) = 32),
	user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	created_at   TEXT    NOT NULL,
	last_seen_at TEXT    NOT NULL,
	expires_at   TEXT    NOT NULL
) STRICT, WITHOUT ROWID;

CREATE INDEX sessions_user ON sessions (user_id);

CREATE TABLE server_roles (
	user_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	server_id INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
	role      TEXT    NOT NULL CHECK (role IN ('owner', 'operator', 'viewer')),
	PRIMARY KEY (user_id, server_id)
) STRICT, WITHOUT ROWID;

CREATE INDEX server_roles_server ON server_roles (server_id);

-- user_id is NULL for a failed login by an unknown username (detail holds
-- the name tried); server_id is NULL for actions on no server.
CREATE TABLE audit_log (
	id        INTEGER PRIMARY KEY,
	user_id   INTEGER REFERENCES users (id),
	server_id INTEGER REFERENCES servers (id),
	action    TEXT    NOT NULL,
	detail    TEXT    NOT NULL DEFAULT '',
	at        TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;
