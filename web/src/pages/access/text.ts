import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { useErrorText, useFieldText } from '@/lib/errors'

/** Error sentences: the codes of these pages first, then the shared ones. */
export function useAccessErrors() {
  const { t, i18n } = useTranslation()
  const shared = useErrorText()
  const sharedField = useFieldText()
  return {
    text: (e: unknown) => (e instanceof ApiError && i18n.exists(`access.error.${e.code}`) ? t(`access.error.${e.code}`) : shared(e)),
    field: (code?: string) => (code && i18n.exists(`access.field.${code}`) ? t(`access.field.${code}`) : sharedField(code)),
  }
}
