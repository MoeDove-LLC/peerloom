import { useParams } from '@tanstack/react-router'
import { ExternalLink, Pencil } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useFunctions } from '@/lib/functions'
import { settled, useSession } from '@/lib/session'
import { useOtherMaps } from '@/pages/maps/data'
import { SignInLink } from '@/pages/members/parts'
import { Await } from '@/pages/platform/parts'
import { buttonClass } from '@/ui/button'
import { PageLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'

/** A map that another program draws, in a frame, with the way to the other maps. */
export function ExternalMapPage() {
  const { t } = useTranslation()
  const me = useSession()
  const has = useFunctions()
  const id = Number((useParams({ strict: false }) as { id: string }).id)
  const maps = useOtherMaps()
  return (
    <Await of={maps}>{({ items }) => {
      const map = items.find((m) => m.id === id)
      // Nobody says whether the map is there: a visitor may see more after signing in.
      if (!map) return <Page title={t('page.missing')}><section className="rounded-xl border bg-surface"><Empty title={t(settled(me) ? 'maps.external.missing' : 'maps.external.missingVisitor')} action={!settled(me) && <SignInLink />} /></section></Page>
      const others = [...(settled(me) && has('map') ? [{ to: '/traffic/map', name: t('maps.network.title') }] : []), ...items.map((m) => ({ to: `/traffic/maps/${m.id}`, name: m.name }))]
      return (
        <Page title={map.name} actions={<>
          {me?.role === 'operator' && <PageLink to="/settings/maps" className={buttonClass()}><Pencil className="size-4" />{t('maps.external.manage')}</PageLink>}
          <a href={map.url} target="_blank" rel="noreferrer noopener" className={buttonClass()}><ExternalLink className="size-4" />{t('maps.external.open')}</a>
        </>}>
          <section aria-label={map.name} className="overflow-hidden rounded-xl border bg-white">
            {/* The key loads the frame afresh when the address of the map has changed. */}
            <iframe key={`${map.id} ${map.url}`} src={`/api/maps/${map.id}/frame`} title={map.name} className="block w-full" style={{ height: map.frameHeight }} />
          </section>
          <p className="text-[13px] text-muted">{t(me?.role === 'operator' ? 'maps.external.blankOperator' : 'maps.external.blank')}</p>
          {others.length > 1 && (
            <nav aria-labelledby="all-maps" className="space-y-2">
              <h2 id="all-maps" className="font-semibold">{t('maps.external.all')}</h2>
              <ul className="flex flex-wrap gap-x-5 gap-y-1">{others.map((m) => <li key={m.to}><PageLink to={m.to} className="text-brand hover:underline aria-[current=page]:font-medium aria-[current=page]:text-ink">{m.name}</PageLink></li>)}</ul>
            </nav>
          )}
        </Page>
      )
    }}</Await>
  )
}
