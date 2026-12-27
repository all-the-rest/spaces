import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  api,
  ApiError,
  asArray,
  buildHeaders,
  getList,
  encodeUtf8,
  getCsrfToken,
  parseErrorBody,
  request,
  setCsrfToken,
  toBase64
} from '../lib/api';

afterEach(() => {
  setCsrfToken('');
  vi.unstubAllGlobals();
});

describe('api client', () => {
  it('adds CSRF header only for mutating requests when a token is present', () => {
    setCsrfToken('token-123');
    expect(getCsrfToken()).toBe('token-123');
    expect(buildHeaders('GET', false)).toEqual({});
    expect(buildHeaders('POST', true)).toEqual({
      'Content-Type': 'application/json',
      'X-CSRF-Token': 'token-123'
    });
    expect(buildHeaders('DELETE', false)).toEqual({ 'X-CSRF-Token': 'token-123' });
  });

  it('parses structured error envelopes and keeps raw text otherwise', () => {
    const structured = parseErrorBody(
      409,
      JSON.stringify({ error: { code: 'patch_conflict', message: 'conflict in index.html', details: { file: 'index.html' } } })
    );
    expect(structured).toBeInstanceOf(ApiError);
    expect(structured.status).toBe(409);
    expect(structured.code).toBe('patch_conflict');
    expect(structured.message).toBe('conflict in index.html');
    expect(structured.details).toEqual({ file: 'index.html' });

    const plain = parseErrorBody(500, 'boom');
    expect(plain.code).toBe('http_error');
    expect(plain.message).toBe('boom');
  });

  it('sends JSON bodies with credentials and parses success responses', async () => {
    setCsrfToken('csrf');
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 201,
      text: async () => JSON.stringify({ id: 'prj_1' })
    });
    vi.stubGlobal('fetch', fetchMock);

    const created = await api.createProject({
      workspace_id: 'photography',
      slug: 'demo',
      title: 'Demo',
      classification: 'GREEN',
      profile: 'static',
      group_id: ''
    });
    expect(created.id).toBe('prj_1');
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/v1/projects');
    expect(init.method).toBe('POST');
    expect(init.credentials).toBe('same-origin');
    expect((init.headers as Record<string, string>)['X-CSRF-Token']).toBe('csrf');
    expect(JSON.parse(String(init.body))).toMatchObject({
      workspace_id: 'photography',
      slug: 'demo'
    });
  });

  it('creates a live preview via POST with CSRF header and encoded project id', async () => {
    setCsrfToken('csrf-live');
    const body = {
      id: 'lvp_1',
      project_id: 'prj/1',
      expires_at: '2026-12-25T12:00:00.000000000Z',
      revoked_at: '',
      created_by: 'Admin',
      label: 'Live preview',
      created_at: '2026-12-25T11:50:00.000000000Z',
      token: '0123456789abcdef',
      url: 'https://share.all-the.rest/live/0123456789abcdef/'
    };
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 201,
      text: async () => JSON.stringify(body)
    });
    vi.stubGlobal('fetch', fetchMock);

    const created = await api.livePreview('prj/1');
    expect(created).toEqual(body);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/v1/projects/prj%2F1/live-preview');
    expect(init.method).toBe('POST');
    expect((init.headers as Record<string, string>)['X-CSRF-Token']).toBe('csrf-live');
  });

  it('includes allow_indexing in publish body only when defined', async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ deployment: { id: 'dep_1' }, snapshot: { id: 'snp_1' } })
    });
    vi.stubGlobal('fetch', fetchMock);

    await api.publish('prj/1', 'demo', true, true);
    let [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/v1/projects/prj%2F1/publish');
    expect(JSON.parse(String(init.body))).toEqual({ slug: 'demo', confirm_classification: true, allow_indexing: true });

    await api.publish('prj/1', 'demo', true, false);
    [, init] = fetchMock.mock.calls[1] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toEqual({ slug: 'demo', confirm_classification: true, allow_indexing: false });

    await api.publish('prj/1', 'demo', true);
    [, init] = fetchMock.mock.calls[2] as [string, RequestInit];
    expect(JSON.parse(String(init.body))).toEqual({ slug: 'demo', confirm_classification: true });
    expect(JSON.parse(String(init.body))).not.toHaveProperty('allow_indexing');
  });

  it('reveals a key URL with POST and returns reveal metadata', async () => {
    setCsrfToken('csrf-reveal');
    const reveal = {
      key_id: 'key_1',
      secret: 'a'.repeat(64),
      url: `https://spaces.all-the.rest/mcp/${'a'.repeat(64)}`,
      revealed_at: '2026-12-25T12:00:00.000000000Z',
      reveal_count: 2
    };
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () => JSON.stringify(reveal)
    });
    vi.stubGlobal('fetch', fetchMock);

    expect(await api.revealKey('key/1')).toEqual(reveal);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/v1/keys/key%2F1/secret');
    expect(init.method).toBe('POST');
    expect((init.headers as Record<string, string>)['X-CSRF-Token']).toBe('csrf-reveal');
  });

  it('raises ApiError on failing responses', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: false,
        status: 403,
        text: async () => JSON.stringify({ error: { code: 'forbidden', message: 'forbidden' } })
      })
    );
    await expect(request('GET', '/api/v1/workspaces')).rejects.toMatchObject({
      status: 403,
      code: 'forbidden'
    });
  });

  it('normalizes null and empty list responses to [] without hiding HTTP errors', async () => {
    const listEndpoints: Array<() => Promise<unknown[]>> = [
      () => api.workspaces(),
      () => api.groups('all-the-rest'),
      () => api.projects('', ''),
      () => api.files('prj_1'),
      () => api.snapshots('prj_1'),
      () => api.deployments('prj_1'),
      () => api.shares('prj_1'),
      () => api.assets('', '', ''),
      () => api.assetVersions('ast_1'),
      () => api.keys()
    ];

    // Literal null body (v0.1.0 backend bug) must become [] for every list endpoint.
    for (const call of listEndpoints) {
      vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        text: async () => 'null'
      }));
      expect(await call()).toEqual([]);
    }

    // Empty body and [] body also yield [].
    for (const body of ['', '[]']) {
      vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, status: 200, text: async () => body }));
      expect(await getList<{ id: string }>('/api/v1/projects')).toEqual([]);
    }

    // Non-empty arrays are preserved with their typed items intact.
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () => JSON.stringify([{ id: 'prj_1' }, { id: 'prj_2' }])
    }));
    expect(await api.projects('', '')).toEqual([{ id: 'prj_1' }, { id: 'prj_2' }]);

    // Object responses are not silently converted into [].
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ error: { code: 'forbidden', message: 'forbidden' } })
    }));
    await expect(getList('/api/v1/projects')).rejects.toMatchObject({
      status: 200,
      code: 'invalid_response'
    });

    // HTTP errors still throw ApiError with the server's status/code.
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: false,
      status: 403,
      text: async () => JSON.stringify({ error: { code: 'forbidden', message: 'denied' } })
    }));
    await expect(api.projects('', '')).rejects.toBeInstanceOf(ApiError);
    await expect(api.projects('', '')).rejects.toMatchObject({ status: 403, code: 'forbidden' });
  });

  it('guards unexpected null array props with asArray', () => {
    expect(asArray<string>(null)).toEqual([]);
    expect(asArray<string>(undefined)).toEqual([]);
    expect(asArray<string>(['a'])).toEqual(['a']);
  });

  it('encodes UTF-8 text to base64', () => {
    expect(toBase64(encodeUtf8('Hallo Spaces'))).toBe('SGFsbG8gU3BhY2Vz');
    expect(toBase64(encodeUtf8('äöü'))).toBe('w6TDtsO8');
  });
});
