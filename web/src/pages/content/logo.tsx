import { queryOptions, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Upload } from 'lucide-react'
import { type ReactNode, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useClosedToMembers } from '@/lib/functions'
import { sessionQuery, useSession } from '@/lib/session'
import type { Logo } from '@/lib/site'
import { type LogoReply, sendFile, useProblems } from '@/pages/content/data'
import { Await, Card } from '@/pages/members/parts'
import { Button } from '@/ui/button'
import { useKeepFocus } from '@/ui/focus'
import { PageLink } from '@/ui/link'
import { LogoImage } from '@/ui/logo'
import { say } from '@/ui/messages'
import { Notice } from '@/ui/notice'
import { Time } from '@/ui/time'

const LIMIT = 2 * 1024 * 1024

/** Chooses a file and hands it over at once. */
export function PickFile({ label, busy, accept, onPick, kind }: { label: string; busy: boolean; accept: string; onPick: (f: File) => void; kind?: 'primary' }) {
  const { t } = useTranslation()
  const input = useRef<HTMLInputElement>(null)
  return (
    <span data-instant>
      <input ref={input} type="file" hidden accept={accept} aria-label={label} onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ''; if (f) onPick(f) }} />
      <Button kind={kind} disabled={busy} onClick={() => input.current?.click()}><Upload className="size-4" />{busy ? t('content.sending') : label}</Button>
    </span>
  )
}

/** Asks once more, because nothing brings it back. */
export function Remove({ label, busy, onRemove }: { label: string; busy: boolean; onRemove: () => void }) {
  const { t } = useTranslation()
  const [asking, setAsking] = useState(false)
  return asking ? <Button kind="danger" autoFocus disabled={busy} onBlur={() => setAsking(false)} onClick={onRemove}>{t('action.confirmDelete')}</Button> : <Button kind="danger" onClick={() => setAsking(true)}>{label}</Button>
}

/** The same logo on a light and on a dark page, as it is. Other websites show it without the ground that the pages here add. */
function OnBoth({ logo, alt }: { logo: Logo; alt: string }) {
  const { t } = useTranslation()
  const ground = 'flex min-h-24 min-w-0 items-center justify-center rounded-lg border p-4'
  const lost = <span className="text-[13px]">{t('content.logo.lost')}</span>
  return (
    <figure className="min-w-0 space-y-1.5">
      <div className="grid max-w-xl gap-3 sm:grid-cols-2">
        <div className={`${ground} bg-white text-black`}><LogoImage bare logo={logo} alt={alt} className="max-h-20 max-w-full" otherwise={lost} /></div>
        <div className={`${ground} bg-[#1b2b2c]`}><LogoImage bare logo={logo} alt="" className="max-h-20 max-w-full" /></div>
      </div>
      <figcaption className="text-[13px] text-muted">{t('content.logo.both')}{logo.backdrop && <span className="block">{t('content.logo.ground')}</span>}</figcaption>
    </figure>
  )
}

const logoQuery = (member: number) => queryOptions({ queryKey: ['members', 'logo', member], queryFn: ({ signal }) => api<LogoReply>(`/members/${member}/logo`, { signal }) })
/** Beside the name of a member at the head of its pages. */
export function HeadLogo({ member }: { member: number }) {
  const logo = useQuery(logoQuery(member)).data?.logo
  return logo && <LogoImage logo={logo} alt="" className="max-h-10 max-w-40" />
}

