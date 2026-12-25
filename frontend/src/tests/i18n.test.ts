import { afterEach, describe, expect, it, vi } from 'vitest';
import { LANG_STORAGE_KEY, loadLang, messages, saveLang, translate, type Lang } from '../lib/i18n';
import { i18n } from '../lib/i18n.svelte';

function stubStorage(initial: Record<string, string> = {}, throwOnWrite = false) {
  const data = new Map(Object.entries(initial));
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => data.get(key) ?? null,
    setItem: (key: string, value: string) => {
      if (throwOnWrite) throw new Error('storage blocked');
      data.set(key, value);
    },
    removeItem: (key: string) => data.delete(key),
    clear: () => data.clear(),
    key: (index: number) => Array.from(data.keys())[index] ?? null,
    get length() {
      return data.size;
    }
  });
  return data;
}

afterEach(() => {
  i18n.setLang('de');
  vi.unstubAllGlobals();
});

describe('i18n dictionaries', () => {
  it('has identical keys for DE and EN', () => {
    expect(Object.keys(messages.en).sort()).toEqual(Object.keys(messages.de).sort());
    expect(Object.keys(messages.de).length).toBeGreaterThan(150);
  });

  it('has no empty translations', () => {
    for (const lang of ['de', 'en'] as Lang[]) {
      for (const [key, value] of Object.entries(messages[lang])) {
        expect(value.trim(), `${lang}:${key}`).not.toBe('');
      }
    }
  });

  it('preserves representative existing German strings', () => {
    expect(messages.de['nav.projects']).toBe('Projekte');
    expect(messages.de['nav.aria']).toBe('Hauptnavigation');
    expect(messages.de['action.savePatch']).toBe('Speichern (Patch)');
    expect(messages.de['assets.title']).toBe('Asset-Bibliothek');
    expect(messages.de['domains.title']).toBe('Domain-Konfiguration');
    expect(messages.de['keys.title']).toBe('MCP & API-Schlüssel');
    expect(messages.de['shares.createTitle']).toBe('Freigabe erstellen');
    expect(messages.de['stats.title']).toBe('Speicherstatistik');
    expect(messages.de['publish.hintPrefix']).toBe(
      'Hinweis: Veröffentlichte Seiten können Aktualisierungshinweise aktivieren mit'
    );
    expect(messages.de['action.closeDialog']).toBe('Dialog schließen');
    expect(messages.de['classification.unclassified']).toBe('Nicht klassifiziert');
    expect(messages.de['profile.static']).toBe('Statisch (kein JS)');
  });

  it('provides English translations and interpolates parameters', () => {
    expect(translate('en', 'nav.projects')).toBe('Projects');
    expect(translate('en', 'login.oidc')).toBe('Sign in with OIDC');
    expect(translate('de', 'notify.saved', { revision: 4 })).toBe('Gespeichert (Revision 4).');
    expect(translate('en', 'notify.saved', { revision: 4 })).toBe('Saved (revision 4).');
  });
});

describe('t fallback', () => {
  it('falls back to German and then to the key', () => {
    const key = 'test.fallback.only.de';
    messages.de[key] = 'Nur auf Deutsch';
    try {
      expect(translate('de', key)).toBe('Nur auf Deutsch');
      expect(translate('en', key)).toBe('Nur auf Deutsch');
      expect(i18n.t(key)).toBe('Nur auf Deutsch');
      expect(translate('en', 'does.not.exist')).toBe('does.not.exist');
      expect(i18n.t('does.not.exist')).toBe('does.not.exist');
    } finally {
      delete messages.de[key];
    }
  });
});

describe('language state and persistence', () => {
  it('defaults to DE without stored language', () => {
    stubStorage();
    expect(loadLang()).toBe('de');
  });

  it('loads a valid stored language and ignores unknown values', () => {
    stubStorage({ [LANG_STORAGE_KEY]: 'en' });
    expect(loadLang()).toBe('en');
    stubStorage({ [LANG_STORAGE_KEY]: 'fr' });
    expect(loadLang()).toBe('de');
  });

  it('persists language changes and updates reactive t()', () => {
    const data = stubStorage();
    expect(i18n.lang).toBe('de');
    expect(i18n.t('nav.projects')).toBe('Projekte');

    i18n.setLang('en');
    expect(i18n.lang).toBe('en');
    expect(i18n.t('nav.projects')).toBe('Projects');
    expect(data.get(LANG_STORAGE_KEY)).toBe('en');

    i18n.toggle();
    expect(i18n.lang).toBe('de');
    expect(i18n.t('nav.projects')).toBe('Projekte');
    expect(data.get(LANG_STORAGE_KEY)).toBe('de');
  });

  it('works when localStorage is unavailable', () => {
    stubStorage({}, true);
    expect(() => saveLang('en')).not.toThrow();
    expect(loadLang()).toBe('de');
  });
});
