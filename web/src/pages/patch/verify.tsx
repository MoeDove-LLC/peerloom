import { useQuery } from '@tanstack/react-query'
import { useParams } from '@tanstack/react-router'
import { CircleCheck, CircleX, Info, type LucideIcon, TriangleAlert } from 'lucide-react'
import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { useSession } from '@/lib/session'
import { Button, buttonClass } from '@/ui/button'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { useMessages } from './data'
import { useGo, usePathId } from './nav'
import { Facts } from './parts'

type Check = {
  result: 'valid' | 'connected' | 'expired' | 'withdrawn' | 'invalid'; reference?: string; issuedOn?: string; expiresOn?: string; facility?: string; rack?: string; panel?: string; port?: string; duplexNumber?: number
  cable?: string; connector?: string; exchange: string; supportEmail: string; supportPhone: string
}
const looks: Record<Check['result'], { icon: LucideIcon; tone: string }> = {
  valid: { icon: CircleCheck, tone: 'text-good' }, connected: { icon: Info, tone: 'text-warn' }, expired: { icon: TriangleAlert, tone: 'text-warn' }, withdrawn: { icon: CircleX, tone: 'text-bad' }, invalid: { icon: CircleX, tone: 'text-bad' },
}

/** Where the QR code on a letter leads. Read by facility staff, often on a phone, with no account. */
export function LetterCheckPage() {
  const { t, i18n } = useTranslation()
  const say = useMessages()
  const { day } = useFormat()
  const { id, code } = useParams({ strict: false }) as { id: string; code: string }
  const query = useQuery({ queryKey: ['patch-letter', id, code], queryFn: ({ signal }) => api<Check>(`/patch/letters/${encodeURIComponent(id)}/${encodeURIComponent(code)}`, { signal }), retry: false, staleTime: 0, refetchOnWindowFocus: false })
  const c = query.data
  const { icon: Icon, tone } = looks[c?.result ?? 'invalid']
  return (
    <main className="mx-auto min-h-dvh max-w-lg space-y-5 px-4 py-8">
      <title>{t('patch.verify.title')}</title>
      <meta name="robots" content="noindex, nofollow" />
      <header className="flex items-center justify-between gap-3">
        <div><h1 className="text-xl font-semibold tracking-tight">{t('patch.verify.title')}</h1>{c?.exchange && <p className="text-muted">{c.exchange}</p>}</div>
        <Button kind="quiet" lang={i18n.language === 'zh' ? 'en' : 'zh-CN'} onClick={() => void i18n.changeLanguage(i18n.language === 'zh' ? 'en' : 'zh')}>{i18n.language === 'zh' ? 'English' : '中文'}</Button>
      </header>
      {query.isError ? <Notice tone="bad"><p>{say.error(query.error)}</p><Button className="mt-3" onClick={() => void query.refetch()}>{t('action.retry')}</Button></Notice> : !c ? <p role="status" className="text-muted">{t('patch.verify.checking')}</p> : (
        <section className="space-y-5 rounded-xl border bg-surface p-5">
          <div role="status" className="flex items-start gap-3"><Icon aria-hidden className={cn('size-8 shrink-0', tone)} /><div><h2 className={cn('text-lg font-semibold', tone)}>{t(`patch.verify.${c.result}`)}</h2><p>{t(`patch.verify.${c.result}Hint`)}</p></div></div>
          {c.reference && <Facts rows={[
            [t('patch.reference'), c.reference], [t('patch.facility'), c.facility], [t('patch.rack'), c.rack], [t('patch.panel.one'), c.panel], [t('patch.port'), c.port], [t('patch.duplexNumber'), c.duplexNumber],
            [t('patch.panel.cable'), c.cable && `${t(`patch.cable.${c.cable}`)}, ${t(`patch.connector.${c.connector!}`)}`], [t('patch.verify.issued'), day(c.issuedOn)], [t('patch.verify.expires'), day(c.expiresOn)],
          ]} />}
          {(c.supportEmail || c.supportPhone) && <p className="border-t pt-4 text-muted">{t('patch.verify.ask')} {c.supportEmail && <a className="text-brand underline" href={`mailto:${c.supportEmail}`}>{c.supportEmail}</a>} {c.supportPhone && <a className="text-brand underline" href={`tel:${c.supportPhone.replace(/[^+\d]/g, '')}`}>{c.supportPhone}</a>}</p>}
        </section>
      )}
    </main>
  )
}

/** Addresses from mail sent before the change of system still lead somewhere. */
export function OldAddress() {
  const { t } = useTranslation()
  const go = useGo()
  const id = usePathId()
  const staff = useSession()?.role === 'operator'
  useEffect(() => { void (staff ? go('/network/cross-connects', { port: id }, true) : go('/cross-connects', { id }, true)) }, [go, id, staff])
  return <p role="status" className="text-muted">{t('list.loading')}</p>
}
export function OldFileAddress() {
  const { t } = useTranslation()
  const id = usePathId()
  return <Page title={t('patch.files.title')} intro={t('patch.oldFile')}><a href={`/api/patch/files/${id}`} download className={buttonClass('primary')}>{t('patch.oldFileGet')}</a></Page>
}
