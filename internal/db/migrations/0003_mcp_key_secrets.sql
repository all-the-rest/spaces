-- Encrypted copy of each MCP key for audited, repeatable URL reveal.
-- Authentication continues to use only key_hash; legacy rows default to ''
-- and are not revealable.
ALTER TABLE mcp_keys ADD COLUMN secret_ciphertext TEXT NOT NULL DEFAULT '';

CREATE TABLE mcp_key_reveals (
  id TEXT PRIMARY KEY,
  key_id TEXT NOT NULL REFERENCES mcp_keys(id) ON DELETE CASCADE,
  user_id TEXT NOT NULL,
  ip_address TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE INDEX idx_mcp_key_reveals_key ON mcp_key_reveals(key_id, created_at);
