CREATE TABLE live_access_grants (
  id TEXT PRIMARY KEY,
  live_preview_id TEXT NOT NULL REFERENCES live_previews(id) ON DELETE CASCADE,
  token_hash TEXT NOT NULL UNIQUE,
  user_id TEXT NOT NULL DEFAULT '',
  expires_at TEXT NOT NULL,
  consumed_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE INDEX idx_live_access_grants_expires ON live_access_grants(expires_at);
