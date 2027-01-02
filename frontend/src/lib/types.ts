export interface Principal {
  UserID: string;
  Email: string;
  DisplayName: string;
  IsAdmin: boolean;
  Scopes: Record<string, boolean>;
  Source: string;
}

export interface AuthMe {
  principal: Principal;
  csrf_token: string;
  oidc_enabled: boolean;
}

export interface Workspace {
  id: string;
  name: string;
  base_domain: string;
  publish_host: string;
  share_host: string;
  classification_policy: string;
  security_profile: string;
  created_at: string;
}

export interface ProjectGroup {
  id: string;
  name: string;
}

export interface Project {
  id: string;
  workspace_id: string;
  group_id?: string;
  slug: string;
  title: string;
  publish_domain: string;
  publish_url: string;
  security_profile: string;
  classification: string;
  current_revision: number;
  last_change_at: string;
  snapshot_due_at: string;
  created_at: string;
  updated_at: string;
  archived: boolean;
}

export interface FileEntry {
  path: string;
  sha256: string;
  size: number;
  mime: string;
}

export type Manifest = FileEntry[];

export interface FileInput {
  path: string;
  content?: string;
  sha256?: string;
  size?: number;
  mime?: string;
  delete?: boolean;
  base_sha256?: string;
}

export interface ChangeStats {
  added: number;
  modified: number;
  deleted: number;
  bytes: number;
}

export interface FileWriteResult {
  revision: number;
  changes: ChangeStats;
}

export interface PatchOp {
  path: string;
  op: 'replace' | 'insert' | 'delete' | 'create' | 'remove_file' | 'search_replace';
  search?: string;
  replace?: string;
  expected_occurrences?: number;
  start_line?: number;
  end_line?: number;
  lines?: string[];
  base_sha256?: string;
  content?: string;
}

export interface PatchRequest {
  unified_diff?: string;
  operations?: PatchOp[];
  base_sha256?: string;
  dry_run?: boolean;
}

export interface PreviewChange {
  path: string;
  before_sha256: string;
  after_sha256: string;
  before_size: number;
  after_size: number;
  operation: string;
}

export interface PatchResult {
  changes: PreviewChange[];
  applied: boolean;
  revision?: number;
  diff?: string;
}

export interface PatchConflict {
  file: string;
  hunk?: number;
  line?: number;
  reason: string;
  base_sha256?: string;
}

export interface FileRange {
  path: string;
  sha256: string;
  total_lines: number;
  from: number;
  lines: string[];
}

export interface Snapshot {
  id: string;
  project_id: string;
  parent_id: string;
  manifest: Manifest;
  manifest_hash: string;
  trigger: string;
  author: string;
  description: string;
  change_stats: Record<string, number> | null;
  protected: boolean;
  created_at: string;
}

export interface SnapshotDiff {
  diff: string;
  changes: PreviewChange[];
}

export interface Deployment {
  id: string;
  project_id: string;
  snapshot_id: string;
  slug: string;
  publish_url: string;
  active: boolean;
  allow_indexing: boolean;
  created_at: string;
}

export interface ValidationResult {
  valid: boolean;
  issues: string[];
}

export interface Share {
  id: string;
  project_id: string;
  token?: string;
  expires_at: string;
  revoked_at: string;
  snapshot_id: string;
  deployment_id: string;
  label: string;
  created_at: string;
}

export interface ShareOptions {
  project_id: string;
  label: string;
  password?: string;
  expires_at?: string;
  snapshot_id?: string;
  deployment_id?: string;
  confirm_classification?: boolean;
}

export interface PreviewShare {
  token: string;
  expires_at: string;
  url: string;
}

export interface LivePreview {
  id: string;
  project_id: string;
  token?: string;
  token_hash?: string;
  expires_at: string;
  revoked_at: string;
  created_by: string;
  label: string;
  created_at: string;
  url?: string;
}

export interface Asset {
  id: string;
  workspace_id: string;
  name: string;
  description: string;
  tags: string[];
  group_name: string;
  shared_across_workspaces: boolean;
  classification: string;
  created_at: string;
  latest_version?: number;
}

export interface AssetVersion {
  id: string;
  asset_id: string;
  version: number;
  manifest: Manifest;
  created_at: string;
}

export interface StorageStats {
  logical_bytes: number;
  physical_bytes: number;
  saved_bytes: number;
  unique_blobs: number;
  history_bytes: number;
  reclaimable_bytes: number;
  per_project_bytes: Record<string, number>;
  history_per_project_bytes: Record<string, number>;
}

export interface APIKey {
  id: string;
  user_id: string;
  name: string;
  key?: string;
  url?: string;
  scopes: string[];
  expires_at: string;
  revoked_at: string;
  last_used_at: string;
  created_at: string;
  secret_available: boolean;
}

export interface APIKeyReveal {
  key_id: string;
  secret: string;
  url: string;
  revealed_at: string;
  reveal_count: number;
}

export interface UploadSession {
  id: string;
  project_id: string;
  path: string;
  expected_sha256?: string;
  expected_size?: number;
  upload_url?: string;
  expires_at: string;
  reuse_blob: boolean;
  token?: string;
  blob_sha256?: string;
}

export interface GroupInfo {
  id: string;
  name: string;
}

export type NoticeKind = 'info' | 'error' | 'warn';
export type Notify = (message: string, kind?: NoticeKind) => void;
