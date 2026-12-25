import { useQuery } from '@tanstack/react-query'
import { Download } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { Button, buttonClass } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Own, useMessages } from './data'
import { usePageState } from './nav'
import { CopyText, Facts, Prose, Section, StateBadge, Warning } from './parts'
import { FileLink } from './port'

/** What members see of the cross-connects that belong to them. */
export function OwnCrossConnectsPage() {
  const { t } = useTranslation()
  const say = useMessages()
  const { day } = useFormat()
  const [state, onState] = usePageState<{ id?: number; past?: number }>()
  const query = useQuery({ queryKey: ['patch', 'mine'], queryFn: ({ signal }) => api<{ current: Own[]; past: Own[] }>('/patch/mine', { signal }) })
  return (
    <Page title={t('patch.own.title')} intro={t('patch.own.intro')}>
      {query.isError ? <Notice tone="bad"><p>{say.error(query.error)}</p><Button className="mt-3" onClick={() => void query.refetch()}>{t('action.retry')}</Button></Notice>
        : !query.data ? <p role="status" className="py-16 text-center text-muted">{t('list.loading')}</p>
        : query.data.current.length + query.data.past.length === 0 ? <section className="rounded-xl border bg-surface"><Empty title={t('patch.own.empty')} hint={t('patch.own.emptyHint')} /></section>
        : (
          <>
            <ul className="space-y-3">{query.data.current.map((c) => (
              <li key={c.id}>
                <article aria-label={c.reference} className="rounded-xl border bg-surface p-4 sm:p-5">
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div><h2 className="font-semibold">{c.description || `${c.panel} · ${c.port}`}</h2><p className="text-muted">{c.facility}, {c.rack} · <span className="font-mono text-[13px]">{c.reference}</span></p></div>
                    <StateBadge state={c.state} />
                  </div>
                  <Progress own={c} />
                  <div className="mt-4 flex flex-wrap gap-2">
                    <LetterLink own={c} />
                    <Button onClick={() => onState({ id: c.id })}>{t('patch.own.open')}</Button>
                  </div>
                </article>
              </li>
            ))}</ul>
            {query.data.past.length > 0 && (
              <section className="space-y-3"><h2 className="font-semibold">{t('patch.own.past')}</h2>
                <ul className="divide-y overflow-hidden rounded-xl border bg-surface">{query.data.past.map((c) => (
                  <li key={c.id}><button type="button" onClick={() => onState({ past: c.id })} className="flex w-full cursor-pointer flex-wrap items-baseline justify-between gap-x-4 px-4 py-3 text-left hover:bg-raised">
                    <span>{c.description || `${c.panel} · ${c.port}`} <span className="text-muted">{c.facility}, {c.rack}</span></span>
                    <span className="text-muted">{c.movedTo ? t('patch.history.movedTo', { place: `${c.movedTo.panel} ${c.movedTo.name}` }) : c.ceasedOn ? t('patch.own.ended', { day: day(c.ceasedOn) }) : t('patch.own.moved')}</span>
                  </button></li>
                ))}</ul>
              </section>
            )}
          </>
        )}
      <OwnDrawer path={state.id ? `/patch/mine/${state.id}` : state.past ? `/patch/mine/past/${state.past}` : null} onClose={() => onState({})} />
    </Page>
  )
}

