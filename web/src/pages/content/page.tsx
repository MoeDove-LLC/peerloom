import { useQuery } from '@tanstack/react-query'
import { useParams } from '@tanstack/react-router'
import { Pencil } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { settled, useSession } from '@/lib/session'
import { type Contact, type Reading, inLanguage, titleOf, useReader } from '@/pages/content/data'
import { Markdown } from '@/pages/content/markdown'
import { Await, Card, SignInLink } from '@/pages/members/parts'
import { buttonClass } from '@/ui/button'
import { PageLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'

/** A page that the exchange has written, or its contacts at /pages/support. */
export function OwnPageView() {
  const { t, i18n } = useTranslation()
  const me = useSession()
  const { slug } = useParams({ strict: false }) as { slug: string }
  const query = useQuery({ queryKey: ['pages', 'one', slug, useReader()], queryFn: ({ signal }) => api<Reading>(`/pages/${encodeURIComponent(slug)}`, { signal }) })
  // Nobody says whether the page is there: a visitor may see more after signing in.
  if (query.error instanceof ApiError && query.error.status === 404) return <Page title={t('page.missing')}><Card><Empty title={t(settled(me) ? 'content.page.missing' : 'content.page.missingVisitor')} hint={settled(me) ? undefined : t('content.page.missingHint')} action={!settled(me) && <SignInLink />} /></Card></Page>
  return (
    <Await of={query}>{(p) => {
      const edit = me?.role === 'operator' && <PageLink to={p.id ? `/settings/pages/${p.id}` : `/settings/pages/new?address=${p.slug}`} className={buttonClass()}><Pencil className="size-4" />{t(p.id ? 'content.page.edit' : 'content.support.write')}</PageLink>
      if (p.contact) return <Page narrow title={t('content.support.title')} intro={p.contact.name} actions={edit}><Contacts c={p.contact} staff={me?.role === 'operator'} /></Page>
      const body = inLanguage({ en: p.bodyEn, zh: p.bodyZh }, i18n.language)
      return (
        <Page narrow title={titleOf(p, i18n.language)} intro={body.lang && t('content.page.otherLanguage')} actions={edit}>
          <article lang={body.lang} className="rounded-xl border bg-surface px-5 py-5 sm:px-8 sm:py-6"><Markdown text={body.text} at={p.slug} files={p.files} /></article>
        </Page>
      )
    }}</Await>
  )
}

function Contacts({ c, staff }: { c: Contact; staff: boolean }) {
  const { t } = useTranslation()
  const web = 'text-brand hover:underline'
  const groups = [['support', c.supportEmail, c.supportPhone, c.supportHours], ['billing', c.billingEmail, c.billingPhone, c.billingHours]] as const
  const some = groups.filter(([, email, phone]) => email || phone)
  if (some.length === 0) return <Card><Empty title={t('content.support.empty')} hint={staff ? t('content.support.emptyStaff') : undefined} action={staff && <PageLink to="/settings?section=exchange">{t('platform.settings.title')}</PageLink>} /></Card>
  return (
    <>
      {some.map(([kind, email, phone, hours]) => (
        <Card key={kind} title={t(`content.support.${kind}`)}>
          <dl className="grid gap-x-8 gap-y-4 px-5 py-4 sm:grid-cols-3">
            {email && <Fact label={t('content.support.email')}><a href={`mailto:${email}`} className={web}>{email}</a></Fact>}
            {phone && <Fact label={t('content.support.phone')}><a href={`tel:${phone.replace(/[^+\d]/g, '')}`} className={web}>{phone}</a></Fact>}
            {hours && <Fact label={t('content.support.hours')}>{hours}</Fact>}
          </dl>
        </Card>
      ))}
      {/^https?:\/\//.test(c.website) && <p>{t('content.support.website')} <a href={c.website} target="_blank" rel="noreferrer noopener" className={web}>{c.website}</a></p>}
    </>
  )
}
const Fact = ({ label, children }: { label: string; children: ReactNode }) => <div className="min-w-0"><dt className="text-[13px] text-muted">{label}</dt><dd className="wrap-anywhere">{children}</dd></div>
