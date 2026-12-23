/// <reference types="vite/client" />
// First: configures the kernel shell services (key prefix, API client, routing) before any other module runs.
import './shell/hostConfig'
// Rail, ⌘K and home module table, logo, top bar trays and the ticker (after hostConfig: key prefix).
import './shell/shellModules'
import './shell/shellComponents'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import './index.css'
import App from './App'
import { initPwa } from './shell/pwa'
import { installLegacyRedirects } from '@workbench/shell'

// Before the first render: the shell reads its initial module from the (rewritten) address.
installLegacyRedirects()
initPwa()

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>,
)

// Installable app + offline shell (public/sw.js). Service workers need a secure context (HTTPS or
// localhost) and are skipped in the Vite dev server so hot reload keeps working.
if (import.meta.env.PROD && 'serviceWorker' in navigator && window.isSecureContext) {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('/sw.js').catch(() => {})
  })
}
