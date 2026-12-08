import { en, type TranslationKey, type TranslationMessages } from './locales/en';
import { tr } from './locales/tr';
import type { LanguageOption, TranslationParams } from './types';

export type { LanguageOption, TranslationFunction, TranslationParams } from './types';
export type { TranslationKey, TranslationMessages } from './locales/en';

/**
 * To add a new language in the future:
 * 1. Create `src/i18n/locales/<code>.ts` exporting a `TranslationMessages` object.
 * 2. Import it here and register its entry in `SUPPORTED_LANGUAGES` and `TRANSLATIONS`.
 * TypeScript will automatically verify that every translation key is provided.
 */
export const SUPPORTED_LANGUAGES = [
  {
    code: 'en',
    name: 'English',
    nativeName: 'English',
    shortCode: 'EN',
    intlLocale: 'en-US',
  },
  {
    code: 'tr',
    name: 'Turkish',
    nativeName: 'Türkçe',
    shortCode: 'TR',
    intlLocale: 'tr-TR',
  },
] as const satisfies readonly LanguageOption[];

export type LanguageCode = (typeof SUPPORTED_LANGUAGES)[number]['code'];

export const DEFAULT_LANGUAGE: LanguageCode = 'en';

export const TRANSLATIONS: Record<LanguageCode, TranslationMessages> = {
  en,
  tr,
};

export function isSupportedLanguage(value: unknown): value is LanguageCode {
  return typeof value === 'string' && SUPPORTED_LANGUAGES.some((lang) => lang.code === value);
}

export function getLanguageOption(code: LanguageCode): LanguageOption<LanguageCode> {
  return SUPPORTED_LANGUAGES.find((lang) => lang.code === code) ?? SUPPORTED_LANGUAGES[0];
}

export function translate(
  language: LanguageCode,
  key: TranslationKey,
  params?: TranslationParams,
): string {
  const dict = TRANSLATIONS[language] ?? TRANSLATIONS[DEFAULT_LANGUAGE];
  let template: string = dict[key] ?? TRANSLATIONS[DEFAULT_LANGUAGE][key] ?? key;

  if (!params) return template;

  for (const [paramKey, paramValue] of Object.entries(params)) {
    template = template.replace(new RegExp(`\\{${paramKey}\\}`, 'g'), String(paramValue));
  }
  return template;
}
