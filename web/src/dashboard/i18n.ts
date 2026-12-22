import i18n from 'i18next';
import { initReactI18next } from 'react-i18next';
import { authDe, authEn } from '../i18n/auth';
import { dashboardDe, dashboardEn } from '../i18n/dashboard';
import { detectLanguage } from '../i18n/language';

/** The dashboard page loads its own few strings, not the editor's. */
void i18n.use(initReactI18next).init({
  resources: {
    en: { translation: { auth: authEn, dashboard: dashboardEn } },
    de: { translation: { auth: authDe, dashboard: dashboardDe } },
  },
  lng: detectLanguage(),
  fallbackLng: 'en',
  interpolation: { escapeValue: false },
  returnNull: false,
  showSupportNotice: false,
});

export default i18n;
