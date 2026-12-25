import { useQuery } from '@tanstack/react-query'
import { Cable, DoorOpen, Files, Link2Off, ListFilter, Mail, Plug, Tags, Users } from 'lucide-react'
import { type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { Icon } from '@/app/page'
import { api } from '@/lib/api'
import { HeadLogo } from '@/pages/content/logo'
import { memberQuery, useKeepMember, useMemberId, useOptions } from '@/pages/members/data'
import { TabLink, useCurrentTab } from '@/pages/members/nav'
import { Await, Badge, Check, Standing } from '@/pages/members/parts'
import { useMemberErrors } from '@/pages/members/text'
import type { Member, MemberTag, Page as List } from '@/pages/members/types'
import { WelcomeMail } from '@/pages/post/welcome'
import { Button, buttonClass } from '@/ui/button'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Cancel, Form } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

/** Tabs of the member page. Each one is a page of its own, so links to it work. */
const tabs = ['overview', 'company', 'contacts', 'traffic', 'peering', 'notes', 'activity'] as const

/** What else belongs to a member stands in lists of its own. They open for this member only. */
const lists = (m: Member): { to: string; label: string; icon: Icon; count?: number }[] => [
  { to: `/ports?member=${m.id}`, label: 'ports.title', icon: Plug, count: m.ports },
  { to: `/network/cross-connects?member=${m.id}`, label: 'patch.ports.title', icon: Cable },
  { to: `/people?member=${m.id}`, label: 'people.title', icon: Users },
  ...(m.kind === 'associate' ? [] : [{ to: `/route-servers/rules?member=${m.id}`, label: 'routing.rules.title', icon: ListFilter }]),
  { to: `/documents?member=${m.id}`, label: 'platform.documents.title', icon: Files },
]

/** Heading and tabs around everything about one member. */
export function MemberFrame({ children }: { children: (m: Member) => ReactNode }) {
  const member = useQuery(memberQuery(useMemberId()))
  return <Await of={member}>{(m) => <Frame m={m}>{children(m)}</Frame>}</Await>
}

