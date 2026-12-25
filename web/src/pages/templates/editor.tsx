import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Navigate, useSearch } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { Area, Check, DangerButton, DeleteError, Loaded, Select, useGo, useParam, useTexts } from '@/pages/routing/kit'
import { useRouterOptions } from '@/pages/routing/router-form'
import { Button } from '@/ui/button'
import { Chooser, type Item } from '@/ui/chooser'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { Form } from '@/ui/form'
import { say, sayDone } from '@/ui/messages'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Kind, type Overview, type Preview, type Template, listOf, perMember, places, problemOf, tabOf, useFieldWords, useNameOf } from './data'
import { Fields, Language, PreviewPanel, ProblemNotice } from './preview'

export function NewTemplatePage() {
  const { kind, target = kind === 'lines' ? 'bird-foot' : '', language = 'en' } = useSearch({ strict: false } as never) as { kind: Kind; target?: string; language?: string }
  const start = useQuery({ queryKey: ['templates', 'start', kind, target, language], queryFn: ({ signal }) => api<Template>(`/templates/start?${new URLSearchParams({ kind, target, language: kind === 'mail' ? language : '' })}`, { signal }), staleTime: 0, refetchOnWindowFocus: false })
  const title = useTitleOf()
  return (
    <Page {...title(start.data ?? { id: 0, kind, target, name: '', language })}>
      <Loaded query={start}>{(x) => (x.id > 0 ? <Navigate to={'/settings/templates/$id' as '/'} params={{ id: String(x.id) } as never} replace /> : <Editor key={`${kind} ${target} ${language}`} value={null} start={x} />)}</Loaded>
    </Page>
  )
}

export function TemplatePage() {
  const id = Number(useParam('id'))
  const one = useQuery({ queryKey: ['templates', 'one', id], queryFn: ({ signal }) => api<Template>(`/templates/${id}`, { signal }), staleTime: 0, refetchOnWindowFocus: false })
  const title = useTitleOf()
  const { t } = useTranslation()
  return (
    <Page {...(one.data ? title(one.data) : { title: t('templates.title'), back: { to: '/settings/templates', label: t('templates.title') } })}>
      <Loaded query={one}>{(x) => <Opened key={x.id} value={x}>{(value) => <Editor value={value} start={value} />}</Opened>}</Loaded>
    </Page>
  )
}

function useTitleOf() {
  const { t } = useTranslation()
  const nameOf = useNameOf()
  return (x: Pick<Template, 'id' | 'kind' | 'target' | 'name' | 'language'>) => ({
    title: x.kind === 'mail' ? nameOf(x) : x.id ? x.name : x.kind === 'lines' ? t('templates.lines.add') : t('templates.add'),
    intro: x.kind === 'output' ? `${t(`templates.output.${x.target}`)} · ${t(`templates.outputAbout.${x.target}`)}` : undefined,
    back: { to: listOf(x.kind), label: t('templates.title') },
  })
}

/** What somebody has typed, once they pause. */
function usePaused<T>(value: T, ms: number): T {
  const [late, setLate] = useState(value)
  const now = JSON.stringify(value)
  useEffect(() => { const timer = setTimeout(() => setLate(JSON.parse(now) as T), ms); return () => clearTimeout(timer) }, [now, ms])
  return late
}

