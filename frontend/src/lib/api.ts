import type {
  APIKey,
  APIKeyReveal,
  Asset,
  AssetVersion,
  AuthMe,
  Deployment,
  FileEntry,
  FileInput,
  FileRange,
  FileWriteResult,
  GroupInfo,
  LivePreview,
  Manifest,
  PatchRequest,
  PatchResult,
  PreviewShare,
  Principal,
  Project,
  Share,
  ShareOptions,
  Snapshot,
  SnapshotDiff,
  StorageStats,
  UploadSession,
  ValidationResult,
  Workspace
} from './types';

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details: unknown;

  constructor(status: number, code: string, message: string, details?: unknown) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

interface ErrorEnvelope {
  error?: { code?: unknown; message?: unknown; details?: unknown };
}

export function parseErrorBody(status: number, text: string): ApiError {
  let code = 'http_error';
  let message = text.trim() || `HTTP ${status}`;
  let details: unknown;
  try {
    const parsed: unknown = JSON.parse(text);
    if (typeof parsed === 'object' && parsed !== null) {
      const envelope = parsed as ErrorEnvelope;
      if (envelope.error && typeof envelope.error === 'object') {
        if (typeof envelope.error.code === 'string') code = envelope.error.code;
        if (typeof envelope.error.message === 'string') message = envelope.error.message;
        details = envelope.error.details;
      }
    }
  } catch {
    // Non-JSON error body: keep the raw message.
  }
  return new ApiError(status, code, message, details);
}

let csrfToken = '';

export function setCsrfToken(token: string): void {
  csrfToken = token;
}

export function getCsrfToken(): string {
  return csrfToken;
}

export function buildHeaders(method: string, json: boolean): HeadersInit {
  const headers: Record<string, string> = {};
  if (json) headers['Content-Type'] = 'application/json';
  if (method !== 'GET' && method !== 'HEAD' && csrfToken) {
    headers['X-CSRF-Token'] = csrfToken;
  }
  return headers;
}

export async function request<T>(
  method: string,
  path: string,
  body?: unknown,
  options: { raw?: Blob | ArrayBuffer | string; contentType?: string } = {}
): Promise<T> {
  const isRaw = options.raw !== undefined;
  const headers = buildHeaders(method, !isRaw && body !== undefined);
  if (isRaw && options.contentType) {
    (headers as Record<string, string>)['Content-Type'] = options.contentType;
  }
  const res = await fetch(path, {
    method,
    credentials: 'same-origin',
    headers,
    body: isRaw ? options.raw : body !== undefined ? JSON.stringify(body) : undefined
  });
  const text = await res.text();
  if (!res.ok) throw parseErrorBody(res.status, text);
  if (!text) return undefined as T;
  return JSON.parse(text) as T;
}

const get = <T>(path: string) => request<T>('GET', path);

// Defensive guard for array props/state that may receive unexpected null from an API.
export function asArray<T>(value: T[] | null | undefined): T[] {
  return Array.isArray(value) ? value : [];
}

// Array-returning GET endpoints must degrade safely on null/empty JSON bodies
// (e.g. an older backend returning literal null), without masking HTTP errors
// or silently converting non-array object responses into empty lists.
export async function getList<T>(path: string): Promise<T[]> {
  const value = await request<T[] | null | undefined>('GET', path);
  if (value === null || value === undefined) return [];
  if (!Array.isArray(value)) {
    throw new ApiError(200, 'invalid_response', 'Expected a JSON array response');
  }
  return value;
}

const post = <T>(path: string, body?: unknown) => request<T>('POST', path, body);
const patch = <T>(path: string, body?: unknown) => request<T>('PATCH', path, body);
const put = <T>(path: string, body?: unknown) => request<T>('PUT', path, body);
const del = <T>(path: string) => request<T>('DELETE', path);

export function toBase64(bytes: Uint8Array): string {
  let binary = '';
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(binary);
}

export function encodeUtf8(text: string): Uint8Array {
  return new TextEncoder().encode(text);
}

// Request bodies use the snake_case JSON contract of the REST API.
export interface CreateProjectBody {
  workspace_id: string;
  slug: string;
  title: string;
  classification: string;
  profile: string;
  group_id: string;
}

export interface UpdateProjectBody {
  title?: string;
  classification?: string;
  profile?: string;
  group_id?: string;
}

export interface CreateSnapshotBody {
  description: string;
}

export interface UpdateShareBody {
  label?: string;
  password?: string;
  expires_at?: string;
}

export interface CreateAssetBody {
  workspace_id: string;
  name: string;
  description: string;
  group: string;
  classification: string;
  tags: string[];
  shared_across_workspaces: boolean;
  files: FileInput[];
}

export interface AttachAssetBody {
  asset_id: string;
  target_dir: string;
  mode: string;
  version: number;
}

