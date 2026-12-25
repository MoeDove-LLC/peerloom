import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'

/** For visitors: a link to the documents when the exchange shows any. */
export function PublicDocumentsLink() {
  const { t } = useTranslation()
  // The documents page asks the same, so it shares the answer.
  const { data } = useQuery({ queryKey: ['documents', {}], queryFn: ({ signal }) => api<{ items: unknown[]; folders: unknown[] }>('/documents', { signal }) })
  if (!data || data.items.length + data.folders.length === 0) return null
  return <Link to={'/documents' as '/'} className="rounded-lg px-2.5 py-1.5 whitespace-nowrap hover:bg-raised" activeProps={{ className: 'bg-brand-soft font-medium' }}>{t('platform.documents.title')}</Link>
}
