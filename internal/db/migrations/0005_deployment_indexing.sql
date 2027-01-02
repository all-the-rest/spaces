-- Per-deployment search-engine indexing opt-in (#47). Default 0 = noindex;
-- indexing must be explicitly enabled per published link.
ALTER TABLE deployments ADD COLUMN allow_indexing INTEGER NOT NULL DEFAULT 0;
