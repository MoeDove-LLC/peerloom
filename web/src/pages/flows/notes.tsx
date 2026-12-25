import { useTranslation } from 'react-i18next'
import { useFormat } from '@/lib/format'
import { type Series, useTrafficFormat } from '@/pages/traffic/data'

/** How sure a number from that many samples is, in words. */
export function useErrorOf() {
  const { t } = useTranslation()
  const f = useTrafficFormat()
  // Beyond half of the amount a percentage would only pretend to know something.
  return (error: number | null) => (error === null ? '' : error > 0.5 ? t('flows.rough') : `±${f.percent(Math.max(error, 0.001))}`)
}

/** Below a chart from samples: that it is an estimate, and how good a one. */
export function SampleNotes({ data: d, partial }: { data: Series; partial: number }) {
  const { t } = useTranslation()
  const f = useFormat()
  const errorOf = useErrorOf()
  return (
    <div className="space-y-1 border-t px-5 py-3 text-[13px] text-muted">
      <p><span className="font-medium text-ink">{t('flows.estimate')}</span> {d.error === null ? t('flows.estimateDays') : d.error > 0.5 ? t('flows.estimateRough', { count: d.samples }) : t('flows.estimateOf', { count: d.samples, samples: f.number(d.samples), error: errorOf(d.error) })}</p>
      {d.subject.kind === 'vlan' && <p>{t('flows.sameWays')}</p>}
      {partial > 0 && <p>{t('flows.partial', { count: partial, total: d.points.length })}</p>}
      {d.atLeast && <p>{t('flows.atLeast')}</p>}
    </div>
  )
}
