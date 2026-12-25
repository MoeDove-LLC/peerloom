import { useSyncExternalStore } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { useFormat } from '@/lib/format'

let back = 0
const listeners = new Set<() => void>()
/** Call when somebody has signed in again or switched back: forms then stop saying why their last request was refused. */
export const sessionBack = () => { back = Date.now(); for (const f of listeners) f() }
const useBack = () => useSyncExternalStore((f) => { listeners.add(f); return () => { listeners.delete(f) } }, () => back)

/** Turns any failure into a sentence in the reader's language. Empty when it is over, see sessionBack. */
export function useErrorText() {
  const { t, i18n } = useTranslation()
  const back = useBack()
  const { clock } = useFormat()
  return (e: unknown) => {
    if (!(e instanceof ApiError)) return t('error.internal')
    if ((e.code === 'signed_out' || e.code === 'member_changed') && e.at <= back) return ''
    if (e.code === 'throttled' && e.fields.until) return t('error.throttledUntil', { time: clock(e.fields.until) })
    return i18n.exists(`error.${e.code}`) ? t(`error.${e.code}`) : e.message
  }
}
/** Text for a field error code sent by the server. */
export function useFieldText() {
  const { t, i18n } = useTranslation()
  return (code?: string) => (code ? (i18n.exists(`field.${code}`) ? t(`field.${code}`) : code) : undefined)
}
