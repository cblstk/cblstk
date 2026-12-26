-- M8, as in docs/plans/M8.md: passkeys, which log their user in alone. Nothing
-- in them is secret. credential_id is how a device names its passkey, and
-- public_key what checks its signatures. sign_count is the device's count of
-- them, 0 if it keeps none. backup_eligible says that the passkey can be
-- synced between devices, which never changes. last_used_at is NULL until the
-- first login. Ids are not used again, so an old page can't remove another one.

CREATE TABLE passkeys (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id         INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	name            TEXT    NOT NULL CHECK (name != ''),
	credential_id   BLOB    NOT NULL UNIQUE CHECK (length(credential_id) > 0),
	public_key      BLOB    NOT NULL CHECK (length(public_key) > 0),
	sign_count      INTEGER NOT NULL CHECK (sign_count BETWEEN 0 AND 4294967295),
	backup_eligible INTEGER NOT NULL CHECK (backup_eligible IN (0, 1)),
	created_at      TEXT    NOT NULL,
	last_used_at    TEXT
) STRICT;

CREATE INDEX passkeys_user ON passkeys (user_id);
