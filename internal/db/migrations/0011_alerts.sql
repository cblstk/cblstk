-- M9, as in docs/plans/M9.md: where alerts go. address is the URL that is
-- called or a Telegram bot's username; secret is the bot's token or ntfy's
-- access token, stored as it is, since they want it back, and never shown
-- again. The address can be a secret too: only its host is shown. chat is
-- the Telegram chat. Ids are not used again: how the last delivery to each
-- went is kept by id.

CREATE TABLE alert_targets (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	name    TEXT    NOT NULL CHECK (name != ''),
	kind    TEXT    NOT NULL CHECK (kind IN ('telegram', 'ntfy', 'json')),
	address TEXT    NOT NULL CHECK (address != ''),
	secret  TEXT    NOT NULL,
	chat    INTEGER NOT NULL,
	CHECK ((kind = 'telegram') = (chat != 0)),
	CHECK (kind != 'telegram' OR secret != '')
) STRICT;

-- Browsers that show alerts as notifications, each added by the admin whose
-- it is. endpoint is the address at the browser maker's push service, a
-- secret itself; p256dh and auth are the browser's keys for what it is sent.
CREATE TABLE push_browsers (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	name       TEXT    NOT NULL CHECK (name != ''),
	endpoint   TEXT    NOT NULL UNIQUE CHECK (substr(endpoint, 1, 8) = 'https://'),
	p256dh     BLOB    NOT NULL CHECK (length(p256dh) = 65),
	auth       BLOB    NOT NULL CHECK (length(auth) = 16),
	created_at TEXT    NOT NULL
) STRICT;

-- The private key that signs notifications, made when it is first needed.
ALTER TABLE settings ADD COLUMN push_key BLOB CHECK (length(push_key) = 32);
