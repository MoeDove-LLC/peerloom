import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { useErrorText, useFieldText } from '@/lib/errors'

/** Error sentences: this module's own codes first, then the shared ones. */
export function useMemberErrors() {
  const { t, i18n } = useTranslation()
  const shared = useErrorText()
  const sharedField = useFieldText()
  return {
    text: (e: unknown) => (e instanceof ApiError && i18n.exists(`members.error.${e.code}`) ? t(`members.error.${e.code}`) : shared(e)),
    field: (code?: string) => (code && i18n.exists(`members.fieldError.${code}`) ? t(`members.fieldError.${code}`) : sharedField(code)),
  }
}

export const query = (state: object) => {
  const p = new URLSearchParams(Object.entries(state).filter(([, v]) => v !== undefined && v !== '').map(([k, v]) => [k, String(v)])).toString()
  return p && `?${p}`
}

/** One flat record with dotted names, the way the server names fields. */
export function flatten(v: object, prefix = ''): Record<string, unknown> {
  return Object.entries(v).reduce<Record<string, unknown>>((out, [k, x]) => (x !== null && typeof x === 'object' && !Array.isArray(x) ? { ...out, ...flatten(x, `${prefix}${k}.`) } : { ...out, [prefix + k]: x }), {})
}
export function unflatten(flat: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const [path, v] of Object.entries(flat)) {
    const [head = '', rest] = path.split(/\.(.*)/s)
    if (rest === undefined) out[head] = v
    else out[head] = { ...(out[head] as object | undefined), [rest]: v }
  }
  return out
}
