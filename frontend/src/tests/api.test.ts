import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  api,
  ApiError,
  buildHeaders,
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

  it('encodes UTF-8 text to base64', () => {
    expect(toBase64(encodeUtf8('Hallo Spaces'))).toBe('SGFsbG8gU3BhY2Vz');
    expect(toBase64(encodeUtf8('äöü'))).toBe('w6TDtsO8');
  });
});
