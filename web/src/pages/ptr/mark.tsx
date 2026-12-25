import { useQuery } from '@tanstack/react-query'
import { ArrowLeftRight, CircleCheck, CircleDashed, CircleX, CircleHelp, UserRound } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useSession } from '@/lib/session'
import { PageLink } from '@/ui/link'
import type { Mark, State } from './data'

const looks: Record<State, [typeof CircleCheck, string]> = {
  ok: [CircleCheck, 'text-good'], waiting: [CircleDashed, 'text-brand'], failed: [CircleX, 'text-bad'], conflict: [ArrowLeftRight, 'text-warn'], left: [UserRound, 'text-muted'], unknown: [CircleHelp, 'text-muted'],
}
export function StateMark({ state, children }: { state: State; children?: string }) {
  const { t } = useTranslation()
  const [Icon, tone] = looks[state]
  return <span className="inline-flex items-center gap-1.5 whitespace-nowrap font-medium"><Icon aria-hidden className={cn('size-4 shrink-0', tone)} />{children ?? t(`ptr.state.${state}`)}</span>
}

/** Why a record is not as it should be, or what is about to happen to it. */
export function useReason() {
  const { t, i18n } = useTranslation()
  return (m: Mark) => {
    if (m.reason) return t(`ptr.reason.${m.reason}`, { detail: m.detail, defaultValue: m.reason })
    return m.step && i18n.exists(`ptr.step.${m.step}`) ? t(`ptr.step.${m.step}`) : ''
  }
}

/**
 * Beside a host name: whether the PTR record at Cloudflare says the same. Only
 * for operators, and nothing where the records are not kept there. as tells
 * when to ask again, such as the version of the port.
 */
export function PtrMark({ port, vlan, address, as }: { port?: number; vlan?: number; address: string; as?: unknown }) {
  const { t } = useTranslation()
  const reason = useReason()
  const marks = useQuery({
    queryKey: ['ptr', 'marks', port ? 'port' : 'vlan', port ?? vlan, as], enabled: useSession()?.role === 'operator',
    queryFn: ({ signal }) => api<{ items: Record<string, Mark & { subnetId: number }> }>(`/ptr/marks?${port ? `port=${port}` : `vlan=${vlan}`}`, { signal }),
    refetchInterval: (q) => (Object.values(q.state.data?.items ?? {}).some((m) => m.state === 'waiting') ? 10_000 : false),
  })
  const m = marks.data?.items[address]
  if (!m) return null
  return (
    <span className="mt-0.5 flex flex-wrap items-center gap-x-2 text-[13px]">
      <PageLink to={`/settings/reverse-dns?subnet=${m.subnetId}&q=${encodeURIComponent(address)}`} className="hover:underline"><StateMark state={m.state}>{t(`ptr.mark.${m.state}`)}</StateMark></PageLink>
      {m.state !== 'ok' && <span className="text-muted">{m.state === 'conflict' || m.state === 'left' ? m.there.join(', ') : reason(m)}</span>}
    </span>
  )
}