/** Shows the logo of a member and lets its people and operators change it. */
export function MemberLogoCard({ member, name }: { member: number; name: string }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const problems = useProblems()
  const staff = useSession()?.role === 'operator'
  const closed = useClosedToMembers().includes('logos')
  const key = logoQuery(member).queryKey
  const path = `/members/${member}/logo`
  const query = useQuery(logoQuery(member))
  // The button that removes a logo goes with it.
  const box = useRef<HTMLDivElement>(null)
  useKeepFocus(box, query.data?.logo?.url)
  // Other pages show it too, and the home page of the member asks for one.
  const others = () => { void client.invalidateQueries({ queryKey: ['directory'] }); void client.invalidateQueries({ queryKey: ['home'] }); void client.invalidateQueries({ queryKey: ['members', 'logos'] }) }
  const send = useMutation({ mutationFn: (f: File) => sendFile<LogoReply>(path, f, LIMIT), onSuccess: (r) => { client.setQueryData(key, r); others(); say(t('content.logo.saved')) } })
  const remove = useMutation({ mutationFn: () => api<void>(path, { method: 'DELETE' }), onSuccess: () => { client.setQueryData(key, (old?: LogoReply) => old && { ...old, logo: null }); others(); say(t('content.logo.removed')) } })
  return (
    <Card title={t('content.logo.title')} action={query.data && (
      <span className="flex flex-wrap justify-end gap-2">
        {query.data.logo && <Remove label={t('content.logo.remove')} busy={remove.isPending} onRemove={() => { send.reset(); remove.mutate() }} />}
        <PickFile label={t(query.data.logo ? 'content.logo.replace' : 'content.logo.upload')} accept="image/png" busy={send.isPending} onPick={(f) => { remove.reset(); send.mutate(f) }} />
      </span>
    )}>
      <Await of={query}>{({ logo, transparentPercent }) => (
        <div ref={box} tabIndex={-1} className="space-y-3 px-5 py-4 outline-none">
          {send.isError && <Notice tone="bad">{problems.file(send.error)}</Notice>}
          {remove.isError && <Notice tone="bad">{problems.text(remove.error)}</Notice>}
          {logo ? <OnBoth logo={logo} alt={name} /> : <p>{t(staff ? 'content.logo.noneStaff' : 'content.logo.none')}</p>}
          <p className="max-w-3xl text-[13px] text-muted">{transparentPercent > 0 ? t('content.logo.adviceEdge', { needed: transparentPercent }) : t('content.logo.advice')}</p>
          {logo && staff && <p className="text-[13px] text-muted wrap-anywhere">{t('content.logo.from', { name: logo.uploadedBy || t('platform.audit.system'), file: logo.name })} <Time at={logo.uploadedAt} /></p>}
          {staff && closed && <ClosedLogos />}
        </div>
      )}</Await>
    </Card>
  )
}

/** For operators, who can prepare logos before anybody sees them. */
export function ClosedLogos({ children }: { children?: ReactNode }) {
  const { t } = useTranslation()
  return <p className="text-[13px] text-muted">{t('content.logo.closed')} · <PageLink to="/settings?section=members">{t('platform.settings.title')}</PageLink>{children}</p>
}

/** The logo of the exchange itself, below its names in the settings. It is saved at once. */
export function ExchangeLogo() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const problems = useProblems()
  const key = ['site-logo']
  const query = useQuery({ queryKey: key, queryFn: ({ signal }) => api<{ logo: Logo | null }>('/settings/logo', { signal }) })
  const box = useRef<HTMLDivElement>(null)
  useKeepFocus(box, query.data?.logo?.url)
  const done = (logo: Logo | null, text: string) => { client.setQueryData(key, { logo }); void client.invalidateQueries({ queryKey: sessionQuery.queryKey }); say(text) }
  const send = useMutation({ mutationFn: (f: File) => sendFile<{ logo: Logo }>('/settings/logo', f, LIMIT), onSuccess: (r) => done(r.logo, t('content.logo.saved')) })
  const remove = useMutation({ mutationFn: () => api<void>('/settings/logo', { method: 'DELETE' }), onSuccess: () => done(null, t('content.logo.removed')) })
  return (
    <Card title={t('content.site.title')} action={query.data && (
      <span className="flex flex-wrap justify-end gap-2">
        {query.data.logo && <Remove label={t('content.logo.remove')} busy={remove.isPending} onRemove={() => { send.reset(); remove.mutate() }} />}
        <PickFile label={t(query.data.logo ? 'content.logo.replace' : 'content.logo.upload')} accept="image/png" busy={send.isPending} onPick={(f) => { remove.reset(); send.mutate(f) }} />
      </span>
    )}>
      <Await of={query}>{({ logo }) => (
        <div ref={box} tabIndex={-1} className="space-y-3 px-5 py-4 outline-none">
          {send.isError && <Notice tone="bad">{problems.file(send.error)}</Notice>}
          {remove.isError && <Notice tone="bad">{problems.text(remove.error)}</Notice>}
          {logo ? <OnBoth logo={logo} alt={t('content.site.title')} /> : <p>{t('content.site.none')}</p>}
          <p className="max-w-3xl text-[13px] text-muted">{t('content.site.advice')}</p>
        </div>
      )}</Await>
    </Card>
  )
}
