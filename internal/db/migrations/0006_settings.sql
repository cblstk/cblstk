-- v0.7.3, as in docs/plans/v0.7.3.md: what admins set for the whole panel, in
-- a single row, so that a setting always has a value.

CREATE TABLE settings (
	id            INTEGER PRIMARY KEY CHECK (id = 1),
	-- Ask GitHub once a day if a new cblstk is out.
	release_check INTEGER NOT NULL DEFAULT 1 CHECK (release_check IN (0, 1))
) STRICT;

INSERT INTO settings (id) VALUES (1);