/** The steps a connection goes through, with the day each one happened. */
function Progress({ own: c }: { own: Own }) {
  const { t } = useTranslation()
  const { day } = useFormat()
  const steps: [string, string | null][] = [['ready', c.assignedOn], ['connected', c.connectedOn]]
  if (c.state === 'awaiting_cease') steps.push(['ceasing', c.ceaseRequestedOn])
  return (
    <ol className="mt-4 flex flex-wrap gap-x-6 gap-y-2">
      {steps.map(([key, on]) => (
        <li key={key} className="flex items-center gap-2"><span aria-hidden className={cn('size-2.5 rounded-full border', on ? 'border-brand bg-brand' : 'border-muted')} /><span className={on ? undefined : 'text-muted'}>{t(`patch.own.${key}`)}</span><span className="text-[13px] text-muted">{on ? day(on) : t('patch.own.waiting')}</span></li>
      ))}
    </ol>
  )
}
function LetterLink({ own: c }: { own: Own }) {
  const { t } = useTranslation()
  const { day } = useFormat()
  if (c.state !== 'awaiting_xconnect' || !c.letterExpiresOn) return null
  if (c.letterExpired) return orders(c) === 'Exchange' ? null : <Warning>{t('patch.own.letterExpired')}</Warning>
  return <span className="flex flex-wrap items-center gap-3"><a href={`/api/patch/ports/${c.id}/letter`} download className={buttonClass('primary')}><Download aria-hidden className="size-4" />{t('patch.own.letter')}</a><span className="text-[13px] text-muted">{t('patch.own.letterUntil', { day: day(c.letterExpiresOn) })}</span></span>
}

/** Who deals with the facility. Where nobody is recorded, it is the member. */
const orders = (c: Own) => (!c.ownedBy || c.ownedBy === 'member' ? '' : c.ownedBy === 'ixp' ? 'Exchange' : 'Other')

function OwnDrawer({ path, onClose }: { path: string | null; onClose: () => void }) {
  const { t } = useTranslation()
  const say = useMessages()
  const { day } = useFormat()
  const query = useQuery({ queryKey: ['patch', 'own', path], queryFn: ({ signal }) => api<Own>(path!, { signal }), enabled: !!path })
  const c = query.data
  return (
    <Drawer open={!!path} onClose={onClose} title={c ? `${c.panel} · ${c.port}` : t('patch.port')} description={c ? `${c.reference} · ${c.facility}, ${c.rack}` : undefined}>
      <div className="flex-1 space-y-6 overflow-y-auto px-6 py-5">
        {query.isError ? <Notice tone="bad">{say.error(query.error)}</Notice> : !c ? <p role="status" className="text-muted">{t('list.loading')}</p> : (
          <>
            <StateBadge state={c.state} className="text-base" />
            {c.state === 'awaiting_xconnect' && <p>{t(`patch.own.howTo${orders(c)}`)}</p>}
            {c.state === 'awaiting_cease' && <p>{t(`patch.own.howToCease${orders(c)}`)}</p>}
            <LetterLink own={c} />
            <Facts rows={[
              [t('patch.facility'), c.facility], [t('patch.rack'), c.rack], [t('patch.panel.one'), c.panel], [t('patch.port'), <CopyText key="p" value={c.port} />], [t('patch.duplexNumber'), c.duplexNumber],
              [t('patch.panel.cable'), `${t(`patch.cable.${c.cable}`)}, ${t(`patch.connector.${c.connector}`)}`], [t('patch.switchPort'), `${c.switch} ${c.switchPort}`.trim().replace(' :: ', ' ')],
              [t('patch.coloCircuitRef'), c.coloCircuitRef && <CopyText value={c.coloCircuitRef} />], [t('patch.coloBillingRef'), c.coloBillingRef && <CopyText value={c.coloBillingRef} />], [t('patch.description'), c.description],
              [t('patch.assignedOn'), day(c.assignedOn)], [t('patch.connectedOn'), day(c.connectedOn)], [t('patch.ceaseRequestedOn'), day(c.ceaseRequestedOn)], [t('patch.ceasedOn'), day(c.ceasedOn)],
              [t('patch.own.movedTo'), c.movedTo && `${c.movedTo.panel} ${c.movedTo.name}, ${c.movedTo.reference}`],
              [t('patch.chargeable'), t(`patch.charge.${c.chargeable}`)], [t('patch.ownedBy'), c.ownedBy && t(`patch.owner.${c.ownedBy}`)],
            ]} />
            {c.notes && <Section title={t('patch.notes')}><Prose>{c.notes}</Prose></Section>}
            {c.files.length > 0 && <Section title={t('patch.files.title')}><ul className="divide-y rounded-lg border">{c.files.map((f) => <li key={f.id} className="flex px-3 py-2"><FileLink file={f} /></li>)}</ul></Section>}
          </>
        )}
      </div>
    </Drawer>
  )
}
