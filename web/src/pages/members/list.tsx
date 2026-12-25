import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Download, Image, List as ListIcon, Plus } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { LogoGallery } from '@/pages/content/gallery'
import { useOptions } from '@/pages/members/data'
import { useUrlState } from '@/pages/members/nav'
import { Await, Badge, Card, Standing } from '@/pages/members/parts'
import { query } from '@/pages/members/text'
import { type MemberRow, type MemberTag, type Page as List, kinds, statuses } from '@/pages/members/types'
import { Button, buttonClass } from '@/ui/button'
import { Filter, FilterBar, filtered, unfiltered } from '@/ui/filters'
import { PageLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, Table } from '@/ui/table'

export type MembersSearch = ListState & { kind?: string; status?: string; tag?: string; state?: string; reseller?: string; facility?: number; infrastructure?: number; vlan?: number; uses?: string; /** The members as a wall of their logos, on a light or a dark ground. */ view?: 'logos'; bg?: 'dark' }

export function MembersPage() {
  const { t } = useTranslation()
  const { speed, day } = useFormat()
  const [state, setState] = useUrlState<MembersSearch>()
  const logos = state.view === 'logos'
  const list = useQuery({ queryKey: ['members', 'list', state], queryFn: ({ signal }) => api<List<MemberRow>>(`/members${query(state)}`, { signal }), placeholderData: keepPreviousData, enabled: !logos })
  const tags = useQuery({ queryKey: ['member-tags', 'all'], queryFn: ({ signal }) => api<List<MemberTag>>('/member-tags?size=200', { signal }) }).data?.items ?? []
  const options = useOptions()
  const resellers = options?.resellers ?? []
  const choices = (list?: { id: number; label: string }[]) => (list ?? []).map((o) => ({ value: o.id, label: o.label }))
  const narrowed = filtered(state)
  // The filters stay when the same members are shown the other way.
  const other = <PageLink to={`/members${query({ ...state, page: undefined, sort: undefined, bg: undefined, view: logos ? undefined : 'logos' })}`} className={buttonClass()}>{logos ? <ListIcon className="size-4" /> : <Image className="size-4" />}{t(logos ? 'content.gallery.list' : 'content.gallery.title')}</PageLink>
  const add = <PageLink to="/members/new" className={buttonClass('primary')}><Plus className="size-4" />{t('members.add')}</PageLink>
  const columns: Column<MemberRow>[] = [
    { key: 'name', label: t('members.field.name'), sortable: true, className: 'min-w-44', cell: (m) => m.name },
    { key: 'asn', label: t('members.field.asn'), sortable: true, cell: (m) => m.asn && <span className="font-mono text-[13px]">AS{m.asn}</span> },
    { key: 'kind', label: t('members.field.kind'), sortable: true, className: 'whitespace-nowrap', cell: (m) => <>{t(`members.kind.${m.kind}`)}{m.isReseller && <span className="block text-[13px] text-muted">{t('members.reseller')}</span>}{m.resellerName && <span className="block text-[13px] text-muted">{t('members.via', { name: m.resellerName })}</span>}</> },
    { key: 'status', label: t('members.field.status'), sortable: true, cell: (m) => <Standing m={m} /> },
    { key: 'ports', label: t('members.ports'), sortable: true, cell: (m) => (m.ports ? <span className="whitespace-nowrap"><PageLink to={`/ports?member=${m.id}`} aria-label={t('members.portsOf', { count: m.ports, name: m.name })}>{m.ports}</PageLink>{m.capacityMbps > 0 && <span className="text-muted"> ({speed(m.capacityMbps)})</span>}</span> : <span className="text-muted">0</span>) },
    { key: 'facilities', label: t('members.facilities'), cell: (m) => m.facilities.join(', ') },
    { key: 'rs', label: t('members.routeServers'), cell: (m) => (m.rsClient ? t('members.yes') : <span className="text-muted">{t('members.no')}</span>) },
    ...(tags.length === 0 ? [] : [{ key: 'tags', label: t('members.tags'), cell: (m) => m.tags.length > 0 && <span className="flex flex-wrap gap-1">{m.tags.map((x) => <Badge key={x.id}>{x.label}</Badge>)}</span> } satisfies Column<MemberRow>]),
    { key: 'joinedOn', label: t('members.field.joinedOn'), sortable: true, className: 'whitespace-nowrap', cell: (m) => day(m.joinedOn) },
  ]
  return (
    <Page title={t('members.title')} intro={t('members.intro')} actions={<>{other}<a className={buttonClass()} href={`/api/members.csv${query({ ...state, page: undefined, view: undefined, bg: undefined })}`} download><Download className="size-4" />{t('members.export')}</a>{add}</>}>
      <FilterBar state={state} onState={setState} search={t('members.search')} keep={['view', 'bg']}>
        <Filter name="state" label={t('members.membership')} all={t('members.state.present')} options={['leaving', 'upcoming', 'left', 'all'].map((v) => ({ value: v, label: t(`members.state.${v}`) }))} />
        <Filter name="kind" label={t('members.field.kind')} options={[{ value: 'external', label: t('members.external') }, ...kinds.map((v) => ({ value: v, label: t(`members.kind.${v}`) }))]} />
        <Filter name="status" label={t('members.field.status')} options={statuses.map((v) => ({ value: v, label: t(`members.status.${v}`) }))} />
        {/* The page of figures leads here with these two. By themselves they would only fill the row. */}
        {state.infrastructure && <Filter name="infrastructure" label={t('members.at.infrastructure')} options={choices(options?.infrastructures)} />}
        <Filter name="facility" label={t('members.at.facility')} options={choices(options?.facilities)} />
        <Filter name="vlan" label="VLAN" options={choices(options?.vlans)} />
        {(state.vlan || state.uses) && <Filter name="uses" label={t('members.at.uses')} options={['rs', 'no_rs', 'ipv6', 'no_ipv6'].map((v) => ({ value: v, label: t(`members.uses.${v}`) }))} />}
        {(tags.length > 0 || state.tag) && <Filter name="tag" label={t('members.tag')} options={tags.map((x) => ({ value: x.slug, label: x.label }))} />}
        {(resellers.length > 0 || state.reseller) && <Filter name="reseller" label={t('members.reseller')}
          options={[...['direct', 'resold', 'resellers'].map((v) => ({ value: v, label: t(`members.resale.${v}`) })), ...resellers.map((r) => ({ value: String(r.id), label: t('members.via', { name: r.label }) }))]} />}
      </FilterBar>
      {logos ? <LogoGallery state={state} onState={setState} /> : <Card className="overflow-hidden">
        <Await of={list}>{(page) => page.total > 0
          ? <Table label={t('members.title')} columns={columns} rows={page.items} total={page.total} state={state} onState={setState} rowHref={(m) => `/members/${m.id}`} keep={['asn', 'status', 'ports']} busy={list.isPlaceholderData} />
          : narrowed ? <Empty title={t('list.noMatch')} hint={state.q && !state.state ? t('members.noMatchPresent') : t('list.noMatchHint')} action={state.q && !state.state ? <Button onClick={() => setState({ ...state, state: 'all' })}>{t('members.searchAll')}</Button> : <Button onClick={() => setState(unfiltered(state))}>{t('list.clear')}</Button>} />
          : <Empty title={t('members.empty')} hint={t('members.emptyHint')} action={add} />}
        </Await>
      </Card>}
    </Page>
  )
}
