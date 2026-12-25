import { useQuery } from '@tanstack/react-query'
import { CircleAlert, Plus } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { Badge, Loaded, Panel, useGo, usePageState } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, Table } from '@/ui/table'
import { type Overview, type Row, places } from './data'

const tabs = ['outputs', 'router', 'mails'] as const
export function TemplatesPage() {
  const { t } = useTranslation()
  const go = useGo()
  const [state, setState] = usePageState<{ tab?: string }>()
  const tab = tabs.find((x) => x === state.tab) ?? 'outputs'
  const list = useQuery({ queryKey: ['templates', 'list'], queryFn: ({ signal }) => api<Overview>('/templates', { signal }) })
  const add = tab === 'router' && <Button kind="primary" onClick={() => go('/settings/templates/new', { kind: 'lines' })}><Plus className="size-4" />{t('templates.lines.add')}</Button>
  return (
    <Page title={t('templates.title')} intro={t('templates.intro')} actions={add || undefined}>
      <nav aria-label={t('templates.sections')} className="flex gap-1 overflow-x-auto border-b">
        {tabs.map((x) => <button key={x} type="button" aria-current={x === tab ? 'page' : undefined} onClick={() => setState({ tab: x === 'outputs' ? undefined : x })} className={cn('-mb-px cursor-pointer border-b-2 px-2 py-2 whitespace-nowrap sm:px-3', x === tab ? 'border-brand font-medium' : 'border-transparent text-muted hover:text-ink')}>{t(`templates.tab.${x}`)}</button>)}
      </nav>
      <Loaded query={list}>{(d) => (
        <div className="space-y-5">
          {[...d.outputs.flatMap((o) => o.own), ...d.lines, ...d.mails.flatMap((m) => [m.en, m.zh])].some((x) => x?.problem) && <Notice tone="warn">{t('templates.brokenHint')}</Notice>}
          {tab === 'outputs' && <Outputs value={d} />}
          {tab === 'router' && <Lines rows={d.lines} add={add} />}
          {tab === 'mails' && <Mails value={d} />}
        </div>
      )}</Loaded>
    </Page>
  )
}

function Broken() {
  const { t } = useTranslation()
  return <Badge tone="bad" icon={CircleAlert}>{t('templates.broken')}</Badge>
}

function Outputs({ value }: { value: Overview }) {
  const { t } = useTranslation()
  const { time } = useFormat()
  const go = useGo()
  return (
    <>
      <div className="max-w-3xl space-y-1 text-muted"><p>{t('templates.outputsIntro')}</p><p className="text-[13px]">{t('templates.outputsParts')}</p></div>
      {value.outputs.map((o) => (
        <Panel key={o.name} flush title={t(`templates.output.${o.name}`)} hint={t(`templates.outputAbout.${o.name}`)}
          action={<Button aria-label={t('templates.addFor', { name: t(`templates.output.${o.name}`) })} onClick={() => go('/settings/templates/new', { kind: 'output', target: o.name })}><Plus className="size-4" />{t('templates.add')}</Button>}>
          <ul className="divide-y">
            {[{ id: 0, name: o.builtIn, updatedAt: '', problem: null }, ...o.own].map((x) => (
              <li key={x.id} className="flex flex-wrap items-baseline gap-x-4 gap-y-1 px-5 py-3">
                <span className="flex min-w-44 items-center gap-2">{x.id === 0 ? <span className="font-medium">{x.name}</span> : <PageLink to={`/settings/templates/${x.id}`} className="font-medium text-brand hover:underline">{x.name}</PageLink>}
                  {x.id === 0 ? <Badge plain>{t('templates.builtIn')}</Badge> : x.problem && <Broken />}</span>
                <code className="min-w-0 flex-1 font-mono text-[13px] break-all text-muted">{o.address.replace('{template}', x.name)}</code>
                {x.updatedAt && <span className="text-[13px] text-muted">{t('templates.changed', { when: time(x.updatedAt) })}</span>}
              </li>
            ))}
          </ul>
        </Panel>
      ))}
    </>
  )
}

