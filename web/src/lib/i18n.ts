import i18n from 'i18next'
import { initReactI18next } from 'react-i18next'

const KEY = 'peerloom.lang'
const tag = (l: string) => (l === 'zh' ? 'zh-CN' : 'en')
const stored = localStorage.getItem(KEY)
const initial = stored === 'zh' || stored === 'en' ? stored : navigator.language.toLowerCase().startsWith('zh') ? 'zh' : 'en'

// locales.ts joins the texts of all modules at build time and checks that both
// languages have the same ones, so only the language in use is loaded.
const load = { en: () => import('virtual:texts/en'), zh: () => import('virtual:texts/zh') }
/** Settles when the texts are there. */
export const ready = i18n.use(initReactI18next).use({
  type: 'backend',
  read: (l: 'en' | 'zh', _: string, done: (e: unknown, texts: object | null) => void) => { load[l]().then((m) => done(null, m.default), (e: unknown) => done(e, null)) },
}).init({ lng: initial, supportedLngs: ['en', 'zh'], fallbackLng: false, interpolation: { escapeValue: false } })
document.documentElement.lang = tag(initial)
i18n.on('languageChanged', (l) => {
  localStorage.setItem(KEY, l)
  document.documentElement.lang = tag(l)
})
export default i18n