function Editor({ value, start }: { value: Template | null; start: Template }) {
  const { t } = useTranslation()
  const go = useGo()
  const client = useQueryClient()
  const words = useFieldWords()
  const texts = useTexts()
  const nameOf = useNameOf()
  const [v, setV] = useState(start)
  const [shown, setShown] = useState('')
  const area = useRef<HTMLTextAreaElement>(null)
  const { kind } = start
  const { id: _, version: __, ...body } = v
  const save = useRecordSave<Template, Template & { untried: number }>({
    record: value, of: ({ id: _, version: __, ...rest }) => rest, onTheirs: setV, name: nameOf,
    send: (sent) => (value ? api<Template & { untried: number }>(`/templates/${value.id}`, { method: 'PUT', body: sent }) : api<Template & { untried: number }>('/templates', { body: sent })),
    onSuccess: ({ untried, ...r }) => {
      if (untried > 0) say(t('templates.untried', { count: untried }))
      void client.invalidateQueries({ queryKey: ['templates'] })
      void client.invalidateQueries({ queryKey: ['routing'] })
      if (value) { setV(r); save.settle(r) } else go(`/settings/templates/${r.id}`)
    },
    label: (k) => ({ body: t(kind === 'lines' ? 'templates.lines.body' : kind === 'mail' ? 'templates.text' : 'templates.body'), routerId: t('templates.lines.routers'), routerKind: t('templates.lines.routers') })[k],
  })
  const remove = useMutation({
    mutationFn: () => api(`/templates/${value!.id}`, { method: 'DELETE' }),
    onSuccess: () => { save.form.reset(); sayDone(nameOf(value!), 'deleted'); void client.invalidateQueries({ queryKey: ['templates'] }); void client.invalidateQueries({ queryKey: ['routing'] }); go('/settings/templates', { tab: tabOf(kind) }) },
  })
  const asked = usePaused({ ...body, id: value?.id ?? 0, version: 0, with: shown }, 700)
  const preview = useQuery({ queryKey: ['templates', 'preview', asked], queryFn: ({ signal }) => api<Preview>('/templates/preview', { body: asked, signal }), placeholderData: keepPreviousData, refetchOnWindowFocus: false, retry: false, gcTime: 0 })
  const set = (more: Partial<Template>) => { save.reset(); setV((old) => ({ ...old, ...more })) }
  const err = (field: string) => words(save.error, field)
  const problem = problemOf(save.error)
  const insert = (text: string) => {
    const el = area.current
    if (!el) return
    el.focus()
    el.setRangeText(text, el.selectionStart, el.selectionEnd, 'end')
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }
  return (
    <div className="grid gap-5 xl:grid-cols-[minmax(0,1fr)_22rem]">
      <div className="min-w-0 space-y-5">
        <Form form={save.form} error={save.error} className="space-y-5 rounded-xl border bg-surface p-5" onSubmit={() => save.mutate(body)}>
          {save.notice}
          {problem ? <ProblemNotice problem={problem} /> : save.error && <Notice tone="bad">{texts.error(save.error)}</Notice>}
          {!value && kind !== 'lines' && <p className="text-muted">{t('templates.startsWith')}</p>}
          {kind === 'output' && <OutputFields value={v} was={value?.name ?? ''} set={set} error={err} />}
          {kind === 'lines' && <LineFields value={v} set={set} error={err} />}
          {kind === 'mail' && <Field label={t('templates.subject')} name="subject" required value={v.subject} error={err('subject')} onChange={(e) => set({ subject: e.target.value })} />}
          <Area ref={area} mono name="body" required rows={kind === 'lines' ? 10 : 20} spellCheck={kind === 'mail'} wrap={kind === 'mail' ? 'soft' : 'off'} label={t(kind === 'lines' ? 'templates.lines.body' : kind === 'mail' ? 'templates.text' : 'templates.body')}
            hint={kind === 'lines' && places[v.target] ? t('templates.lines.bodyHint', { field: '{{.Router.Handle}}' }) : undefined} error={problem ? t('templates.saveError') : err('body')} value={v.body} onChange={(e) => set({ body: e.target.value })} />
          <div className="flex flex-wrap items-center justify-between gap-3">
            {value ? <DangerButton label={t(`templates.back.${kind === 'output' ? 'delete' : kind}`)} confirm={t('templates.confirm')} busy={remove.isPending} onConfirm={() => remove.mutate()} /> : <span />}
            <Button type="submit" kind="primary" disabled={save.isPending}>{t(save.isPending ? 'templates.trying' : 'action.save')}</Button>
          </div>
          {value && <p className="text-[13px] text-muted">{t(`templates.deleteHint.${kind}`)}</p>}
          {remove.isError && (problemOf(remove.error) ? <><Notice tone="bad">{t('templates.needed')}</Notice><ProblemNotice problem={problemOf(remove.error)!} /></> : <DeleteError error={remove.error} />)}
        </Form>
        <PreviewPanel kind={kind} target={v.target} blank={!v.body.trim()} query={preview} onCase={setShown} />
      </div>
      <div className="min-w-0 space-y-5">
        {preview.data && <><Fields fields={preview.data.fields} onInsert={insert} /><Language functions={preview.data.functions} /></>}
      </div>
    </div>
  )
}

