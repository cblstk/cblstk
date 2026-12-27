-- M9, as in docs/plans/M9.md: encrypted copies of backups on storage
-- elsewhere. One row or none: where they go. All three kinds are here from
-- the start. address, region, folder and username are what each kind calls
-- them; host_key is the key that an SFTP server must have. secret and
-- passphrase are stored as they are, since scheduled copies need them, and
-- never shown again. install is the folder there that this cblstk's copies
-- are in, random, since server ids start over on a new install. keep is how
-- many scheduled copies there are of each server.

CREATE TABLE offsite_target (
	id         INTEGER PRIMARY KEY CHECK (id = 1),
	kind       TEXT    NOT NULL CHECK (kind IN ('s3', 'sftp', 'webdav')),
	address    TEXT    NOT NULL CHECK (address != ''),
	region     TEXT    NOT NULL,
	folder     TEXT    NOT NULL,
	username   TEXT    NOT NULL CHECK (username != ''),
	secret     TEXT    NOT NULL CHECK (secret != ''),
	host_key   TEXT    NOT NULL DEFAULT '',
	passphrase TEXT    NOT NULL CHECK (passphrase != ''),
	install    TEXT    NOT NULL CHECK (install != ''),
	keep       INTEGER NOT NULL CHECK (keep BETWEEN 1 AND 1000),
	CHECK (kind != 's3' OR (region != '' AND folder != ''))
) STRICT;

-- What was copied there, by the file's name in the server's folder. The row
-- of a copy that someone deleted stays, so that it isn't sent again. A
-- server that is deleted takes its rows along, and leaves the copies.
CREATE TABLE offsite_copies (
	server_id INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
	name      TEXT    NOT NULL,
	size      INTEGER NOT NULL,
	copied_at TEXT    NOT NULL,
	deleted   INTEGER NOT NULL DEFAULT 0 CHECK (deleted IN (0, 1)),
	PRIMARY KEY (server_id, name)
) STRICT;

-- Whether a server's backups are copied.
ALTER TABLE servers ADD COLUMN offsite INTEGER NOT NULL DEFAULT 1 CHECK (offsite IN (0, 1));
