import React, { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react';
import {
  DEFAULT_LANGUAGE,
  getLanguageOption,
  isSupportedLanguage,
  SUPPORTED_LANGUAGES,
  translate,
  type LanguageCode,
  type LanguageOption,
  type TranslationKey,
  type TranslationParams,
} from '../i18n';

const STORAGE_KEY = 'caas-language';

export interface I18nContextValue {
  language: LanguageCode;
  languageOption: LanguageOption<LanguageCode>;
  languages: readonly LanguageOption<LanguageCode>[];
  intlLocale: string;
  setLanguage: (lang: LanguageCode) => void;
  t: (key: TranslationKey, params?: TranslationParams) => string;
}

const I18nContext = createContext<I18nContextValue | null>(null);

function resolveInitialLanguage(): LanguageCode {
  if (typeof window === 'undefined') return DEFAULT_LANGUAGE;
  try {
    const stored = window.localStorage.getItem(STORAGE_KEY);
    if (isSupportedLanguage(stored)) return stored;
  } catch {
    // ignore storage access errors
  }
  return DEFAULT_LANGUAGE;
}

export function I18nProvider({ children }: { children: React.ReactNode }) {
  const [language, setLanguageState] = useState<LanguageCode>(resolveInitialLanguage);

  const languageOption = useMemo(() => getLanguageOption(language), [language]);

  const t = useCallback(
    (key: TranslationKey, params?: TranslationParams) => translate(language, key, params),
    [language],
  );

  useEffect(() => {
    document.documentElement.lang = language;
    document.title = translate(language, 'app.documentTitle');
    try {
      window.localStorage.setItem(STORAGE_KEY, language);
    } catch {
      // ignore storage errors
    }
  }, [language]);

  const setLanguage = useCallback((next: LanguageCode) => {
    if (isSupportedLanguage(next)) {
      setLanguageState(next);
    }
  }, []);

  const value = useMemo<I18nContextValue>(
    () => ({
      language,
      languageOption,
      languages: SUPPORTED_LANGUAGES,
      intlLocale: languageOption.intlLocale,
      setLanguage,
      t,
    }),
    [language, languageOption, setLanguage, t],
  );

  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

export function useI18n(): I18nContextValue {
  const ctx = useContext(I18nContext);
  if (!ctx) {
    throw new Error('useI18n must be used within an I18nProvider');
  }
  return ctx;
}
