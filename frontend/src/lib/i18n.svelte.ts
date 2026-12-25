import { loadLang, saveLang, translate, type Lang } from './i18n';

export { LANG_STORAGE_KEY, messages } from './i18n';
export type { Lang };

let lang = $state<Lang>(loadLang());

function syncDocument(next: Lang): void {
  if (typeof document === 'undefined') return;
  document.documentElement.lang = next;
  document.title = translate(next, 'app.title');
}

// frontend/index.html provides the static DE default (lang="de", German title);
// syncDocument(loadLang()) overrides it at runtime, including on reload with stored EN.
syncDocument(loadLang());

export const i18n = {
  get lang(): Lang {
    return lang;
  },
  setLang(next: Lang): void {
    lang = next;
    saveLang(next);
    syncDocument(next);
  },
  toggle(): void {
    i18n.setLang(lang === 'de' ? 'en' : 'de');
  },
  t: (key: string, params?: Record<string, string | number>): string => translate(lang, key, params)
};
