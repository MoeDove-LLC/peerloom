import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { CopyValue } from '@/pages/people/kit'
import { Await } from '@/pages/platform/parts'
import { RecordLink } from '@/ui/link'
import { Empty } from '@/ui/notice'

/** Stands above the settings for exchanges that keep MRTG. */
export function AboutMrtg() {
  const { t } = useTranslation()
  return <div className="max-w-xl space-y-1 border-t pt-6"><h3 className="font-semibold">{t('mrtg.title')}</h3><p className="text-muted">{t('mrtg.about')}</p></div>
}

type Check = { address: string; ports: number; skipped: { switchId: number; switch: string; portId: number; port: string; reason: string }[] }

/** What MRTG is told to measure, where scripts fetch it, and what it cannot be told. */
export function MrtgCheck() {
  const { t } = useTranslation()
  const check = useQuery({ queryKey: ['mrtg-check'], queryFn: ({ signal }) => api<Check>('/settings/mrtg-check', { signal }) })
  return (
    <section className="rounded-xl border bg-surface">
      <header className="flex flex-wrap items-baseline justify-between gap-2 border-b px-6 py-4"><h2 className="text-lg font-semibold">{t('mrtg.check')}</h2><a href="/admin/api/v4/grapher/mrtg-config" target="_blank" rel="noreferrer" className="text-brand hover:underline">{t('mrtg.open')}</a></header>
      <Await of={check}>{(c) => (
        <div className="space-y-4 px-6 py-5">
          {c.ports === 0 ? <Empty title={t('mrtg.none')} hint={t('mrtg.noneHint')} /> : <div><p>{t('mrtg.holds', { count: c.ports })}</p><p className="text-muted">{t('mrtg.secret')}</p></div>}
          <div className="space-y-1.5"><p className="font-medium">{t('mrtg.address')}</p><CopyValue value={c.address} label={t('mrtg.address')} /><p className="text-[13px] text-muted">{t('mrtg.guide')}</p></div>
          {c.skipped.length > 0 && <>
            <p>{t('mrtg.left')}</p>
            <table className="w-full text-left"><thead className="border-b text-[13px] text-muted"><tr><th scope="col" className="py-2 pr-4 font-medium">{t('mrtg.port')}</th><th scope="col" className="py-2 font-medium">{t('mrtg.why')}</th></tr></thead>
              <tbody className="divide-y divide-line">{c.skipped.map((x) => (
                <tr key={`${x.switchId} ${x.portId}`}><td className="py-2 pr-4"><RecordLink kind="switch" id={x.switchId}>{x.portId === 0 ? t('mrtg.whole', { name: x.switch }) : `${x.switch} ${x.port}`}</RecordLink></td><td className="py-2">{t(`mrtg.reason.${x.reason}`)}</td></tr>
              ))}</tbody></table>
          </>}
        </div>
      )}</Await>
    </section>
  )
}
