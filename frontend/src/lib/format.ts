import { i18n } from './i18n.svelte';

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  const value = bytes / 1024 ** i;
  return `${i === 0 ? Math.round(value) : value.toFixed(value < 10 ? 1 : 0)} ${units[i]}`;
}

export function formatDate(value: string | undefined): string {
  if (!value) return '—';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return new Intl.DateTimeFormat(i18n.lang === 'en' ? 'en-GB' : 'de-DE', {
    dateStyle: 'short',
    timeStyle: 'short'
  }).format(date);
}

export function toDateTimeLocal(value: string): string {
  if (!value) return '';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return '';
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

export function fromDateTimeLocal(value: string): string {
  if (!value) return '';
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? '' : date.toISOString();
}

export const CLASSIFICATIONS = ['UNCLASSIFIED', 'GREEN', 'YELLOW', 'RED'] as const;
export const PROFILES = ['static', 'interactive', 'confidential'] as const;
export const SCOPES = [
  'projects:read',
  'projects:write',
  'files:read',
  'files:write',
  'assets:read',
  'assets:write',
  'snapshots:write',
  'deployments:write',
  'shares:read',
  'shares:write',
  'admin'
] as const;

// Groups are derived from SCOPES so a newly added scope can never be missed
// by the grouped permission picker (parity pinned by scopes.test.ts).
export const SCOPE_GROUPS: ReadonlyArray<{ id: string; labelKey: string; scopes: readonly string[] }> = [
  {
    id: 'read',
    labelKey: 'keys.scopeGroupRead',
    scopes: SCOPES.filter((s) => s.endsWith(':read'))
  },
  {
    id: 'write',
    labelKey: 'keys.scopeGroupWrite',
    scopes: SCOPES.filter((s) => s.endsWith(':write'))
  },
  { id: 'admin', labelKey: 'keys.scopeGroupAdmin', scopes: SCOPES.filter((s) => s === 'admin') }
];

export function classificationLabel(value: string): string {
  const map: Record<string, string> = {
    UNCLASSIFIED: i18n.t('classification.unclassified'),
    GREEN: i18n.t('classification.green'),
    YELLOW: i18n.t('classification.yellow'),
    RED: i18n.t('classification.red')
  };
  return (map[value] ?? value) || i18n.t('classification.none');
}

export function profileLabel(value: string): string {
  const map: Record<string, string> = {
    static: i18n.t('profile.static'),
    interactive: i18n.t('profile.interactive'),
    confidential: i18n.t('profile.confidential')
  };
  return (map[value] ?? value) || i18n.t('profile.default');
}

export function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  if (typeof err === 'string') return err;
  return i18n.t('error.unexpected');
}

export function shareUrl(shareHost: string, token: string): string {
  if (!token) return '';
  if (shareHost.startsWith('http://') || shareHost.startsWith('https://')) {
    return `${shareHost.replace(/\/$/, '')}/${token}/`;
  }
  const scheme = typeof window !== 'undefined' && window.location.protocol === 'http:' ? 'http' : 'https';
  return `${scheme}://${shareHost}/${token}/`;
}

export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}