function Lines({ rows, add }: { rows: Row[]; add: React.ReactNode }) {
  const { t } = useTranslation()
  const { time } = useFormat()
  const scope = (x: Row) => {
    if (!places[x.target]) return 'MRTG'
    const parts = !places[x.target] ? ['MRTG'] : [x.router ? '' : x.routerKind ? t(`templates.lines.kindOf.${x.routerKind}`) : t('templates.lines.all'), x.vlan, x.family ? `IPv${x.family}` : '', x.asn ? t('templates.lines.member', { asn: `AS${x.asn}${x.member ? ` ${x.member}` : ''}` }) : ''].filter(Boolean)
    return <>{x.router && <RecordLink kind="router" id={x.routerId}>{x.router}</RecordLink>}{x.router && parts.length > 0 && ' · '}{parts.join(' · ')}</>
  }
  const columns: Column<Row>[] = [
    { key: 'name', label: t('templates.lines.name'), cell: (x) => x.name },
    { key: 'place', label: t('templates.lines.place'), cell: (x) => t(`templates.place.${x.target}`) },
    { key: 'where', label: t('templates.lines.where'), cell: scope },
    { key: 'state', label: t('templates.lines.state'), cell: (x) => (x.problem && x.enabled ? <Broken /> : x.enabled ? <Badge tone="good">{t('templates.lines.on')}</Badge> : <Badge>{t('templates.lines.off')}</Badge>) },
    { key: 'updated', label: t('templates.lines.updated'), cell: (x) => time(x.updatedAt) },
  ]
  return (
    <>
      <p className="max-w-3xl text-muted">{t('templates.lines.intro')}</p>
      <section className="overflow-hidden rounded-xl border bg-surface">
        {rows.length === 0 ? <Empty title={t('templates.lines.empty')} hint={t('templates.lines.emptyHint')} action={add} />
          : <Table label={t('templates.lines.title')} columns={columns} rows={rows} rowHref={(x) => `/settings/templates/${x.id}`} rowName={(x) => x.name} keep={['state', 'where']} />}
      </section>
    </>
  )
}

function Mails({ value }: { value: Overview }) {
  const { t } = useTranslation()
  const { time } = useFormat()
  const cell = (name: string, language: 'en' | 'zh', own: Row | null) => (
    <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
      <PageLink to={own ? `/settings/templates/${own.id}` : `/settings/templates/new?kind=mail&target=${name}&language=${language}`} aria-label={`${t('templates.mails.changeIn', { name: t(`templates.mail.${name}`), language: t(`templates.mails.${language}`) })}: ${t(own ? 'templates.own' : 'templates.builtIn')}`}>{t(own ? 'templates.own' : 'templates.builtIn')}</PageLink>
      {own?.problem ? <Broken /> : own && <span className="text-[13px] text-muted">{t('templates.changed', { when: time(own.updatedAt) })}</span>}
    </span>
  )
  return (
    <>
      <p className="max-w-3xl text-muted">{t('templates.mails.intro')}</p>
      {['members', 'accounts', 'staff'].map((g) => (
        <Panel key={g} flush title={t(`templates.mailGroup.${g}`)}>
          <table className="w-full table-fixed text-left">
            <thead><tr className="border-b text-[13px] text-muted"><th scope="col" className="w-2/5 px-5 py-2 font-medium">{t('templates.mails.mail')}</th><th scope="col" className="px-2 py-2 font-medium">{t('templates.mails.en')}</th><th scope="col" className="px-2 py-2 pr-5 font-medium">{t('templates.mails.zh')}</th></tr></thead>
            <tbody className="divide-y">
              {value.mails.filter((m) => m.group === g).map((m) => <tr key={m.name}><th scope="row" className="px-5 py-2.5 font-normal break-words">{t(`templates.mail.${m.name}`)}</th><td className="px-2 py-2.5">{cell(m.name, 'en', m.en)}</td><td className="px-2 py-2.5 pr-5">{cell(m.name, 'zh', m.zh)}</td></tr>)}
              {g === 'members' && <tr><th scope="row" className="px-5 py-2.5 font-normal">{t('templates.mails.cross')}<span className="block text-[13px] text-muted">{t('templates.mails.crossHint')}</span></th><td colSpan={2} className="px-2 py-2.5"><PageLink to="/network/panels/settings">{t('templates.mails.crossLink')}</PageLink></td></tr>}
            </tbody>
          </table>
        </Panel>
      ))}
    </>
  )
}
