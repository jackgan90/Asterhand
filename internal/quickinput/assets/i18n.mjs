import {catalog, defaultFallback, locales} from './i18n-catalog.mjs';
import {createI18nRuntime} from '../../../web/sharedassets/i18n-runtime.mjs';

export {catalog, defaultFallback, locales};

export const {
  validLocale,
  validPreference,
  matchLocale,
  getLocale,
  currentLocaleEntry,
  onLocaleChange,
  setLocale,
  hasKey,
  t,
  localizeMessage,
  localizeError,
  applyI18n,
  formatDateTime,
  formatShortTime,
} = createI18nRuntime({catalog, defaultFallback, locales});
