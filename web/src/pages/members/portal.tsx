import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useSession } from '@/lib/session'
import { useFunctions } from '@/lib/functions'
import { MemberLogoCard } from '@/pages/content/logo'
import { Contacts } from '@/pages/members/contacts'
import { profileQuery, useMemberFields } from '@/pages/members/data'
import { Notes } from '@/pages/members/notes'
import { Await, Card, Standing } from '@/pages/members/parts'
import { type FieldDef, Section } from '@/pages/members/section'
import type { Profile } from '@/pages/members/types'
import { SupportContact } from '@/pages/people/frame'
import { Page } from '@/ui/page'
import { useNew } from '@/ui/start'

export function PortalCompanyPage() {
  const { t } = useTranslation()
  const profile = useQuery(profileQuery)
  return <Page title={t('members.portal.company')} intro={t('members.portal.companyIntro')}><Await of={profile}>{(p) => <Company p={p} />}</Await></Page>
}

function Company({ p }: { p: Profile }) {
  const { t } = useTranslation()
  const me = useSession()
  const client = useQueryClient()
  const defs = useMemberFields()
  const has = useFunctions()
  const editable = me?.role === 'manager' || me?.role === 'operator'
  const common = { record: p, path: '/portal/member', editable, onSaved: (r: Profile) => client.setQueryData(profileQuery.queryKey, r) }
  const fixed = (fields: FieldDef[]) => fields.map((f) => ({ ...f, readOnly: true }))
  const peers = p.kind !== 'associate'
  const askUs = <div className="flex flex-wrap gap-x-3"><span>{t('members.portal.askUs')}</span><SupportContact contact={p.support} /></div>
  return (
    <>
      <div className="flex flex-wrap items-center gap-2"><Standing m={p} />{p.asn && <span className="font-mono text-[13px]">AS{p.asn}</span>}<span>{p.name}</span></div>
      {!editable && <p className="text-muted">{t('members.portal.viewOnly')}</p>}
      {peers && <><Section {...common} title={t('members.section.noc')} fields={defs.noc.map((f) => (f.name === 'nocEmail' ? { ...f, required: true } : f))} /><Section {...common} title={t('members.section.stance')} fields={defs.stance} /></>}
      {has('logos') && <MemberLogoCard member={p.id} name={p.name} />}
      {p.billing ? <Section {...common} title={t('members.section.billingContact')} fields={defs.billingContact} /> : <Card title={t('members.section.billingContact')}><p className="px-5 py-4">{t('members.billedTo', { name: p.billedTo })}</p></Card>}
      {peers && <Section {...common} editable={false} title={t('members.section.limits')} fields={fixed(defs.routing().map((f) => (f.name === 'irrSourceId' ? { ...f, show: () => p.irrSource || <span className="text-muted">{f.blank}</span> } : f)))} note={askUs} />}
      <Section {...common} editable={false} title={t('members.section.registration')} fields={fixed(defs.registration())} note={askUs} />
    </>
  )
}

export function PortalContactsPage() {
  const { t } = useTranslation()
  const me = useSession()!
  const [adding, setAdding] = useState(false)
  useNew(() => setAdding(true))
  return <Contacts staff={false} member={me.memberId} adding={adding} onAdd={setAdding} head={(actions, list) => <Page title={t('members.portal.contacts')} intro={t('members.portal.contactsIntro')} actions={actions}>{list}</Page>} />
}

export function PortalNotesPage() {
  const { t } = useTranslation()
  const profile = useQuery(profileQuery)
  return <Page title={t('members.portal.notes')} intro={t('members.portal.notesIntro')} narrow><Await of={profile}>{(p) => <Notes member={p.id} unread={p.unreadNotes} staff={false} />}</Await></Page>
}
