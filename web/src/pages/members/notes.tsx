import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { EyeOff, Pin, Plus, Users } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { MemberFrame } from '@/pages/members/frame'
import { Await, Badge, Card, Check, DeleteButton, TextArea } from '@/pages/members/parts'
import { useMemberErrors } from '@/pages/members/text'
import type { Note, Page } from '@/pages/members/types'
import { WatchMember, WatchNote } from '@/pages/post/notices'
import { Button } from '@/ui/button'
import { Radios } from '@/ui/choice'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { Cancel, Form } from '@/ui/form'
import { Empty, Notice } from '@/ui/notice'
import { Time } from '@/ui/time'

export const MemberNotesPage = () => <MemberFrame>{(m) => <Notes member={m.id} unread={m.unreadNotes} staff />}</MemberFrame>

export function Notes({ member, unread, staff }: { member: number; unread: number; staff: boolean }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [editing, setEditing] = useState<Note | 'new' | null>(null)
  const list = useQuery({ queryKey: ['member-notes', member], queryFn: ({ signal }) => api<Page<Note>>(`/members/${member}/notes`, { signal }) })
  const { mutate: markRead } = useMutation({
    mutationFn: () => api<void>(`/members/${member}/notes/read`, { method: 'POST' }),
    // The list keeps its "new" marks until it is loaded again.
    onSuccess: () => { void client.invalidateQueries({ queryKey: ['members'] }); void client.invalidateQueries({ queryKey: ['home'] }) },
  })
  const loaded = list.isSuccess
  useEffect(() => { if (loaded && unread > 0) markRead() }, [loaded, unread, markRead])
  const add = staff && <Button kind="primary" onClick={() => setEditing('new')}><Plus className="size-4" />{t('members.note.add')}</Button>
  return (
    <div className="space-y-4">
      {add && <div className="flex flex-wrap items-center justify-end gap-2"><WatchMember member={member} />{add}</div>}
      <Await of={list}>{(page) => page.total === 0
        ? <Card><Empty title={t(staff ? 'members.note.empty' : 'members.note.none')} hint={staff ? t('members.note.emptyHint') : t('members.note.emptyMember')} action={staff && <Button kind="primary" onClick={() => setEditing('new')}><Plus className="size-4" />{t('members.note.add')}</Button>} /></Card>
        : <ul className="space-y-3">{page.items.map((n) => (
          <li key={n.id}><article className="rounded-xl border bg-surface px-5 py-4">
            <header className="flex flex-wrap items-center gap-2">
              <h2 className="mr-auto min-w-0 break-words font-semibold">{n.title}</h2>
              {n.unread && <span className="rounded-md bg-brand px-1.5 text-[13px] font-medium text-brand-ink">{t('members.note.new')}</span>}
              {n.pinned && <Badge icon={Pin}>{t('members.note.pinned')}</Badge>}
              {staff && (n.internal ? <Badge icon={EyeOff}>{t('members.note.internal')}</Badge> : <Badge icon={Users} tone="warn">{t('members.note.shared')}</Badge>)}
              {staff && <WatchNote member={member} id={n.id} title={n.title} />}
              {staff && <Button kind="quiet" onClick={() => setEditing(n)} aria-label={t('members.editSection', { section: n.title })}>{t('members.edit')}</Button>}
            </header>
            <p className="mt-2 whitespace-pre-wrap break-words">{n.body}</p>
            <p className="mt-3 text-[13px] text-muted">{n.author && `${n.author} · `}<Time at={n.updatedAt} exact />{n.updatedAt !== n.createdAt && ` (${t('members.note.edited')})`}</p>
          </article></li>
        ))}</ul>}
      </Await>
      <Drawer open={editing !== null} onClose={() => setEditing(null)} title={editing === 'new' || !editing ? t('members.note.add') : t('members.note.change')}>
        {editing && <Opened value={editing === 'new' ? null : editing}>{(value) => <NoteForm member={member} value={value} onDone={() => setEditing(null)} />}</Opened>}
      </Drawer>
    </div>
  )
}

function NoteForm({ member, value, onDone }: { member: number; value: Note | null; onDone: () => void }) {
  const { t } = useTranslation()
  const { text, field } = useMemberErrors()
  const client = useQueryClient()
  const [internal, setInternal] = useState(value?.internal ?? true)
  const done = () => { void client.invalidateQueries({ queryKey: ['member-notes'] }); void client.invalidateQueries({ queryKey: ['members'] }); onDone() }
  const save = useRecordSave({
    record: value, name: (n) => n.title,
    send: (body) => api<Note>(value ? `/member-notes/${value.id}` : `/members/${member}/notes`, { method: value ? 'PUT' : 'POST', body }),
    onSuccess: done,
    label: (name) => (name === 'internal' ? t('members.note.audience') : undefined),
    show: (name, v) => (name === 'internal' ? t(v ? 'members.note.internal' : 'members.note.shared') : undefined),
  })
  const remove = useMutation({ mutationFn: () => api<void>(`/member-notes/${value!.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(value!.title, 'deleted'); done() } })
  const errors = save.error instanceof ApiError ? save.error.fields : {}
  return (
    <Form form={save.form} error={[save.error, remove.error]} onSubmit={({ title, body, pinned }) => save.mutate({ title, body, pinned: pinned === 'on', internal })} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {(save.error ?? remove.error) && <Notice tone="bad">{text(save.error ?? remove.error)}</Notice>}
        <Field name="title" required autoFocus={!value} label={t('members.note.title')} defaultValue={value?.title ?? ''} error={field(errors.title)} />
        <TextArea name="body" required rows={10} label={t('members.note.body')} defaultValue={value?.body ?? ''} error={field(errors.body)} />
        <Radios label={t('members.note.audience')} name="audience" value={internal ? 'internal' : 'shared'} onChange={(v) => setInternal(v === 'internal')} options={['internal', 'shared'].map((v) => ({ value: v, label: t(`members.note.${v}`), hint: t(`members.note.${v}Hint`) }))} />
        <Check name="pinned" label={t('members.note.pin')} hint={t('members.note.pinHint')} defaultChecked={value?.pinned} />
      </div>
      <footer className="flex items-center gap-2 border-t px-6 py-4">
        {value && <DeleteButton busy={remove.isPending} onDelete={() => remove.mutate()} />}
        <span className="ml-auto flex gap-2"><Cancel onClick={onDone} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
      </footer>
    </Form>
  )
}
