import { useQuery } from '@tanstack/react-query'
import { useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { useCallback } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useErrorText, useFieldText } from '@/lib/errors'
import { useFormat as useShared } from '@/lib/format'
import type { ListState } from '@/ui/table'

/** Search, filters, sorting and page of the current list live in the URL. */
export function usePageState<S extends ListState>() {
  const raw: unknown = useSearch({ strict: false })
  const state = raw as S
  const navigate = useNavigate()
  const set = useCallback((search: S) => void navigate({ to: '.', search: search as never, replace: true }), [navigate])
  return [state, set] as const
}
export const useRecordId = () => Number((useParams({ strict: false }) as { id: string }).id)

/** Opens a page of this module by its path. */
export function useGo() {
  const navigate = useNavigate()
  return useCallback((to: string, search: object = {}) => void navigate({ to, search: search as never } as never), [navigate])
}

export const query = (state: object, more: object = {}) =>
  new URLSearchParams(Object.entries({ ...state, ...more }).filter(([, v]) => v !== undefined && v !== '' && v !== false).map(([k, v]) => [k, String(v)])).toString()

export type Option = { id: number; label: string; group?: string; detail?: string; words?: string }
export type Options = Record<'infrastructures' | 'facilities' | 'racks' | 'vendors' | 'consoleServers' | 'members', Option[]> & { country: string }
export const useNetworkOptions = () => useQuery({ queryKey: ['network', 'options'], queryFn: ({ signal }) => api<Options>('/network-options', { signal }), staleTime: 0 })

/** Error texts: codes of this module first, then the shared ones. */
export function useTexts() {
  const { t, i18n } = useTranslation()
  const shared = useErrorText()
  const sharedField = useFieldText()
  return {
    error: (e: unknown) => (e instanceof ApiError && i18n.exists(`network.error.${e.code}`) ? t(`network.error.${e.code}`) : shared(e)),
    field: (code?: string) => (code && i18n.exists(`network.fieldError.${code}`) ? t(`network.fieldError.${code}`) : sharedField(code)),
  }
}
export const fieldsOf = (e: unknown): Record<string, string> => (e instanceof ApiError ? e.fields : {})

/** How this interface writes speeds and times, with what only switches need. */
export function useFormat() {
  const { i18n } = useTranslation()
  return {
    ...useShared(),
    /** "12 days", or hours and minutes while a device is young. */
    duration: (seconds: number) => {
      const unit = seconds >= 172_800 ? 'day' : seconds >= 7200 ? 'hour' : 'minute'
      return new Intl.NumberFormat(i18n.language === 'zh' ? 'zh-CN' : 'en-GB', { style: 'unit', unit, unitDisplay: 'long' }).format(Math.floor(seconds / { day: 86_400, hour: 3600, minute: 60 }[unit]))
    },
  }
}
/** aabbccddeeff as aa:bb:cc:dd:ee:ff */
export const macText = (mac: string) => mac.match(/../g)?.join(':') ?? ''
