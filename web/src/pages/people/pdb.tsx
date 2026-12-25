import { queryOptions, useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'
import { api } from '@/lib/api'
import { Button, buttonClass } from '@/ui/button'
import { Notice } from '@/ui/notice'

// Sign-in with PeeringDB as the sign-in page needs it. It is loaded with every
// page, so it stays apart from the account pages.

/** What came of a way to PeeringDB and back. The server puts one of these into the address, and nothing else is shown. */
const outcomes = ['connected', 'cancelled', 'again', 'off', 'busy', 'unavailable', 'rejected', 'unverified', 'known_address', 'disconnected', 'no_new_accounts', 'no_network', 'no_member', 'disabled', 'other_session', 'not_yours', 'taken', 'already', 'failed'] as const
export type Outcome = (typeof outcomes)[number]
export const outcome = z.enum(outcomes).optional().catch(undefined)

export function OutcomeNotice({ outcome: o }: { outcome: Outcome }) {
  const { t } = useTranslation()
  return <Notice tone={o === 'connected' || o === 'cancelled' ? 'info' : 'bad'}>{t(`people.pdb.outcome.${o}`)}</Notice>
}

export const waysQuery = queryOptions({ queryKey: ['ways'], queryFn: ({ signal }) => api<{ peeringdb: boolean }>('/session/ways', { signal }), staleTime: 60_000 })
/** Whether people can sign in with PeeringDB here. False until the server has said so. */
export const usePeeringDB = () => useQuery(waysQuery).data?.peeringdb ?? false

/** The way there leads through the server, so it is an ordinary link and not one of the router. language is that of the page: letters come in it. */
export const toPeeringDB = (language: string, next = '/') => `/auth/login/peeringdb?lang=${language}${next === '/' ? '' : `&next=${encodeURIComponent(next)}`}`

/** The second way in, below the form for the password, or the only one for people without a password. onNewTab: goes there itself, so that this page stays. */
export function OrPeeringDB({ next, only, onNewTab }: { next?: string; only?: boolean; onNewTab?: () => void }) {
  const { t, i18n } = useTranslation()
  if (!usePeeringDB()) return null
  return (
    <div className="mt-4 space-y-4">
      {!only && <p className="flex items-center gap-3 text-[13px] text-muted before:flex-1 before:border-t before:border-line after:flex-1 after:border-t after:border-line">{t('people.pdb.or')}</p>}
      {onNewTab ? <><Button className="w-full" aria-describedby="pdb-tab" onClick={onNewTab}>{t('people.pdb.signIn')}</Button><p id="pdb-tab" className="text-[13px] text-muted">{t('people.pdb.newTab')}</p></>
        : <a href={toPeeringDB(i18n.language, next)} className={buttonClass('plain', 'w-full')}>{t('people.pdb.signIn')}</a>}
    </div>
  )
}
