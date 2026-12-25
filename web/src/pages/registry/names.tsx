import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { countryName } from '@/lib/countries'
import { useFormat } from '@/lib/format'
import { settled, useSession } from '@/lib/session'
import { Raw } from '@/pages/platform/parts'
import { useTexts } from '@/pages/registry/kit'
import { Ago, Code, Loaded, PageLink } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { Notice } from '@/ui/notice'

export type AsName = { asn: number; name: string; class: string; country: string }

/** Names of AS numbers, as far as they are known. Visitors see the numbers alone. */
export function useAsNames(asns: (string | number)[]) {
  const me = useSession()
  const list = [...new Set(asns.map(Number))].filter((n) => n > 0).sort((a, b) => a - b).slice(0, 500).join(',')
  const names = useQuery({ queryKey: ['as-names', list], enabled: settled(me) && list !== '', staleTime: 600_000, queryFn: ({ signal }) => api<{ items: AsName[] }>(`/as-names?asns=${list}`, { signal }) })
  return new Map(names.data?.items.map((n) => [n.asn, n.name]))
}

/** The networks a route has passed, with their names. Repeated numbers stand once, with how often. */
export function AsPath({ path }: { path: string[] }) {
  const { t } = useTranslation()
  const names = useAsNames(path)
  const known = settled(useSession())
  const steps: { asn: string; times: number }[] = []
  for (const asn of path) { const last = steps.at(-1); if (last?.asn === asn) last.times++; else steps.push({ asn, times: 1 }) }
  return (
    <ol className="flex flex-wrap gap-x-4 gap-y-1">{steps.map((s, i) => (
      <li key={i} className="flex items-baseline gap-1.5"><span className="font-mono text-[13px]">{known && /^\d+$/.test(s.asn) ? <PageLink to="/lookup" search={{ q: `AS${s.asn}` }}>{s.asn}</PageLink> : s.asn}</span>{names.get(Number(s.asn)) && <span>{names.get(Number(s.asn))}</span>}{s.times > 1 && <span className="text-[13px] text-muted">{t('registry.names.times', { count: s.times })}</span>}</li>
    ))}</ol>
  )
}

/** What the list says about one number: its name, what kind of network it is, and where. */
export function NameLine({ name: n }: { name: AsName }) {
  const { t, i18n } = useTranslation()
  const more = [n.class && n.class !== 'Unknown' && t('registry.names.class', { value: n.class }), n.country && countryName(n.country, i18n.language)].filter(Boolean)
  return <p><span className="font-medium">{n.name}</span>{more.length > 0 && <span className="text-muted"> · {more.join(' · ')}</span>}</p>
}

/** Under the settings of lookups: how old the list is, and a way to fetch it now. */
export function NamesState({ on }: { on: boolean }) {
  const { t } = useTranslation()
  const text = useTexts()
  const f = useFormat()
  const client = useQueryClient()
  const list = useQuery({ queryKey: ['as-names', 'list'], queryFn: ({ signal }) => api<{ names: number; at: string; source: string; skipped: number }>('/as-names/list', { signal }), refetchInterval: on ? 5000 : false })
  const jobs = useQuery({ queryKey: ['jobs'], enabled: on, queryFn: ({ signal }) => api<{ items: { name: string; status: string; running: boolean; requested: boolean; result?: { detail?: string } }[] }>('/jobs', { signal }), refetchInterval: 5000 })
  const run = useMutation({ mutationFn: () => api<void>('/jobs/as-names/run', { method: 'POST' }), onSettled: () => void client.invalidateQueries({ queryKey: ['jobs'] }) })
  const job = jobs.data?.items.find((j) => j.name === 'as-names')
  const busy = run.isPending || !!job?.running || !!job?.requested
  return (
    <section className="rounded-xl border bg-surface">
      <header className="flex flex-wrap items-center justify-between gap-2 border-b px-6 py-4"><h2 className="text-lg font-semibold">{t('registry.names.title')}</h2>{on && <Button disabled={busy} onClick={() => run.mutate()}>{t(busy ? 'registry.names.fetching' : 'registry.names.fetch')}</Button>}</header>
      <Loaded query={list}>{(d) => (
        <div className="space-y-3 px-6 py-5">
          {run.isError && <Notice tone="bad">{text.error(run.error)}</Notice>}
          {on && job?.status === 'failed' && !busy && <Notice tone="warn"><p>{t('platform.jobs.result.as_names_unread')}</p><Raw text={job.result?.detail} /></Notice>}
          <p>{d.names === 0 ? t(on ? 'registry.names.none' : 'registry.names.noneOff') : <>{t('registry.names.count', { count: d.names, n: f.number(d.names) })} {d.at ? <>{t('registry.names.from')} <Ago at={d.at} /></> : t('registry.names.imported')}</>}</p>
          {d.skipped > 0 && <p className="text-muted">{t('registry.names.skipped', { count: d.skipped, n: f.number(d.skipped) })}</p>}
          <p className="text-muted">{t('registry.names.file')}</p>
          <Code label={t('registry.names.shell')} text="sudo peerloom-run registry names FILE" />
        </div>
      )}</Loaded>
    </section>
  )
}
