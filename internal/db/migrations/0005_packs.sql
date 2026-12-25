-- M7, as in docs/plans/M7.md: a server knows the modpack it is to be made of
-- until it has run, so that a failed install can be tried again.

-- The ID of the pack's version on Modrinth; '' for a server that has run, or
-- that is made of no pack.
ALTER TABLE servers ADD COLUMN pending_pack TEXT NOT NULL DEFAULT '';
