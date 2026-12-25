import { useMutation, useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { CopyButton } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { Cancel, Form, useForm } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Notice } from '@/ui/notice'
import { useUnsaved } from '@/ui/unsaved'
import { fieldsOf, type MailKind, type PortDetail, type StoredFile, useMessages, useRefresh } from './data'
import { CheckBox, Facts, Prose, Select, TextArea, Warning } from './parts'

type Draft = { to: string[]; copy: string[]; subject: string; text: string; attachLetter: boolean; files: number[] }
type Checked = { to: string[]; copy: string[]; subject: string; text: string; attachments: { name: string; type: string; size: number }[] }
type Edited = Omit<Draft, 'to' | 'copy'> & { to: string; copy: string }
const list = (s: string) => s.split(/[,;\n]+/).map((x) => x.trim()).filter(Boolean)

/** Write, check, send. What is sent is exactly what the check showed. Without a mail server the text is there to copy. */
export function MailForm({ port: p, kind, onBack, onSent }: { port: PortDetail; kind: MailKind; onBack: () => void; onSent: (outcome: string) => void }) {
  const { t, i18n } = useTranslation()
  const say = useMessages()
  const { bytes } = useFormat()
  const refresh = useRefresh()
  const form = useForm()
  const [lang, setLang] = useState(i18n.language === 'zh' ? 'zh' : 'en')
  const [edits, setEdits] = useState<Edited | null>(null)
  const [wanted, setWanted] = useState<string | null>(null)
  // Fetched once per opening: a refresh in the background must not replace typing.
  const query = useQuery({ queryKey: ['patch-draft', p.id, kind, lang], queryFn: ({ signal }) => api<{ draft: Draft; shared: StoredFile[]; configured: boolean }>(`/patch/ports/${p.id}/mail/${kind}?lang=${lang}`, { signal }), staleTime: Infinity, gcTime: 0, refetchOnWindowFocus: false })
  const base = query.data?.draft
  const v = edits ?? (base ? { ...base, to: base.to.join(', '), copy: base.copy.join(', ') } : null)
  const path = `/patch/ports/${p.id}/mail/${kind}`
  const body = v && { ...v, to: list(v.to), copy: list(v.copy) }
  const check = useMutation({ mutationFn: () => api<Checked>(`${path}/preview`, { body }) })
  const send = useMutation({ mutationFn: () => api<{ outcome: string }>(path, { body }), onSuccess: (r) => { form.reset(); refresh(); onSent(r.outcome) }, onError: refresh })
  // Also while the check is shown, where no field holds the text.
  useUnsaved(edits !== null, { of: form.changes })
  if (query.isError) return <div className="p-6"><Notice tone="bad"><p>{say.error(query.error)}</p><Button className="mt-3" onClick={() => void query.refetch()}>{t('action.retry')}</Button></Notice></div>
  if (!v) return <p role="status" className="p-6 text-muted">{t('list.loading')}</p>
  const set = (s: Partial<Edited>) => setEdits({ ...v, ...s })
  const errors = fieldsOf(check.error)
  const err = (k: string) => say.field(errors[k])
  const off = !query.data!.configured

  if (check.data && !off) return (
    <>
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        <p className="text-muted">{t('patch.mail.checkHint')}</p>
        {send.isError && <Notice tone="bad">{say.error(send.error)}</Notice>}
        <Facts rows={[[t('patch.mail.to'), check.data.to.join(', ')], [t('patch.mail.copy'), check.data.copy.join(', ')], [t('patch.mail.subject'), check.data.subject], [t('patch.mail.attachments'), check.data.attachments.length ? <ul>{check.data.attachments.map((a, i) => <li key={i}>{a.name} <span className="text-muted">{bytes(a.size)}</span></li>)}</ul> : t('patch.nothing')]]} />
        <Prose>{check.data.text}</Prose>
      </div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Button onClick={() => { check.reset(); send.reset() }}>{t('patch.mail.change')}</Button><Button kind="primary" autoFocus disabled={send.isPending} onClick={() => send.mutate()}>{t(send.isPending ? 'patch.mail.sending' : 'patch.mail.send')}</Button></footer>
    </>
  )
  const change = (to: string) => { if (edits) setWanted(to); else setLang(to) }
  return (
    <Form form={form} error={check.error} className="flex min-h-0 flex-1 flex-col" onSubmit={() => { if (!off) check.mutate() }}>
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {off && <Notice tone="warn"><p>{t('patch.mail.off')}</p><p><PageLink to="/settings/mail">{t('patch.mail.offSetUp')}</PageLink></p></Notice>}
        {check.isError && <Notice tone="bad">{say.error(check.error)}</Notice>}
        <div data-instant><Select label={t('patch.mail.language')} value={wanted ?? lang} onChange={(e) => change(e.target.value)} className="sm:w-1/2"><option value="en">English</option><option value="zh">中文</option></Select></div>
        {wanted && wanted !== lang && <Notice tone="warn"><p>{t('patch.mail.replace')}</p><div className="mt-3 flex gap-2"><Button onClick={() => { setLang(wanted); setEdits(null); setWanted(null); form.reset() }}>{t('patch.mail.replaceYes')}</Button><Button kind="quiet" onClick={() => setWanted(null)}>{t('patch.mail.replaceNo')}</Button></div></Notice>}
        <Field label={t('patch.mail.to')} name="to" required value={v.to} onChange={(e) => set({ to: e.target.value })} hint={list(v.to).length === 0 ? t('patch.mail.noAddress', { member: p.member }) : t('patch.mail.toHint')} error={err('to')} />
        <Field label={t('patch.mail.copy')} name="copy" value={v.copy} onChange={(e) => set({ copy: e.target.value })} hint={t('patch.mail.copyHint')} error={err('copy')} />
        <Field label={t('patch.mail.subject')} name="subject" required value={v.subject} onChange={(e) => set({ subject: e.target.value })} error={err('subject')} />
        <TextArea label={t('patch.mail.text')} name="text" required rows={18} value={v.text} onChange={(e) => set({ text: e.target.value })} error={err('text')} />
        {!off && (
          <fieldset data-invalid={errors.files ? true : undefined} className="space-y-3"><legend className="mb-2 font-medium">{t('patch.mail.attachments')}</legend>
            {p.letter && (p.letter.expired ? <Warning>{t('patch.mail.letterExpired')}</Warning> : <CheckBox label={t('patch.letter.title')} checked={v.attachLetter} onChange={(e) => set({ attachLetter: e.target.checked })} />)}
            {query.data!.shared.map((f) => <CheckBox key={f.id} label={f.name} hint={bytes(f.size)} checked={v.files.includes(f.id)} onChange={(e) => set({ files: e.target.checked ? [...v.files, f.id] : v.files.filter((x) => x !== f.id) })} />)}
            <p className="text-[13px] text-muted">{t('patch.mail.onlyShared')}</p>
            {err('files') && <p className="text-[13px] text-bad">{err('files')}</p>}
          </fieldset>
        )}
      </div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={onBack} />{off ? <CopyButton text={v.text} label={t('patch.mail.copyText')} /> : <Button type="submit" kind="primary" disabled={check.isPending}>{t('patch.mail.check')}</Button>}</footer>
    </Form>
  )
}
