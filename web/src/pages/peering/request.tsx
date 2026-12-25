import { useMutation, useQuery } from '@tanstack/react-query'
import { Send } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { type Partner, useKeepPartner } from '@/pages/peering/data'
import { Ago, Area, CopyButton, Languages, Loaded, fieldsOf, useFormat, useTexts } from '@/pages/peering/kit'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { Cancel, Form, useForm } from '@/ui/form'
import { Notice } from '@/ui/notice'
import { askFirst, useUnsaved } from '@/ui/unsaved'

type Draft = { to: string; from: { name: string; replyTo: string; copies: string[] }; language: string; ownTemplate: boolean; subject: string; text: string; refusal: string; nextAt: string; lastRequest: string }
type Outgoing = { to: string; replyTo: string; copies: string[]; subject: string; text: string }
type Props = { member: number; partner: Partner; onBack: () => void; onSent: () => void }

/** A question comes up when the last request is younger than this. */
const month = 30 * 86_400_000

export function Compose(props: Props) {
  const { i18n } = useTranslation()
  const [language, setLanguage] = useState(i18n.language === 'zh' ? 'zh' : 'en')
  const draft = useQuery({ queryKey: ['peering', props.member, 'draft', props.partner.id, language], queryFn: ({ signal }) => api<Draft>(`/members/${props.member}/peering/partners/${props.partner.id}/request?lang=${language}`, { signal }), refetchOnWindowFocus: false, gcTime: 0 })
  return <Loaded query={draft}>{(d) => <Letter key={d.language} {...props} draft={d} onLanguage={setLanguage} />}</Loaded>
}

function Letter({ member, partner, draft, onLanguage, onBack, onSent }: Props & { draft: Draft; onLanguage: (l: string) => void }) {
  const { t } = useTranslation()
  const f = useFormat()
  const words = useTexts()
  const keep = useKeepPartner(member)
  const [subject, setSubject] = useState(draft.subject)
  const [text, setText] = useState(draft.text)
  const [copies, setCopies] = useState<string[]>([])
  const [ready, setReady] = useState<Outgoing | null>(null)
  const form = useForm()
  // Also while the check is shown, where no field holds the text.
  useUnsaved(subject !== draft.subject || text !== draft.text, { of: form.changes })
  const path = `/members/${member}/peering/partners/${partner.id}/request`
  const body = { language: draft.language, subject, text, copies }
  const preview = useMutation({ mutationFn: () => api<Outgoing>(`${path}/preview`, { body }), onSuccess: setReady })
  const send = useMutation({ mutationFn: (again: boolean) => api<Partner>(path, { body: { ...body, again } }), onSuccess: (p) => { form.reset(); keep(p); onSent() } })
  const fields = fieldsOf(preview.error ?? send.error)
  const asked = send.error instanceof ApiError && send.error.code === 'request_recent'
  const recent = asked ? ((send.error as ApiError).details as { at: string }).at : Date.now() - new Date(draft.lastRequest || 0).getTime() < month ? draft.lastRequest : ''
  const until = send.error instanceof ApiError ? (send.error.details as { until?: string } | undefined)?.until : undefined
  const off = draft.refusal === 'mail_off'
  const warning = recent && <Notice tone="warn">{t('peering.request.recent')} <Ago at={recent} />. {t('peering.request.recentHint')}</Notice>
  if (ready) {
    const rows = [['peering.request.to', ready.to], ['peering.request.replyTo', ready.replyTo], ['peering.request.copies', ready.copies.join(', ')], ['peering.request.subject', ready.subject]] as const
    return (
      <div className="flex min-h-0 flex-1 flex-col">
        <div className="flex-1 space-y-4 overflow-y-auto px-6 py-5">
          {/* The heading takes the focus and not the button: a second Enter must not send. */}
          <h3 ref={(e) => e?.focus()} tabIndex={-1} className="font-semibold outline-none">{t('peering.request.previewTitle')}</h3>
          {send.isError && !asked && <Notice tone="bad">{words.error(send.error)}{until && ` ${t('peering.request.until', { at: f.moment(until) })}`}</Notice>}
          {warning}
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">{rows.filter(([, v]) => v).map(([k, v]) => <div key={k} className="contents"><dt className="text-muted">{t(k)}</dt><dd className="min-w-0 break-words">{v}</dd></div>)}</dl>
          <p className="rounded-lg border px-4 py-3 break-words whitespace-pre-wrap">{ready.text}</p>
        </div>
        <footer className="flex flex-wrap justify-end gap-2 border-t px-6 py-4"><Button onClick={() => { setReady(null); send.reset() }}>{t('peering.request.edit')}</Button><Button kind="primary" disabled={send.isPending} onClick={() => send.mutate(!!recent)}><Send className="size-4" />{send.isPending ? t('peering.request.sending') : recent ? t('peering.request.sendAgain') : t('peering.request.send')}</Button></footer>
      </div>
    )
  }
  return (
    <Form form={form} error={preview.error ?? send.error} className="flex min-h-0 flex-1 flex-col" onSubmit={() => { if (off) return; send.reset(); preview.mutate() }}>
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {off && <Notice tone="warn"><p>{t('peering.refusal.mail_off')}</p><p>{t('peering.request.copied')}</p></Notice>}
        {preview.isError && <Notice tone="bad">{words.error(preview.error)}</Notice>}
        {warning}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <Languages value={draft.language} onChange={(l) => askFirst(form.changes, () => onLanguage(l))} />
          <span className="text-[13px] text-muted">{draft.ownTemplate ? t('peering.request.fromOwn') : t('peering.request.fromBuiltIn')}</span>
        </div>
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1"><dt className="text-muted">{t('peering.request.to')}</dt><dd className="break-all">{off ? <a className="text-brand hover:underline" href={`mailto:${draft.to}?subject=${encodeURIComponent(subject)}`}>{draft.to}</a> : draft.to}</dd>{!off && <><dt className="text-muted">{t('peering.request.replyTo')}</dt><dd className="break-all">{draft.from.replyTo || t('peering.request.noReplyTo')}</dd></>}</dl>
        <Field label={t('peering.request.subject')} value={subject} maxLength={200} required error={words.field(fields.subject)} onChange={(e) => setSubject(e.target.value)} />
        <Area label={t('peering.request.text')} rows={18} value={text} required hint={off ? undefined : t('peering.request.textHint')} error={words.field(fields.text)} onChange={(e) => setText(e.target.value)} />
        {!off && draft.from.copies.length > 0 && (
          <fieldset className="space-y-1.5"><legend className="mb-1.5 font-medium">{t('peering.request.copies')}</legend>{draft.from.copies.map((a) => (
            <label key={a} className="flex cursor-pointer items-center gap-2.5"><input type="checkbox" className="size-4 accent-brand" checked={copies.includes(a)} onChange={(e) => setCopies(e.target.checked ? [...copies, a] : copies.filter((x) => x !== a))} /><span className="break-all">{a}</span></label>
          ))}{fields.copies && <p className="text-[13px] text-bad">{words.field(fields.copies)}</p>}</fieldset>
        )}
      </div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={onBack}>{t('peering.request.back')}</Cancel>{off ? <CopyButton text={text} label={t('peering.request.copyText')} /> : <Button type="submit" kind="primary" disabled={preview.isPending}>{t('peering.request.preview')}</Button>}</footer>
    </Form>
  )
}
