import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { Ago, Area, DangerButton, Languages, Loaded, fieldsOf, useTexts } from '@/pages/peering/kit'
import { Button } from '@/ui/button'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { Cancel, Form, useForm } from '@/ui/form'
import { Notice } from '@/ui/notice'
import { askFirst } from '@/ui/unsaved'

type Template = { language: string; subject: string; text: string; own: boolean; updatedAt: string; updatedBy: string; version: number }
type Answer = { templates: Template[]; places: string[] }

export function TemplateDrawer({ member, open, onClose }: { member: number; open: boolean; onClose: () => void }) {
  const { t } = useTranslation()
  return <Drawer open={open} onClose={onClose} title={t('peering.template.title')} description={t('peering.template.intro')}>{open && <Templates member={member} onClose={onClose} />}</Drawer>
}

function Templates({ member, onClose }: { member: number; onClose: () => void }) {
  const { i18n } = useTranslation()
  const [language, setLanguage] = useState(i18n.language === 'zh' ? 'zh' : 'en')
  const all = useQuery({ queryKey: ['peering', member, 'templates'], queryFn: ({ signal }) => api<Answer>(`/members/${member}/peering/templates`, { signal }), refetchOnWindowFocus: false, refetchOnReconnect: false, gcTime: 0 })
  return <Loaded query={all}>{(d) => {
    const x = d.templates.find((y) => y.language === language) ?? d.templates[0]!
    return <Editor key={`${language}${x.version}`} member={member} template={x} places={d.places} language={language} onLanguage={setLanguage} onClose={onClose} />
  }}</Loaded>
}

function Editor({ member, template: loaded, places, language, onLanguage, onClose }: { member: number; template: Template; places: string[]; language: string; onLanguage: (l: string) => void; onClose: () => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  const client = useQueryClient()
  const [template, setTemplate] = useState(loaded) // what the text on screen started from
  const [subject, setSubject] = useState(template.subject)
  const [body, setBody] = useState(template.text)
  const form = useForm()
  const letter = useRef<HTMLDivElement>(null)
  const changed = subject !== template.subject || body !== template.text
  const path = `/members/${member}/peering/templates/${language}`
  const keep = (d: Answer) => { client.setQueryData(['peering', member, 'templates'], d); client.removeQueries({ queryKey: ['peering', member, 'draft'] }) }
  const kept = (d: Answer) => { form.saved(t('peering.template.title')); keep(d) }
  const save = useMutation({ mutationFn: () => api<Answer>(path, { method: 'PUT', body: { subject, text: body, version: template.version } }), onSuccess: kept })
  const reset = useMutation({ mutationFn: () => api<Answer>(`${path}?version=${template.version}`, { method: 'DELETE' }), onSuccess: kept })
  const errors = fieldsOf(save.error)
  const insert = (name: string) => {
    const area = letter.current?.querySelector('textarea')
    if (!area) return
    area.focus()
    const at = area.selectionStart, end = area.selectionEnd, put = `{${name}}`
    setBody(body.slice(0, at) + put + body.slice(end))
    requestAnimationFrame(() => area.setSelectionRange(at + put.length, at + put.length))
  }
  const failed = save.error ?? reset.error
  const theirs = failed instanceof ApiError && failed.code === 'conflict' ? (failed.details as { current: Template }).current : undefined
  const settle = (mine: boolean) => {
    setTemplate(theirs!)
    if (!mine) { setSubject(theirs!.subject); setBody(theirs!.text); form.reset() }
    save.reset()
    reset.reset()
  }
  return (
    <Form form={form} error={[save.error, reset.error]} changed={changed} className="flex min-h-0 flex-1 flex-col" onSubmit={() => save.mutate()}>
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {failed && <Notice tone={theirs ? 'warn' : 'bad'}>
          <p>{text.error(failed)}</p>
          {theirs && <><div className="mt-2 max-h-40 overflow-y-auto rounded-md border bg-surface px-3 py-2 whitespace-pre-wrap"><p className="font-medium">{theirs.subject}</p><p>{theirs.text}</p></div>
            <div className="mt-2 flex flex-wrap gap-2"><Button onClick={() => settle(false)}>{t('peering.notes.takeTheirs')}</Button><Button onClick={() => settle(true)}>{t('peering.notes.keepMine')}</Button></div></>}
        </Notice>}
        <Languages value={language} onChange={(l) => askFirst(form.changes, () => onLanguage(l))} />
        <p className="text-[13px] text-muted">{template.own ? <>{t('peering.template.own', { name: template.updatedBy || t('peering.exchangeStaff') })} <Ago at={template.updatedAt} />.</> : t('peering.template.builtIn')}</p>
        <Field label={t('peering.request.subject')} value={subject} maxLength={200} required error={text.field(errors.subject)} onChange={(e) => setSubject(e.target.value)} />
        <div ref={letter}><Area label={t('peering.request.text')} rows={16} value={body} required hint={t('peering.template.hint')} error={text.field(errors.text)} onChange={(e) => setBody(e.target.value)} /></div>
        <div className="space-y-2">
          <p className="font-medium">{t('peering.template.places')}</p>
          <ul className="grid gap-1.5 sm:grid-cols-2">{places.map((p) => (
            <li key={p}><button type="button" onClick={() => insert(p)} className="flex w-full cursor-pointer flex-col rounded-lg border px-3 py-1.5 text-left hover:bg-raised"><span className="font-mono text-[13px]">{`{${p}}`}</span><span className="text-[13px] text-muted">{t(`peering.place.${p}`)}</span></button></li>
          ))}</ul>
        </div>
      </div>
      <footer className="flex flex-wrap items-center gap-2 border-t px-6 py-4">
        {template.own && <DangerButton label={t('peering.template.reset')} confirm={t('peering.template.resetSure')} busy={reset.isPending} onConfirm={() => reset.mutate()} />}
        <span className="ml-auto flex gap-2"><Cancel onClick={onClose}>{t('action.close')}</Cancel><Button type="submit" kind="primary" disabled={save.isPending || !changed}>{t('action.save')}</Button></span>
      </footer>
    </Form>
  )
}
