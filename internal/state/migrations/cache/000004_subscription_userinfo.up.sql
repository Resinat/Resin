CREATE TABLE IF NOT EXISTS subscription_userinfo (
	subscription_id TEXT PRIMARY KEY,
	upload          INTEGER NOT NULL DEFAULT 0,
	download        INTEGER NOT NULL DEFAULT 0,
	total           INTEGER NOT NULL DEFAULT 0,
	expire          INTEGER NOT NULL DEFAULT 0,
	updated_at_ns   INTEGER NOT NULL DEFAULT 0
);
