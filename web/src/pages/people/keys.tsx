import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CalendarX, Pencil, Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { useSession } from '@/lib/session'
import { Button } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { useForm } from '@/ui/form'
import { sayDone } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { useNew } from '@/ui/start'
import { useUnsaved } from '@/ui/unsaved'
import { AccountFrame, useLocked } from './account'
import { useAccount } from './frame'
import { DrawerForm, DrawerResult } from './add'
import { Block, Choice, Confirm, CopyValue, Failure, Mark, RoleName, Wait, When, useCodes } from './kit'
import type { ApiKey, KeyUse, Page } from './model'

export function KeysPage() {
  const { t } = useTranslation()
  const f = useFormat()
  const locked = useLocked()
  const client = useQueryClient()
  const [open, setOpen] = useState<ApiKey | 'new' | null>(null)
  const list = useQuery({ queryKey: ['account', 'keys'], queryFn: ({ signal }) => api<Page<ApiKey>>('/account/keys', { signal }) })
  const refresh = () => void client.invalidateQueries({ queryKey: ['account', 'keys'] })
  useNew(() => { if (!locked) setOpen('new') })
  const close = () => { setOpen(null); refresh() }
  const add = <Button kind="primary" disabled={locked} onClick={() => setOpen('new')}><Plus className="size-4" />{t('people.keys.add')}</Button>
  return (
    <AccountFrame>
      <Block title={t('people.keys.title')} intro={t('people.keys.intro')} action={list.data?.total ? add : undefined}>
        <Wait query={list}>{(p) => p.total === 0 ? <Empty title={t('people.keys.empty')} hint={t('people.keys.emptyHint')} action={add} /> : (
          <ul className="divide-y divide-line">
            {p.items.map((k) => (
              <li key={k.id} className="flex flex-wrap items-start gap-x-4 gap-y-2 py-3">
                <div className="min-w-56 flex-1 space-y-0.5">
                  <p className="font-medium">{k.description}</p>
                  <p className="font-mono text-[13px] text-muted">{!k.identifier || k.identifier.startsWith('old-') ? t('people.keys.old') : `…_${k.identifier}_…`}</p>
                  <p className="flex flex-wrap gap-x-2 text-[13px]"><span>{k.memberName}</span><RoleName role={k.role} /></p>
                  <p className="text-[13px] text-muted">{k.lastUsedAt ? <>{t('people.keys.used')} <When at={k.lastUsedAt} /></> : t('people.keys.unused')}{k.lastUsedIp && <> · <span className="font-mono">{k.lastUsedIp}</span></>}</p>
                  <p className="text-[13px] text-muted">{k.networks.length ? <>{t('people.keys.from')} <span className="font-mono">{k.networks.join(', ')}</span></> : t('people.keys.anywhere')}</p>
                </div>
                <div className="space-y-1 sm:text-right">
                  {k.expired ? <Mark icon={CalendarX} tone="bad">{t('people.keys.expired', { day: f.day(k.lastDay) })}</Mark> : <p>{t('people.keys.until', { day: f.day(k.lastDay) })}</p>}
                  <p className="flex gap-1">
                    <Button kind="quiet" disabled={locked} onClick={() => setOpen(k)}><Pencil className="size-4" />{t('people.edit')}</Button>
                    <Confirm title={t('people.keys.deleteTitle', { name: k.description })} verb={t('action.delete')} run={() => api<void>(`/account/keys/${k.id}`, { method: 'DELETE' })} onDone={() => { sayDone(k.description, 'deleted'); refresh() }} trigger={<Button kind="quiet" disabled={locked}><Trash2 className="size-4" />{t('action.delete')}</Button>}><p>{t('people.keys.deleteText')}</p></Confirm>
                  </p>
                </div>
              </li>
            ))}
          </ul>
        )}</Wait>
      </Block>
      <Uses />
      <Drawer open={open !== null} onClose={close} title={open === 'new' || !open ? t('people.keys.add') : open.description}>
        {open === 'new' ? <NewKey onDone={close} /> : open && <EditKey value={open} onDone={close} />}
      </Drawer>
    </AccountFrame>
  )
}

