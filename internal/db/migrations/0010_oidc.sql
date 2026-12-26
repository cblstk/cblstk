-- M8, as in docs/plans/M8.md: logging in with a provider, such as a Forgejo.
-- issuer is the provider's address as its ID tokens repeat it, and never
-- changes: the same sub at another one is someone else. client_secret is
-- stored as it is, since the provider wants it back, and is never shown again.
-- make_accounts: whoever has an account there gets one here at the first login.
-- Ids are not used again: the callback address registered there has one in it.

CREATE TABLE oidc_providers (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	name          TEXT    NOT NULL UNIQUE COLLATE NOCASE CHECK (name != ''),
	issuer        TEXT    NOT NULL UNIQUE CHECK (substr(issuer, 1, 8) = 'https://'),
	client_id     TEXT    NOT NULL CHECK (client_id != ''),
	client_secret TEXT    NOT NULL CHECK (client_secret != ''),
	make_accounts INTEGER NOT NULL DEFAULT 0 CHECK (make_accounts IN (0, 1))
) STRICT;

-- sub is who the user is at the provider; name is what they are called there,
-- for the Account page only.
CREATE TABLE oidc_links (
	user_id     INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	provider_id INTEGER NOT NULL REFERENCES oidc_providers (id) ON DELETE CASCADE,
	sub         TEXT    NOT NULL CHECK (sub != ''),
	name        TEXT    NOT NULL,
	PRIMARY KEY (user_id, provider_id),
	UNIQUE (provider_id, sub)
) STRICT, WITHOUT ROWID;

-- 0 for an account that a provider's login made, until an admin gives it a
-- password. Its password_hash is then of a text that nobody knows.
ALTER TABLE users ADD COLUMN has_password INTEGER NOT NULL DEFAULT 1 CHECK (has_password IN (0, 1));