function Frame({ m, children }: { m: Member; children: ReactNode }) {
  const { t } = useTranslation()
  const [tagging, setTagging] = useState(false)
  const [welcoming, setWelcoming] = useState(false)
  const row = useCurrentTab<HTMLElement>(null)
  const signIn = useOptions()?.peeringdbSignIn && (m.kind === 'full' || m.kind === 'probono')
  const count = { overview: 0, company: 0, contacts: m.contacts, traffic: 0, peering: 0, notes: m.notes, activity: 0 }
  return (
    <Page title={<span className="flex flex-wrap items-center gap-x-3 gap-y-1"><HeadLogo member={m.id} />{m.name}</span>} name={m.name} badge={<Standing m={m} />} back={{ to: '/members', label: t('members.title') }}
      actions={<>
        <Button onClick={() => setTagging(true)}><Tags className="size-4" />{t('members.tags')}</Button>
        {m.kind !== 'internal' && m.state !== 'left' && <Button onClick={() => setWelcoming(true)}><Mail className="size-4" />{t('post.welcome.title')}</Button>}
        <PageLink to={`/members/${m.id}/offboarding`} className={buttonClass()}><DoorOpen className="size-4" />{t('members.offboard.title')}</PageLink>
        {m.kind !== 'associate' && m.state !== 'left' && <PageLink to={`/ports/new?member=${m.id}`} className={buttonClass('primary')}><Plug className="size-4" />{t('ports.add')}</PageLink>}
      </>}
      intro={<span className="flex flex-wrap items-center gap-2">
        {m.asn && <span className="font-mono text-[13px] text-ink">AS{m.asn}</span>}
        <Badge>{t(`members.kind.${m.kind}`)}</Badge>
        {m.isReseller && <Badge>{t('members.reseller')}</Badge>}
        {m.resellerId && <RecordLink kind="member" id={m.resellerId}>{t('members.via', { name: m.resellerName })}</RecordLink>}
        {signIn && !m.allowPeeringdbLogin && <Badge icon={Link2Off}>{t('members.noPeeringdbLogin')}</Badge>}
        {m.tags.map((x) => <Badge key={x.id}>{x.label}</Badge>)}
      </span>}>
      <nav aria-label={t('members.lists')} className="flex flex-wrap gap-2">
        {lists(m).map(({ to, label, icon: Icon, count }) => <PageLink key={to} to={to} className={buttonClass('plain', 'text-brand')}><Icon className="size-4" />{t(label)}{count !== undefined && <span className="font-normal text-muted">{count}</span>}</PageLink>)}
      </nav>
      <nav ref={row} aria-label={t('members.tabs')} className="flex gap-1 overflow-x-auto border-b">
        {tabs.map((key) => (
          <TabLink key={key} to={`/members/${m.id}${key === 'overview' ? '' : `/${key}`}`}>
            {t(`members.tab.${key}`)}{count[key] > 0 && <span className="ml-1.5 text-[13px] text-muted">{count[key]}</span>}
            {key === 'notes' && m.unreadNotes > 0 && <span className="ml-1.5 rounded-md bg-brand px-1.5 text-[13px] font-medium text-brand-ink">{t('members.note.unread', { count: m.unreadNotes })}</span>}
          </TabLink>
        ))}
      </nav>
      {children}
      <Drawer open={tagging} onClose={() => setTagging(false)} title={t('members.tagsOf', { name: m.displayName })}>{tagging && <Opened value={m}>{(m) => <TagForm member={m} onDone={() => setTagging(false)} />}</Opened>}</Drawer>
      <Drawer open={welcoming} onClose={() => setWelcoming(false)} title={t('post.welcome.title')} description={t('post.welcome.hint', { member: m.displayName })}>{welcoming && <WelcomeMail member={m} onDone={() => setWelcoming(false)} />}</Drawer>
    </Page>
  )
}

function TagForm({ member, onDone }: { member: Member; onDone: () => void }) {
  const { t } = useTranslation()
  const { text } = useMemberErrors()
  const keep = useKeepMember()
  const [picked, setPicked] = useState(() => new Set(member.tags.map((x) => x.id)))
  const all = useQuery({ queryKey: ['member-tags', 'all'], queryFn: ({ signal }) => api<List<MemberTag>>('/member-tags?size=200', { signal }) })
  const save = useRecordSave({
    record: member, name: () => t('members.tags'),
    of: (m) => ({ tagIds: m.tags.map((x) => x.id) }),
    send: (body) => api<Member>(`/members/${member.id}/tags`, { method: 'PUT', body }),
    onSuccess: (m) => { keep(m); onDone() },
    label: () => t('members.tags'),
    show: (_, v) => all.data?.items.filter((x) => (v as number[]).includes(x.id)).map((x) => x.label).join(', '),
  })
  const toggle = (id: number) => setPicked((old) => { const next = new Set(old); if (!next.delete(id)) next.add(id); return next })
  return (
    <Form form={save.form} error={save.error} className="flex min-h-0 flex-1 flex-col" onSubmit={() => save.mutate({ tagIds: [...picked] })}>
      <div className="flex-1 space-y-4 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Notice tone="bad">{text(save.error)}</Notice>}
        <Await of={all}>{(page) => page.total === 0
          ? <Empty title={t('members.tagPage.empty')} hint={t('members.tagPage.emptyHint')} action={<PageLink to="/settings/member-tags">{t('members.tagPage.title')}</PageLink>} />
          : <fieldset className="space-y-3"><legend className="sr-only">{t('members.tags')}</legend>{page.items.map((x) => <Check key={x.id} label={x.label} hint={[x.description, x.internal && t('members.tagPage.internal')].filter(Boolean).join(' - ') || undefined} checked={picked.has(x.id)} onChange={() => toggle(x.id)} />)}</fieldset>}
        </Await>
      </div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={onDone} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></footer>
    </Form>
  )
}
