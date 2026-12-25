export type Theme = 'system' | 'light' | 'dark'
const KEY = 'peerloom.theme'
const media = matchMedia('(prefers-color-scheme: dark)')

export const getTheme = (): Theme => (localStorage.getItem(KEY) as Theme | null) ?? 'system'
const paint = () => {
  const t = getTheme()
  document.documentElement.classList.toggle('dark', t === 'dark' || (t === 'system' && media.matches))
}
export function setTheme(t: Theme) {
  localStorage.setItem(KEY, t)
  paint()
}
media.addEventListener('change', paint)
