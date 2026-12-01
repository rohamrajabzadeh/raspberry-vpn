-- User overrides that a subscription refresh must not reset.
-- custom_name: a name the user gave the server ('' = use the name from the link).
ALTER TABLE servers ADD COLUMN custom_name TEXT NOT NULL DEFAULT '';
