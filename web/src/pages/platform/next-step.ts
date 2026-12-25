import { useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { type Setup, setupPages, stepAfter } from '@/pages/platform/setup'
import { offerNext } from '@/ui/messages'

/** While a new exchange is being set up, the message about a finished step leads to the next one. */
export function useNextStep(on: boolean) {
  const { t } = useTranslation()
  const client = useQueryClient()
  useEffect(() => {
    if (!on) return
    offerNext(async () => {
      const step = await stepAfter(async () => (await client.fetchQuery({ queryKey: ['home', 'queue', ''], staleTime: 0, queryFn: ({ signal }) => api<{ setup?: Setup }>('/home/queue', { signal }) })).setup)
      const to = (step && setupPages[step]) ?? '/'
      // The form for a member can lead to that of its port by itself, with the member filled in.
      return step === undefined || location.pathname === to.split('#')[0] ? undefined : { to, label: t('platform.setup.next', { step: t(`platform.setup.step.${step}`) }) }
    })
    return () => offerNext(undefined)
  }, [on, t, client])
}
