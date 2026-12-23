import React from 'react';
import ReactDOM from 'react-dom/client';
import i18n from './i18n';
import '../styles/tailwind.css';
import './dashboard.css';
import { finishSignIn } from '../lib/auth';
import { HOME_DASHBOARD } from '../lib/points';
import { initTheme } from '../lib/theme';
import { DashboardApp } from './DashboardApp';

initTheme();
document.documentElement.lang = i18n.language;

const id = decodeURIComponent(window.location.pathname.split('/')[2] || '') || HOME_DASHBOARD;

void finishSignIn().then(() =>
  ReactDOM.createRoot(document.getElementById('root')!).render(
    <React.StrictMode>
      <DashboardApp id={id} />
    </React.StrictMode>
  )
);
