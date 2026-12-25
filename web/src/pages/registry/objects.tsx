import { useQuery } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { ObjectForm } from '@/pages/registry/form'
import { type Row, Standing } from '@/pages/registry/kit'
import { Loaded, useGo } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { PageLink } from '@/ui/link'
import { Empty } from '@/ui/notice'
import { Page } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, Table } from '@/ui/table'
import { Time } from '@/ui/time'

export function RegistryObjectsPage() {
  const { t } = useTranslation()
  const go = useGo()
  const [adding, setAdding] = useState(false)
  useNew(() => setAdding(true))
  const list = useQuery({ queryKey: ['registry', 'objects'], queryFn: ({ signal }) => api<{ items: Row[]; total: number; ripe: boolean }>('/registry-objects', { signal }) })
  const columns: Column<Row>[] = [
    { key: 'name', label: t('registry.object'), className: 'min-w-48', cell: (o) => <span className="font-mono text-[13px] [overflow-wrap:anywhere]">{o.name}</span> },
    { key: 'state', label: t('registry.standing'), cell: (o) => <Standing object={o} /> },
    { key: 'members', label: t('registry.field.members'), cell: (o) => (o.members === 'none' ? t('registry.members.none') : <>{t(`registry.members.${o.members}`)} <span className="text-muted">({o.entries})</span></>) },
    { key: 'channel', label: t('registry.field.channel'), cell: (o) => (o.channel === 'mail' ? o.source : t(`registry.channel.${o.channel}`)) },
    { key: 'automatic', label: t('registry.goesOut'), cell: (o) => t(o.automatic ? 'registry.byItself' : 'registry.byHand') },
    { key: 'accepted', label: t('registry.accepted'), cell: (o) => <Time at={o.acceptedAt} never={t('routing.never')} /> },
  ]
  const add = <Button kind="primary" onClick={() => setAdding(true)}><Plus className="size-4" />{t('registry.add')}</Button>
  return (
    <Page title={t('registry.title')} intro={<>{t('registry.intro')} <PageLink to="/settings?section=registry">{t('registry.access')}</PageLink></>} actions={add}>
      <section className="overflow-hidden rounded-xl border bg-surface">
        <Loaded query={list}>{(d) => (d.total === 0
          ? <Empty title={t('registry.empty')} hint={t('registry.emptyHint')} action={add} />
          : <Table label={t('registry.title')} columns={columns} rows={d.items} rowHref={(o) => `/settings/registry-objects/${o.id}`} keep={['state', 'members']} />)}</Loaded>
      </section>
      <Drawer open={adding} onClose={() => setAdding(false)} title={t('registry.add')}>
        {adding && <ObjectForm value={null} ripe={list.data?.ripe ?? false} onDone={(o) => { setAdding(false); if (o) go(`/settings/registry-objects/${o.id}`) }} />}
      </Drawer>
    </Page>
  )
}
