import { useTranslation } from 'react-i18next'
import type { Member } from '@/pages/members/types'
import { Time } from '@/ui/time'

/** What a mark is worth: when it was last confirmed here, or that it came with the import. */
function Since({ on, at }: { on: boolean; at: string }) {
  const { t } = useTranslation()
  if (!at && !on) return null
  return <span className="block text-[13px] font-normal text-muted">{at ? <>{t('members.mark.checked')} <Time at={at} /></> : t('members.mark.older')}</span>
}

export function PeeringDBMark({ m }: { m: Member }) {
  const { t } = useTranslation()
  return <>
    {m.inPeeringdb && m.asn ? <a className="text-brand hover:underline" href={`https://www.peeringdb.com/asn/${m.asn}`} target="_blank" rel="noreferrer noopener">{t('members.listed')}</a> : t(m.peeringdbCheckedAt ? 'members.notListed' : 'members.mark.never')}
    <Since on={m.inPeeringdb} at={m.peeringdbCheckedAt} />
  </>
}

export function ManrsMark({ m }: { m: Member }) {
  const { t } = useTranslation()
  return <>{t(m.inManrs ? 'members.mark.manrs' : m.manrsCheckedAt ? 'members.mark.notManrs' : 'members.mark.never')}<Since on={m.inManrs} at={m.manrsCheckedAt} /></>
}
