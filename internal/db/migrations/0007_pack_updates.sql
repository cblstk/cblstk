-- v0.7.4, as in docs/plans/v0.7.4.md: a server stays known to be made of a
-- modpack, so that it can get the pack's next version.

-- The ID on Modrinth of the pack's version that the server was made of; '' for a
-- server that is made of no pack. An update doesn't change it: the version that
-- the files are of is in the world, in .cblstk-modpack, and only a server that
-- was never updated, or a backup of it, lacks that.
ALTER TABLE servers ADD COLUMN pack TEXT NOT NULL DEFAULT '';
-- The version that the pack is being updated to; '' for none.
ALTER TABLE servers ADD COLUMN next_pack TEXT NOT NULL DEFAULT '';

-- Until now only the audit log kept it: "fabric 26.3 0.20.1, modpack pVersi01".
UPDATE servers SET pack = coalesce((
	SELECT substr(detail, -8) FROM audit_log
	WHERE server_id = servers.id AND action = 'server_create'
		AND detail GLOB '*, modpack [0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z]'
	LIMIT 1), '');