type Part = { value: Template; set: (more: Partial<Template>) => void; error: (field: string) => string | undefined }
function OutputFields({ value: v, was, set, error }: Part & { was: string }) {
  const { t } = useTranslation()
  const list = useQuery({ queryKey: ['templates', 'list'], queryFn: ({ signal }) => api<Overview>('/templates', { signal }) })
  const address = list.data?.outputs.find((o) => o.name === v.target)?.address
  return (
    <div className="space-y-2">
      <Field label={t('templates.name')} name="name" required mono autoCapitalize="none" spellCheck={false} className="max-w-sm" value={v.name} hint={was && v.name !== was ? t('templates.nameChange') : t('templates.nameHint')} error={error('name')} onChange={(e) => set({ name: e.target.value })} />
      {address && <p className="text-[13px] text-muted">{t('templates.address')}{t('ports.colon')} <code className="font-mono break-all">{address.replace('{template}', v.name || '…')}</code></p>}
    </div>
  )
}

function LineFields({ value: v, set, error }: Part) {
  const { t } = useTranslation()
  const options = useRouterOptions()
  const list = useQuery({ queryKey: ['templates', 'list'], queryFn: ({ signal }) => api<Overview>('/templates', { signal }) })
  const kinds = places[v.target] ?? []
  const routers: Item<string>[] = [
    ...kinds.map((k) => ({ value: k, label: t(`templates.lines.kindOf.${k}`), group: t('templates.lines.kinds') })),
    ...(options.data?.routers ?? []).filter((r) => kinds.includes(r.kind)).map((r) => ({ value: `#${r.id}`, label: r.handle, group: t('templates.lines.single') })),
  ]
  const member = perMember(v.target)
  return (
    <div className="space-y-5">
      <div className="grid gap-5 sm:grid-cols-2">
        <Field label={t('templates.lines.name')} name="name" required value={v.name} hint={t('templates.lines.nameHint')} error={error('name')} onChange={(e) => set({ name: e.target.value })} />
        <Select label={t('templates.lines.place')} name="target" value={v.target} error={error('target')} options={(list.data?.places ?? [v.target]).map((p) => ({ value: p, label: t(`templates.place.${p}`) }))} hint={t(`templates.placeAbout.${v.target}`)}
          onChange={(e) => { const to = places[e.target.value] ?? []; set({ target: e.target.value, ...(perMember(e.target.value) ? {} : { asn: null }), ...(v.routerKind && !to.includes(v.routerKind) ? { routerKind: '' } : {}), ...(v.routerId && !to.includes(options.data?.routers.find((r) => r.id === v.routerId)?.kind ?? '') ? { routerId: null } : {}) }) }} />
        {kinds.length > 0 && <Chooser label={t('templates.lines.routers')} blank={t('templates.lines.all')} items={routers} value={v.routerId ? `#${v.routerId}` : v.routerKind || null} error={error('routerId') ?? error('routerKind')}
          onChange={(x) => set(x?.startsWith('#') ? { routerId: Number(x.slice(1)), routerKind: '', vlanId: null, family: null } : { routerId: null, routerKind: x ?? '' })} />}
        {member && <Field label={t('templates.lines.asn')} name="asn" inputMode="numeric" value={v.asn ?? ''} hint={t('templates.lines.asnHint')} error={error('asn')} onChange={(e) => { const n = Number(e.target.value.replace(/\D/g, '')); set({ asn: n || null }) }} />}
        {kinds.length > 0 && !v.routerId && (
          <>
            <Chooser label={t('templates.lines.vlan')} name="vlanId" blank={t('templates.lines.allVlans')} items={(options.data?.vlans ?? []).map((x) => ({ value: x.id, label: x.name, detail: x.infrastructure }))} value={v.vlanId} error={error('vlanId')} onChange={(vlanId) => set({ vlanId })} />
            <Select label={t('templates.lines.family')} name="family" value={v.family ?? ''} error={error('family')} options={[{ value: '', label: t('templates.lines.bothFamilies') }, { value: 4, label: 'IPv4' }, { value: 6, label: 'IPv6' }]} onChange={(e) => set({ family: Number(e.target.value) || null })} />
          </>
        )}
      </div>
      <Check label={t('templates.lines.enabled')} name="enabled" hint={t('templates.lines.enabledHint')} checked={v.enabled} onChange={(e) => set({ enabled: e.target.checked })} />
    </div>
  )
}
