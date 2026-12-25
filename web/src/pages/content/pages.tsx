import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, Plus } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { type PageRole, titleOf, useProblems } from '@/pages/content/data'
import { Await, Card } from '@/pages/members/parts'
import { useUrlState } from '@/pages/members/nav'
import { query } from '@/pages/members/text'
import { Button, buttonClass } from '@/ui/button'
import { FilterBar, filtered, unfiltered } from '@/ui/filters'
import { PageLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, type ListState, PAGE_SIZE, Table } from '@/ui/table'
import { Time } from '@/ui/time'

type Row = { id: number; slug: string; titleEn: string; titleZh: string; hasEn: boolean; hasZh: boolean; minRole: PageRole; inMenu: boolean; updatedAt: string }

export function OwnPagesPage() {
  const { t, i18n } = useTranslation()
  const problems = useProblems()
  const client = useQueryClient()
  const [state, setState] = useUrlState<ListState>()
  const list = useQuery({ queryKey: ['own-pages', 'list', state], queryFn: ({ signal }) => api<{ items: Row[]; total: number; contact: boolean }>(`/own-pages${query(state)}`, { signal }), placeholderData: keepPreviousData })
  const move = useMutation({
    mutationFn: ({ id, up }: { id: number; up: boolean }) => api<void>(`/own-pages/${id}/move`, { body: { up } }),
    onSuccess: () => { void client.invalidateQueries({ queryKey: ['own-pages'] }); void client.invalidateQueries({ queryKey: ['pages'] }) },
  })
  // Neighbours are only those of the menu while nothing is left out or sorted.
  const ordered = !state.q && !state.sort
  const last = (state.page ?? 1) * PAGE_SIZE >= (list.data?.total ?? 0)
  const add = <PageLink to="/settings/pages/new" className={buttonClass('primary')}><Plus className="size-4" />{t('content.page.add')}</PageLink>
  const columns: Column<Row>[] = [
    { key: 'title', label: t('content.page.title'), cell: (p) => titleOf(p, i18n.language) },
    { key: 'slug', label: t('content.page.address'), sortable: true, cell: (p) => <PageLink to={`/pages/${p.slug}`} className="font-mono text-[13px] text-brand hover:underline">/pages/{p.slug}</PageLink> },
    { key: 'minRole', label: t('platform.documents.access'), cell: (p) => t(`platform.documents.role.${p.minRole}`) },
    { key: 'languages', label: t('content.page.languages'), cell: (p) => [p.hasEn && 'English', p.hasZh && '中文'].filter(Boolean).join(', ') },
    { key: 'inMenu', label: t('content.page.menu'), cell: (p) => (p.inMenu ? t('members.yes') : <span className="text-muted">{t('members.no')}</span>) },
    { key: 'updated', label: t('content.page.changed'), sortable: true, className: 'whitespace-nowrap', cell: (p) => <Time at={p.updatedAt} /> },
    ...(ordered && (list.data?.total ?? 0) > 1 ? [{
      key: 'order', label: t('content.page.order'), cell: (p) => {
        const i = list.data!.items.indexOf(p)
        const step = (up: boolean) => <Button kind="quiet" className="size-8 px-0" aria-label={t(up ? 'content.page.up' : 'content.page.down', { name: titleOf(p, i18n.language) })} disabled={move.isPending || (up ? i === 0 && (state.page ?? 1) === 1 : last && i === list.data!.items.length - 1)} onClick={() => move.mutate({ id: p.id, up })}>{up ? <ArrowUp className="size-4" /> : <ArrowDown className="size-4" />}</Button>
        return <span className="-my-1 flex">{step(true)}{step(false)}</span>
      },
    } satisfies Column<Row>] : []),
  ]
  return (
    <Page title={t('content.page.list')} intro={t('content.page.intro')} actions={add}>
      {list.data?.contact && <p className="text-muted">{t('content.support.builtIn')} <PageLink to="/pages/support">/pages/support</PageLink></p>}
      {move.isError && <Notice tone="bad">{problems.text(move.error)}</Notice>}
      <FilterBar state={state} onState={setState} search={t('content.page.search')} />
      <Card className="overflow-hidden">
        <Await of={list}>{(page) => (page.total > 0
          ? <Table label={t('content.page.list')} columns={columns} rows={page.items} total={page.total} state={state} onState={setState} rowHref={(p) => `/settings/pages/${p.id}`} keep={['slug', 'minRole', 'order']} busy={list.isPlaceholderData} />
          : filtered(state) ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState(unfiltered(state))}>{t('list.clear')}</Button>} />
          : <Empty title={t('content.page.empty')} hint={t('content.page.emptyHint')} action={add} />)}
        </Await>
      </Card>
    </Page>
  )
}
