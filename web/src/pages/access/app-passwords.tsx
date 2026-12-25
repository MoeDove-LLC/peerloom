import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CalendarX, History, Pencil, Plus, Router, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { Check } from '@/pages/members/parts'
import { AccountFrame, useLocked } from '@/pages/people/account'
import { DrawerForm, DrawerResult } from '@/pages/people/add'
import { Block, Confirm, CopyValue, Failure, Mark, Wait, When, useCodes } from '@/pages/people/kit'
import { Button } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { useForm } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { sayDone } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { useNew } from '@/ui/start'
import { Table } from '@/ui/table'
import { Time } from '@/ui/time'
import { useUnsaved } from '@/ui/unsaved'

type AppPassword = {
  id: number; description: string; kind: string; /** The lists for network devices carry its hash. */ devices: boolean; lastDay: string; expired: boolean; createdAt: string; lastUsedAt: string | null; lastUsedFrom: string | null
}
type Reply = { items: AppPassword[]; total: number; /** Too many wrong ones under this name. */ blockedUntil: string }
type Use = { id: number; at: string; from: string; service: string }
type Open = { what: 'new' } | { what: 'edit' | 'uses'; item: AppPassword }

/** Passwords for systems that check them themselves, such as a RADIUS server. */
export function AppPasswordsPage() {
  const { t } = useTranslation()
  const f = useFormat()
  const locked = useLocked()
  const client = useQueryClient()
  const [open, setOpen] = useState<Open | null>(null)
  const list = useQuery({ queryKey: ['account', 'app-passwords'], queryFn: ({ signal }) => api<Reply>('/account/app-passwords', { signal }) })
  const refresh = () => void client.invalidateQueries({ queryKey: ['account', 'app-passwords'] })
  useNew(() => { if (!locked) setOpen({ what: 'new' }) })
  const close = () => { setOpen(null); refresh() }
  const add = <Button kind="primary" disabled={locked} onClick={() => setOpen({ what: 'new' })}><Plus className="size-4" />{t('access.apps.add')}</Button>
  const marked = list.data?.items.find((p) => p.devices && !p.expired)
  return (
    <AccountFrame>
      <Block title={t('access.apps.title')} intro={t('access.apps.intro')} action={list.data?.total ? add : undefined}>
        <Wait query={list}>{(p) => <>
          {p.blockedUntil && <Notice tone="warn">{t('access.apps.paused', { time: f.clock(p.blockedUntil) })}</Notice>}
          {p.total === 0 ? <Empty title={t('access.apps.empty')} hint={t('access.apps.emptyHint')} action={add} /> : (
            <ul className="divide-y divide-line">
              {p.items.map((k) => (
                <li key={k.id} className="flex flex-wrap items-start gap-x-4 gap-y-2 py-3">
                  <div className="min-w-56 flex-1 space-y-0.5">
                    <p className="font-medium [overflow-wrap:anywhere]">{k.description}</p>
                    {k.devices && <p><Mark icon={Router} tone={k.expired ? 'plain' : 'good'}>{t('access.apps.devices')}</Mark></p>}
                    <p className="text-[13px] text-muted">{k.lastUsedAt ? <>{t('people.keys.used')} <When at={k.lastUsedAt} /></> : t('people.keys.unused')}{k.lastUsedFrom && <> · <span className="break-all font-mono">{k.lastUsedFrom}</span></>}</p>
                    <p className="text-[13px] text-muted">{t('access.apps.created')} <When at={k.createdAt} /></p>
                  </div>
                  <div className="space-y-1 sm:text-right">
                    {k.expired ? <Mark icon={CalendarX} tone="bad">{t('people.keys.expired', { day: f.day(k.lastDay) })}</Mark> : <p>{t('people.keys.until', { day: f.day(k.lastDay) })}</p>}
                    <p className="flex flex-wrap gap-1 sm:justify-end">
                      <Button kind="quiet" onClick={() => setOpen({ what: 'uses', item: k })}><History className="size-4" />{t('access.apps.uses')}</Button>
                      <Button kind="quiet" disabled={locked} onClick={() => setOpen({ what: 'edit', item: k })}><Pencil className="size-4" />{t('people.edit')}</Button>
                      <Confirm title={t('access.apps.deleteTitle', { name: k.description })} verb={t('action.delete')} run={() => api<void>(`/account/app-passwords/${k.id}`, { method: 'DELETE' })} onDone={() => { sayDone(k.description, 'deleted'); refresh() }}
                        trigger={<Button kind="quiet" disabled={locked}><Trash2 className="size-4" />{t('action.delete')}</Button>}><p>{t('access.apps.deleteText')}</p>{k.devices && !k.expired && <p>{t('access.apps.deleteDevices')}</p>}</Confirm>
                    </p>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </>}</Wait>
      </Block>
      <Block title={t('access.apps.devicesTitle')} intro={t('access.apps.devicesText')}>
        {list.data && !marked && <Notice>{t('access.apps.noDevices')}</Notice>}
        <p>{t('access.apps.connect')}</p>
        <CopyValue value={curl('/app-passwords/check', '--data-urlencode "username=NAME" --data-urlencode "password=PASSWORD"')} label={t('access.apps.checkCommand')} />
        <p>{t('access.apps.connectList')}</p>
        <CopyValue value={curl('/user/formatted/3?group=admin&bcrypt=2a', '--fail')} label={t('access.apps.listCommand')} />
        <p className="text-muted">{t('access.apps.key')} <PageLink to="/account/api-keys">{t('people.keys.title')}</PageLink></p>
      </Block>
      <Drawer open={open !== null} onClose={close} title={!open || open.what === 'new' ? t('access.apps.add') : open.item.description} description={open?.what === 'uses' ? t('access.apps.usesText') : undefined}>
        {open?.what === 'new' && <NewPassword marked={marked} onDone={close} />}
        {open?.what === 'edit' && <EditPassword value={open.item} marked={marked} onDone={close} />}
        {open?.what === 'uses' && <Uses id={open.item.id} />}
      </Drawer>
    </AccountFrame>
  )
}

const curl = (path: string, more: string) => `curl -H "X-IXP-Manager-API-Key: KEY" ${more} "${location.origin}/admin/api/v4${path}"`
const day = (add: number) => new Date(Date.now() + add * 86_400_000).toISOString().slice(0, 10)

function NewPassword({ marked, onDone }: { marked?: AppPassword; onDone: () => void }) {
  const { t } = useTranslation()
  const form = useForm()
  const save = useMutation({ mutationFn: (v: Record<string, string>) => api<{ password: string; item: AppPassword }>('/account/app-passwords', { body: { description: v.description, lastDay: v.lastDay, devices: v.devices === 'on' } }), onSuccess: ({ item }) => form.saved(item.description, 'added') })
  const code = useCodes(save.error)
  useUnsaved(!!save.data, { loss: 'once' })
  if (save.data) {
    return <DrawerResult onDone={onDone}><Notice tone="warn"><p className="font-medium">{t('access.apps.once')}</p><p>{t('access.apps.onceText')}</p></Notice><CopyValue value={save.data.password} label={t('access.apps.password')} /></DrawerResult>
  }
  return (
    <DrawerForm form={form} error={save.error} onCancel={onDone} busy={save.isPending} verb={t('access.apps.create')} onSubmit={(v) => save.mutate(v)}>
      <Failure error={save.error} />
      <Field label={t('people.keys.description')} name="description" required autoFocus autoComplete="off" hint={t('access.apps.descriptionHint')} error={code('description')} />
      <Field label={t('people.keys.lastDay')} name="lastDay" type="date" required defaultValue={day(365)} min={day(1)} max={day(365)} hint={t('access.apps.lastDayHint')} error={code('lastDay')} />
      <Devices marked={marked} on={!marked} />
    </DrawerForm>
  )
}

/** The mark for network devices, and what it does to the password that has it now. */
function Devices({ marked, on, disabled, error }: { marked?: AppPassword; on: boolean; disabled?: string; error?: string }) {
  const { t } = useTranslation()
  return <>
    <Check name="devices" label={t('access.apps.devices')} defaultChecked={on} disabled={!!disabled} hint={disabled ?? (marked ? t('access.apps.devicesMove', { name: marked.description }) : t('access.apps.devicesHint'))} />
    {error && <p className="text-[13px] text-bad">{error}</p>}
  </>
}

function EditPassword({ value, marked, onDone }: { value: AppPassword; marked?: AppPassword; onDone: () => void }) {
  const { t } = useTranslation()
  const form = useForm()
  // A box that cannot be ticked is not sent, so what is marked stays marked.
  const fixed = value.expired ? t('access.apps.devicesExpired') : value.kind !== 'bcrypt' ? t('access.apps.devicesKind') : undefined
  const save = useMutation({ mutationFn: (v: Record<string, string>) => api<AppPassword>(`/account/app-passwords/${value.id}`, { method: 'PUT', body: { description: v.description, devices: fixed ? value.devices : v.devices === 'on' } }), onSuccess: (p) => { form.saved(p.description); onDone() } })
  const code = useCodes(save.error)
  return (
    <DrawerForm form={form} error={save.error} onCancel={onDone} busy={save.isPending} verb={t('action.save')} onSubmit={(v) => save.mutate(v)}>
      <Failure error={save.error} />
      <Field label={t('people.keys.description')} name="description" defaultValue={value.description} required autoComplete="off" error={code('description')} />
      <Devices marked={marked?.id === value.id ? undefined : marked} on={value.devices} disabled={fixed} error={code('devices')} />
      <p className="text-muted">{t('access.apps.fixed')}</p>
    </DrawerForm>
  )
}

function Uses({ id }: { id: number }) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const uses = useQuery({ queryKey: ['account', 'app-passwords', id, page], queryFn: ({ signal }) => api<{ items: Use[]; total: number }>(`/account/app-passwords/${id}/uses?page=${page}`, { signal }), placeholderData: keepPreviousData })
  return (
    <div className="flex-1 overflow-y-auto px-2 py-3">
      <Wait query={uses}>{(p) => p.total === 0 ? <Empty title={t('access.apps.noUses')} hint={t('access.apps.noUsesHint')} /> : (
        <Table label={t('access.apps.uses')} rows={p.items} total={p.total} state={{ page }} onState={(s) => setPage(s.page ?? 1)} keep={['from', 'service']} busy={uses.isPlaceholderData} columns={[
          { key: 'at', label: t('access.apps.usedAt'), cell: (u) => <Time at={u.at} exact /> },
          { key: 'from', label: t('access.apps.usedFrom'), cell: (u) => u.from && <span className="break-all font-mono text-[13px]">{u.from}</span> },
          { key: 'service', label: t('access.apps.usedBy'), cell: (u) => u.service },
        ]} />
      )}</Wait>
    </div>
  )
}
