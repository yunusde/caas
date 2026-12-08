export type TranslationParams = Record<string, string | number>;

export interface LanguageOption<Code extends string = string> {
  code: Code;
  /** English name of the language (useful for tooltips / accessibility) */
  name: string;
  /** Native display name shown in the language switcher */
  nativeName: string;
  /** Compact 2-letter uppercase code shown in the header trigger */
  shortCode: string;
  /** BCP-47 locale tag for Intl formatting */
  intlLocale: string;
}

export type TranslationFunction<Key extends string = string> = (
  key: Key,
  params?: TranslationParams,
) => string;
