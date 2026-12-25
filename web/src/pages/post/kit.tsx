import { useTranslation } from 'react-i18next'
import { useFieldText } from '@/lib/errors'

/** Text for a field error code: this module's own first, then the shared ones. */
export function usePostFieldText() {
  const { t, i18n } = useTranslation()
  const shared = useFieldText()
  return (code?: string) => (code && i18n.exists(`post.field.${code}`) ? t(`post.field.${code}`) : shared(code))
}