export interface InstantiateAssetBody {
  version: number;
  workspace_id: string;
  slug: string;
}

export interface CreateKeyBody {
  user_id?: string;
  name: string;
  scopes: string[];
  expires_at?: string;
}

export interface UploadSessionBody {
  project_id: string;
  path: string;
  sha256: string;
  size: number;
}

export interface ImportBody {
  project_id: string;
  mode: string;
  manifest: Manifest;
}

export const api = {
  authMe: () => get<AuthMe>('/auth/me'),
  logout: () => post<{ ok: boolean }>('/auth/logout'),

  workspaces: () => getList<Workspace>('/api/v1/workspaces'),
  workspace: (id: string) => get<Workspace>(`/api/v1/workspaces/${encodeURIComponent(id)}`),
  groups: (workspaceID: string) =>
    getList<GroupInfo>(`/api/v1/workspaces/${encodeURIComponent(workspaceID)}/groups`),
  createGroup: (workspaceID: string, name: string) =>
    post<{ id: string }>(`/api/v1/workspaces/${encodeURIComponent(workspaceID)}/groups`, { name }),

  projects: (workspace = '', q = '') => {
    const params = new URLSearchParams();
    if (workspace) params.set('workspace', workspace);
    if (q) params.set('q', q);
    const qs = params.toString();
    return getList<Project>(`/api/v1/projects${qs ? `?${qs}` : ''}`);
  },
  createProject: (body: CreateProjectBody) => post<Project>('/api/v1/projects', body),
  project: (id: string) => get<Project>(`/api/v1/projects/${encodeURIComponent(id)}`),
  updateProject: (id: string, body: UpdateProjectBody) =>
    patch<Project>(`/api/v1/projects/${encodeURIComponent(id)}`, body),
  deleteProject: (id: string) =>
    del<{ deleted: boolean }>(`/api/v1/projects/${encodeURIComponent(id)}`),
  archiveProject: (id: string, archive: boolean) =>
    post<{ archived: boolean }>(`/api/v1/projects/${encodeURIComponent(id)}/archive`, { archive }),
  moveProject: (id: string, workspaceID: string) =>
    post<Project>(`/api/v1/projects/${encodeURIComponent(id)}/move`, { workspace_id: workspaceID }),
  copyProject: (id: string, workspaceID: string, slug: string) =>
    post<Project>(`/api/v1/projects/${encodeURIComponent(id)}/copy`, { workspace_id: workspaceID, slug }),

  files: (id: string) => getList<FileEntry>(`/api/v1/projects/${encodeURIComponent(id)}/files`),
  fileContent: async (id: string, path: string): Promise<string> => {
    const qs = new URLSearchParams({ path });
    const res = await fetch(`/api/v1/projects/${encodeURIComponent(id)}/files/content?${qs}`, {
      credentials: 'same-origin'
    });
    const text = await res.text();
    if (!res.ok) throw parseErrorBody(res.status, text);
    return text;
  },
  fileRange: (id: string, path: string, from: number, to: number) =>
    get<FileRange>(
      `/api/v1/projects/${encodeURIComponent(id)}/range?${new URLSearchParams({
        path,
        from: String(from),
        to: String(to)
      })}`
    ),
  writeFiles: (
    id: string,
    body: { mode: 'patch' | 'sync'; base_revision?: string; files: FileInput[] }
  ) => put<FileWriteResult>(`/api/v1/projects/${encodeURIComponent(id)}/files`, body),
  applyPatch: (id: string, body: PatchRequest) =>
    post<PatchResult>(`/api/v1/projects/${encodeURIComponent(id)}/patch`, body),
  diff: (id: string, from: string, to: string) =>
    get<SnapshotDiff>(
      `/api/v1/projects/${encodeURIComponent(id)}/diff?${new URLSearchParams({ from, to })}`
    ),

  snapshots: (id: string) =>
    getList<Snapshot>(`/api/v1/projects/${encodeURIComponent(id)}/snapshots`),
  createSnapshot: (id: string, body: CreateSnapshotBody) =>
    post<{ snapshot: Snapshot; created: boolean }>(
      `/api/v1/projects/${encodeURIComponent(id)}/snapshots`,
      body
    ),
  restoreSnapshot: (snapshotID: string) =>
    post<{ revision: number; snapshot: Snapshot }>(
      `/api/v1/snapshots/${encodeURIComponent(snapshotID)}/restore`
    ),
  restoreFile: (snapshotID: string, path: string) =>
    post<{ revision: number }>(`/api/v1/snapshots/${encodeURIComponent(snapshotID)}/restore-file`, {
      path
    }),
  forkSnapshot: (snapshotID: string, workspaceID: string, slug: string) =>
    post<Project>(`/api/v1/snapshots/${encodeURIComponent(snapshotID)}/fork`, { workspace_id: workspaceID, slug }),

  validate: (id: string) =>
    get<ValidationResult>(`/api/v1/projects/${encodeURIComponent(id)}/validate`),
  publish: (id: string, slug = '', confirm_classification = false, allow_indexing?: boolean) =>
    post<{ deployment: Deployment; snapshot: Snapshot }>(
      `/api/v1/projects/${encodeURIComponent(id)}/publish`,
      { slug, confirm_classification, ...(allow_indexing !== undefined ? { allow_indexing } : {}) }
    ),
  unpublish: (id: string) =>
    post<{ unpublished: number }>(`/api/v1/projects/${encodeURIComponent(id)}/unpublish`),
  preview: (id: string) =>
    post<LivePreview>(`/api/v1/projects/${encodeURIComponent(id)}/preview`),
  publicLink: (id: string) =>
    post<PreviewShare>(`/api/v1/projects/${encodeURIComponent(id)}/public-link`),
  livePreview: (id: string) =>
    post<LivePreview>(`/api/v1/projects/${encodeURIComponent(id)}/live-preview`),
  revokeLivePreview: (id: string) =>
    post<{ revoked: boolean }>(`/api/v1/live-previews/${encodeURIComponent(id)}/revoke`),
  deployments: (id: string) =>
    getList<Deployment>(`/api/v1/projects/${encodeURIComponent(id)}/deployments`),
  rollback: (deploymentID: string) =>
    post<Deployment>(`/api/v1/deployments/${encodeURIComponent(deploymentID)}/rollback`),

  shares: (id: string) => getList<Share>(`/api/v1/projects/${encodeURIComponent(id)}/shares`),
  createShare: (body: ShareOptions) => post<Share>('/api/v1/shares', body),
  updateShare: (id: string, body: UpdateShareBody) =>
    patch<Share>(`/api/v1/shares/${encodeURIComponent(id)}`, body),
  revokeShare: (id: string) =>
    post<{ revoked: boolean }>(`/api/v1/shares/${encodeURIComponent(id)}/revoke`),

  assets: (workspace = '', q = '', tag = '') => {
    const params = new URLSearchParams();
    if (workspace) params.set('workspace', workspace);
    if (q) params.set('q', q);
    if (tag) params.set('tag', tag);
    const qs = params.toString();
    return getList<Asset>(`/api/v1/assets${qs ? `?${qs}` : ''}`);
  },
  asset: (id: string) => get<Asset>(`/api/v1/assets/${encodeURIComponent(id)}`),
  createAsset: (body: CreateAssetBody) =>
    post<{ asset: Asset; version: AssetVersion }>('/api/v1/assets', body),
  assetVersions: (id: string) =>
    getList<AssetVersion>(`/api/v1/assets/${encodeURIComponent(id)}/versions`),
  createAssetVersion: (id: string, files: FileInput[]) =>
    post<AssetVersion>(`/api/v1/assets/${encodeURIComponent(id)}/versions`, { files }),
  attachAsset: (projectID: string, body: AttachAssetBody) =>
    post<{ revision: number }>(`/api/v1/projects/${encodeURIComponent(projectID)}/assets/attach`, body),
  instantiateAsset: (id: string, body: InstantiateAssetBody) =>
    post<Project>(`/api/v1/assets/${encodeURIComponent(id)}/instantiate`, body),

  stats: () => get<StorageStats>('/api/v1/stats'),
  projectStats: (id: string) =>
    get<StorageStats>(`/api/v1/projects/${encodeURIComponent(id)}/stats`),
  gc: () => post<{ removed: number; freed_bytes: number }>('/api/v1/gc'),

  createUploadSession: (body: UploadSessionBody) =>
    post<UploadSession>('/api/v1/transfers/upload-sessions', body),
  putUpload: (url: string, data: Blob) =>
    request<UploadSession>('PUT', url, undefined, { raw: data, contentType: 'application/octet-stream' }),
  completeUpload: (sessionID: string) =>
    post<{ revision: number }>('/api/v1/transfers/complete', { session_id: sessionID }),
  importFiles: (body: ImportBody) => post<{ revision: number }>('/api/v1/transfers/import', body),

  keys: () => getList<APIKey>('/api/v1/keys'),
  createKey: (body: CreateKeyBody) => post<APIKey>('/api/v1/keys', body),
  revokeKey: (id: string) => del<{ revoked: boolean }>(`/api/v1/keys/${encodeURIComponent(id)}`),
  revealKey: (id: string) =>
    post<APIKeyReveal>(`/api/v1/keys/${encodeURIComponent(id)}/secret`),
  setupLink: () => post<{ setup_token: string; redeem_endpoint: string }>('/api/v1/setup-link')
};

export type { Principal, FileEntry };
