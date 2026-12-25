import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useFormat } from '@/lib/format'
import { Card, Standing } from '@/pages/members/parts'
import type { MemberState } from '@/pages/members/types'
import { Button } from '@/ui/button'
import { RecordLink } from '@/ui/link'

export type Resold = { id: number; name: string; shortName: string; listed: boolean; asn: number | null; state: MemberState; status: string; joinedOn: string; leftOn: string; ports: number; capacityMbps: number }
const FEW = 8

/** For the people of a reseller: who connects through it. A name leads to its page in the directory, which has the contacts. */
export function ResoldMembers({ list }: { list: Resold[] }) {
  const { t } = useTranslation()
  const { speed } = useFormat()
  const [all, setAll] = useState(false)
  return (
    <Card title={t('members.portal.resold')} action={list.length > 0 && <span className="text-[13px] text-muted">{list.length}</span>}>
      {list.length === 0 ? <p className="px-5 py-4 text-muted">{t('members.portal.noResold')}</p> : <ul className="divide-y divide-line">{(all ? list : list.slice(0, FEW)).map((m) => (
        <li key={m.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-2.5">
          <span className="min-w-0"><RecordLink kind="member" id={m.id} slug={m.listed ? m.shortName : undefined} className="font-medium">{m.name}</RecordLink>{m.asn && <span className="ml-2 font-mono text-[13px] text-muted">AS{m.asn}</span>}</span>
          <span className="flex flex-wrap items-center gap-x-3 gap-y-1 sm:ml-auto"><span className="text-[13px] text-muted">{m.ports > 0 ? [t('members.portal.resoldPorts', { count: m.ports }), speed(m.capacityMbps)].filter(Boolean).join(' · ') : t('members.portal.resoldNoPort')}</span><Standing m={m} /></span>
        </li>
      ))}</ul>}
      {!all && list.length > FEW && <p className="border-t px-5 py-2.5"><Button kind="quiet" onClick={() => setAll(true)}>{t('members.portal.resoldAll', { count: list.length })}</Button></p>}
    </Card>
  )
}