const curl = (path: string, key = 'KEY', body = '') => `curl -H "X-IXP-Manager-API-Key: ${key}" ${body && `-d '${body}' `}"${location.origin}${path}"`
/** What a key of the reader opens, with their own numbers. The addresses behind the pages take no keys, and nobody could guess these. */
function Uses() {
  const { t } = useTranslation()
  const me = useSession()!
  const list = useQuery({ queryKey: ['account', 'keys', 'uses'], queryFn: ({ signal }) => api<{ items: KeyUse[] }>('/account/keys/uses', { signal }) })
  return (
    <Block title={t('people.keys.how')} intro={t('people.keys.howText', { member: me.memberName })}>
      <Wait query={list}>{(p) => (
        <ul className="divide-y divide-line">{[...new Set(p.items.map((u) => u.for))].map((what) => {
          const [first, ...more] = p.items.filter((u) => u.for === what)
          return (
            <li key={what} className="space-y-1.5 py-3 first:pt-0 last:pb-0">
              <p>{t(`people.keys.use.${what}`, { about: first!.about })}</p>
              <CopyValue value={curl(first!.path, 'KEY', what === 'addMac' ? '{"mac":"00:11:22:33:44:55"}' : '')} label={t('people.weak.command')} />
              {more.length > 0 && <ul className="text-[13px] text-muted">{more.map((u) => <li key={u.path} className="flex flex-wrap gap-x-2"><span>{u.about}</span><span className="break-all font-mono">{u.path}</span></li>)}</ul>}
            </li>
          )
        })}</ul>
      )}</Wait>
      <p className="text-muted">{t('people.keys.elsewhere')}</p>
    </Block>
  )
}

const networks = (text = '') => text.split(/[\s,;]+/).filter(Boolean)
const day = (add: number) => new Date(Date.now() + add * 86_400_000).toISOString().slice(0, 10)

function NewKey({ onDone }: { onDone: () => void }) {
  const { t } = useTranslation()
  const me = useSession()!
  const account = useAccount()
  const [member, setMember] = useState(String(me.memberId))
  const form = useForm()
  const save = useMutation({ mutationFn: (v: Record<string, string>) => api<{ key: string; item: ApiKey }>('/account/keys', { body: { description: v.description, lastDay: v.lastDay, networks: networks(v.networks), memberId: Number(member) } }), onSuccess: ({ item }) => form.saved(item.description, 'added') })
  const code = useCodes(save.error)
  useUnsaved(!!save.data, { loss: 'once' })
  if (save.data) {
    return <DrawerResult onDone={onDone}><Notice tone="warn"><p className="font-medium">{t('people.keys.once')}</p><p>{t('people.keys.onceText')}</p></Notice><CopyValue value={save.data.key} label={t('people.keys.title')} /><p>{t('people.keys.try')}</p><CopyValue value={curl('/api/v4/test-auth', save.data.key)} label={t('people.weak.command')} /></DrawerResult>
  }
  const members = account.data?.members ?? []
  return (
    <DrawerForm form={form} error={save.error} onCancel={onDone} busy={save.isPending} verb={t('people.keys.create')} onSubmit={(v) => save.mutate(v)}>
      <Failure error={save.error} />
      <Field label={t('people.keys.description')} name="description" required autoFocus autoComplete="off" hint={t('people.keys.descriptionHint')} error={code('description')} />
      {members.length > 1 && <Choice label={t('people.member')} value={member} onChange={setMember} error={code('memberId')} options={members.map((m) => ({ value: String(m.id), label: `${m.name} (${t(`people.role.${m.role}`)})`, hint: t('people.keys.memberHint') }))} />}
      <Field label={t('people.keys.lastDay')} name="lastDay" type="date" required defaultValue={day(90)} min={day(1)} max={day(365)} hint={t('people.keys.lastDayHint')} error={code('lastDay')} />
      <Field label={t('people.keys.networks')} name="networks" mono autoComplete="off" placeholder="192.0.2.0/24, 2001:db8::/32" hint={t('people.keys.networksHint')} error={code('networks')} />
    </DrawerForm>
  )
}

function EditKey({ value, onDone }: { value: ApiKey; onDone: () => void }) {
  const { t } = useTranslation()
  const form = useForm()
  const save = useMutation({ mutationFn: (v: Record<string, string>) => api<ApiKey>(`/account/keys/${value.id}`, { method: 'PUT', body: { description: v.description, networks: networks(v.networks) } }), onSuccess: (k) => { form.saved(k.description); onDone() } })
  const code = useCodes(save.error)
  return (
    <DrawerForm form={form} error={save.error} onCancel={onDone} busy={save.isPending} verb={t('action.save')} onSubmit={(v) => save.mutate(v)}>
      <Failure error={save.error} />
      <Field label={t('people.keys.description')} name="description" defaultValue={value.description} required autoComplete="off" error={code('description')} />
      <Field label={t('people.keys.networks')} name="networks" mono defaultValue={value.networks.join(', ')} autoComplete="off" hint={t('people.keys.networksHint')} error={code('networks')} />
      <p className="text-muted">{t('people.keys.fixed')}</p>
    </DrawerForm>
  )
}
