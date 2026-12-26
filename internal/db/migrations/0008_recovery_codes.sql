-- M8, as in docs/plans/M8.md: codes that stand in for the authenticator app's,
-- for whoever lost it. code_hash is the SHA-256 of a code; the code itself is
-- never stored. A used code is deleted.

CREATE TABLE recovery_codes (
	user_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	code_hash BLOB    NOT NULL CHECK (length(code_hash) = 32),
	PRIMARY KEY (user_id, code_hash)
) STRICT, WITHOUT ROWID;
