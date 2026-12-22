import i18n from 'i18next';
import { initReactI18next } from 'react-i18next';
import en from './en';
import de from './de';
import { detectLanguage, LANGUAGE_KEY, SUPPORTED_LANGUAGES, type Language } from './language';

export { SUPPORTED_LANGUAGES, detectLanguage, type Language };

export function setLanguage(language: Language): void {
  try {
    window.localStorage.setItem(LANGUAGE_KEY, language);
  } catch {
    // Not persisted, but still switched for this session.
  }
  void i18n.changeLanguage(language);
}

if (!i18n.isInitialized) {
  void i18n.use(initReactI18next).init({
    resources: {
      en: { translation: en },
      de: { translation: de },
    },
    lng: typeof window === 'undefined' ? 'en' : detectLanguage(),
    fallbackLng: 'en',
    interpolation: { escapeValue: false },
    returnNull: false,
    // Keep the browser console clean in production.
    showSupportNotice: false,
  });
}

export default i18n;
