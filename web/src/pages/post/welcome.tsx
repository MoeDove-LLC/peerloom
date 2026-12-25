import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useErrorText } from '@/lib/errors'
import { useFormat } from '@/lib/format'
import { Select, TextArea } from '@/pages/members/parts'
import { Raw } from '@/pages/platform/parts'
import { CopyButton } from '@/pages/routing/kit'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { Cancel, Form, useForm } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Notice } from '@/ui/notice'
import { useUnsaved } from '@/ui/unsaved'
import { usePostFieldText } from './kit'

type Draft = { to: string[]; cc: string[]; copy: string[]; subject: string; text: string }
type Edited = Record<keyof Draft, string>
type Reply = { draft: Draft; language: 'en' | 'zh'; configured: boolean; sentAt: string; sentBy: string; ownFailed: boolean }
type Result = { outcome: 'sent' | 'queued' | 'partly' | 'failed'; refused: string[]; error: string }
const list = (s: string) => s.split(/[,;\n]+/).map((x) => x.trim()).filter(Boolean)

/** Write, check, send. What is sent is exactly what the check showed. Without a mail server the text is there to copy. */
export function WelcomeMail({ member, onDone }: { member: { id: number }; onDone: () => void }) {
  const { t } = useTranslation()
  const say = useErrorText()
  const sayField = usePostFieldText()
  const { time } = useFormat()
  const client = useQueryClient()
  const [lang, setLang] = useState('') // empty: the language the member's people use
  const [edits, setEdits] = useState<Edited | null>(null)
  const [wanted, setWanted] = useState<string | null>(null)
  const path = `/members/${member.id}/welcome-mail`
  // Fetched once per opening: a refresh in the background must not replace typing.
  const query = useQuery({ queryKey: ['welcome-mail', member.id, lang], queryFn: ({ signal }) => api<Reply>(`${path}${lang && `?lang=${lang}`}`, { signal }), staleTime: Infinity, gcTime: 0, refetchOnWindowFocus: false, retry: false })
  const base = query.data?.draft
  const v: Edited | null = edits ?? (base ? { ...base, to: base.to.join(', '), cc: base.cc.join(', '), copy: base.copy.join(', ') } : null)
  const body = v && { ...v, to: list(v.to), cc: list(v.cc), copy: list(v.copy) }
  const check = useMutation({ mutationFn: () => api<Draft>(`${path}/preview`, { body }) })
  const form = useForm()
  const send = useMutation({ mutationFn: () => api<Result>(path, { body }), onSuccess: () => form.reset(), onSettled: () => void client.invalidateQueries({ queryKey: ['mail-queue'] }) })
  // What was changed stays while it is checked, although its form is gone then.
  useUnsaved(edits !== null && !send.data)

  if (send.data) {
    const r = send.data
    return (
      <>
        <div className="flex-1 space-y-4 overflow-y-auto px-6 py-5">
          <Notice tone={r.outcome === 'failed' ? 'bad' : r.outcome === 'partly' ? 'warn' : 'info'}>
            <p>{t(`post.welcome.outcome.${r.outcome}`)}</p>
            {r.refused.length > 0 && <p>{t('post.welcome.refused', { to: r.refused.join(', ') })}</p>}
          </Notice>
          <Raw text={r.error} />
          {r.outcome !== 'sent' && <p><PageLink to="/settings/mail-queue">{t('post.welcome.openQueue')}</PageLink></p>}
        </div>
        <footer className="flex justify-end gap-2 border-t px-6 py-4"><Button kind="primary" autoFocus onClick={onDone}>{t('post.welcome.done')}</Button></footer>
      </>
    )
  }
  if (query.isError && !v) {
    const off = query.error instanceof ApiError && query.error.code === 'welcome_off'
    return <div className="p-6"><Notice tone={off ? 'info' : 'bad'}><p>{say(query.error)}</p>{off ? <p className="mt-1"><PageLink to="/settings?section=notify">{t('post.welcome.openSettings')}</PageLink></p> : <Button className="mt-3" onClick={() => void query.refetch()}>{t('action.retry')}</Button>}</Notice></div>
  }
  if (!v || !query.data) return <p role="status" className="p-6 text-muted">{t('list.loading')}</p>
  const reply = query.data
  const set = (s: Partial<Edited>) => setEdits({ ...v, ...s })
  const errors = check.error instanceof ApiError ? check.error.fields : {}
  const err = (k: keyof Draft) => sayField(errors[k])

  if (check.data) {
    const c = check.data
    const rows = [['to', c.to.join(', ')], ['cc', c.cc.join(', ')], ['copy', c.copy.join(', ')], ['subject', c.subject]] as const
    return (
      <>
        <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
          <p className="text-muted">{t('post.welcome.checkHint')}</p>
          {send.isError && <Notice tone="bad">{say(send.error)}</Notice>}
          <dl className="grid gap-x-4 gap-y-2 sm:grid-cols-[7rem_1fr]">{rows.filter(([, x]) => x).map(([k, x]) => <div key={k} className="contents"><dt className="text-muted">{t(`post.welcome.${k}`)}</dt><dd className="min-w-0 break-words max-sm:mb-1">{x}</dd></div>)}</dl>
          <div className="whitespace-pre-wrap break-words rounded-lg border bg-raised px-4 py-3">{c.text}</div>
        </div>
        <footer className="flex justify-end gap-2 border-t px-6 py-4"><Button onClick={() => { check.reset(); send.reset() }}>{t('post.welcome.change')}</Button><Button kind="primary" autoFocus disabled={send.isPending} onClick={() => send.mutate()}>{t(send.isPending ? 'post.welcome.sending' : 'post.welcome.send')}</Button></footer>
      </>
    )
  }
  const now = lang || reply.language
  const off = !reply.configured
  const change = (to: string) => { if (edits) setWanted(to); else setLang(to) }
  return (
    <Form form={form} error={check.error} className="flex min-h-0 flex-1 flex-col" onSubmit={() => { if (!off) check.mutate() }}>
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {check.isError && <Notice tone="bad">{say(check.error)}</Notice>}
        {off && <Notice tone="warn"><p>{t('patch.mail.off')}</p><p><PageLink to="/settings/mail">{t('patch.mail.offSetUp')}</PageLink></p></Notice>}
        {reply.ownFailed && <Notice tone="warn"><p>{t('templates.welcome.failed')}</p><p><PageLink to={`/settings/templates/new?kind=mail&target=welcome&language=${now}`}>{t('templates.welcome.look')}</PageLink></p></Notice>}
        {reply.sentAt && <Notice>{t(reply.sentBy ? 'post.welcome.lastBy' : 'post.welcome.last', { when: time(reply.sentAt), name: reply.sentBy })}</Notice>}
        <Select label={t('post.welcome.language')} value={wanted ?? now} onChange={(e) => change(e.target.value)} className="sm:w-1/2" options={[{ value: 'en', label: 'English' }, { value: 'zh', label: '中文' }]} />
        {wanted && wanted !== now && <Notice tone="warn"><p>{t('post.welcome.replace')}</p><div className="mt-3 flex gap-2"><Button onClick={() => { setLang(wanted); setEdits(null); setWanted(null) }}>{t('post.welcome.replaceYes')}</Button><Button kind="quiet" onClick={() => setWanted(null)}>{t('post.welcome.replaceNo')}</Button></div></Notice>}
        <Field label={t('post.welcome.to')} required value={v.to} onChange={(e) => set({ to: e.target.value })} hint={t(list(v.to).length === 0 ? 'post.welcome.noTo' : 'post.welcome.toHint')} error={err('to')} />
        <Field label={t('post.welcome.cc')} value={v.cc} onChange={(e) => set({ cc: e.target.value })} hint={t('post.welcome.ccHint')} error={err('cc')} />
        <Field label={t('post.welcome.copy')} value={v.copy} onChange={(e) => set({ copy: e.target.value })} hint={t('post.welcome.copyHint')} error={err('copy')} />
        <Field label={t('post.welcome.subject')} required value={v.subject} onChange={(e) => set({ subject: e.target.value })} error={err('subject')} />
        <TextArea label={t('post.welcome.text')} required rows={18} value={v.text} onChange={(e) => set({ text: e.target.value })} error={err('text')} />
        <p className="text-[13px]"><PageLink to={`/settings/templates/new?kind=mail&target=welcome&language=${now}`}>{t('templates.welcome.own')}</PageLink></p>
      </div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={onDone} />{off ? <CopyButton text={v.text} label={t('patch.mail.copyText')} /> : <Button type="submit" kind="primary" disabled={check.isPending}>{t('post.welcome.check')}</Button>}</footer>
    </Form>
  )
}
