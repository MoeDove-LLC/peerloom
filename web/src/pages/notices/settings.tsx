import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, CircleCheck, CirclePause, Plus, TriangleAlert } from 'lucide-react'
import { type ReactNode, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useErrorText, useFieldText } from '@/lib/errors'
import { type Block, parse, plain } from '@/lib/markdown'
import { inLanguage, pageRoles } from '@/pages/content/data'
import { MarkdownHelp } from '@/pages/content/markdown'
import { Await, Badge, Card, Check, DeleteButton, Select } from '@/pages/members/parts'
import type { EditedLink, Notice as Text } from '@/pages/notices/data'
import { inOneLine } from '@/pages/notices/line'
import { NoticeBody } from '@/pages/notices/show'
import { Button } from '@/ui/button'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { Cancel, Form } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { useNew } from '@/ui/start'
import { type Column, Table } from '@/ui/table'
import { Time } from '@/ui/time'

const labelOf = (l: EditedLink, language: string) => inLanguage({ en: l.labelEn, zh: l.labelZh }, language).text
const written = (n: Text) => n.textEn + n.textZh !== ''
/** What a place makes of a text. */
const madeFor = (place: Text['place'], text: string) => (place === 'footer' ? inOneLine(text) : text)
/** A text without its looks, for one line of the list. */
const wordsOf = (list: Block[]): string => list.map((b) => (b.t === 'code' ? b.text : b.t === 'list' ? b.items.map(wordsOf).join(' · ') : b.t === 'table' ? [b.head, ...b.rows].map((r) => r.map(plain).join(' ')).join(' · ') : plain(b.of))).join(' ')
/** Where operators can give members the page that a notice stands on. */
const opens: Partial<Record<Text['place'], string>> = { rules: '/settings/routing', macs: '/ports/settings' }
function useProblems(error: unknown) {
  const { i18n, t } = useTranslation()
  const text = useErrorText()
  const field = useFieldText()
  const fields = error instanceof ApiError ? error.fields : {}
  return { text, field: (name: string) => (fields[name] && i18n.exists(`notices.field.${fields[name]}`) ? t(`notices.field.${fields[name]}`) : field(fields[name])) }
}

/** The texts of the exchange on pages, and its links in the menu. */
export function NoticesPage() {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const { text } = useProblems(null)
  const [editing, setEditing] = useState<Text | null>(null)
  const [link, setLink] = useState<EditedLink | 'new' | null>(null)
  useNew(() => setLink('new'))
  const all = useQuery({ queryKey: ['notices', 'all'], queryFn: ({ signal }) => api<{ notices: Text[]; links: EditedLink[]; unseen: Text['place'][] }>('/notices/all', { signal }) })
  const move = useMutation({ mutationFn: ({ id, up }: { id: number; up: boolean }) => api<void>(`/menu-links/${id}/move`, { body: { up } }), onSuccess: () => client.invalidateQueries({ queryKey: ['notices'] }) })
  const add = <Button onClick={() => setLink('new')}><Plus className="size-4" />{t('notices.links.add')}</Button>
  const places: Column<Text>[] = [
    { key: 'place', label: t('notices.page'), className: 'whitespace-nowrap', cell: (n) => t(`notices.place.${n.place}`) },
    { key: 'text', label: t('notices.text'), className: 'w-full', cell: (n) => (written(n) ? <span className="line-clamp-2 wrap-anywhere">{wordsOf(parse(madeFor(n.place, inLanguage({ en: n.textEn, zh: n.textZh }, i18n.language).text)))}</span> : <span className="text-muted">{t(`notices.where.${n.place}`)}</span>) },
    { key: 'state', label: t('notices.state'), cell: (n) => (!written(n) ? <span className="whitespace-nowrap text-muted">{t('notices.none')}</span> : n.shown && all.data?.unseen.includes(n.place) ? <Badge icon={TriangleAlert} tone="warn">{t('notices.unseen')}</Badge> : n.shown ? <Badge icon={CircleCheck} tone="good">{t('notices.shown')}</Badge> : <Badge icon={CirclePause}>{t('notices.off')}</Badge>) },
    { key: 'changed', label: t('notices.changed'), className: 'whitespace-nowrap', cell: (n) => n.updatedAt && <Time at={n.updatedAt} /> },
  ]
  const links: Column<EditedLink>[] = [
    { key: 'label', label: t('notices.links.label'), cell: (l) => <bdi className="wrap-anywhere">{labelOf(l, i18n.language)}</bdi> },
    { key: 'url', label: t('notices.links.url'), cell: (l) => <span className="font-mono text-[13px] wrap-anywhere">{l.url}</span> },
    { key: 'minRole', label: t('notices.links.who'), cell: (l) => t(`platform.documents.role.${l.minRole}`) },
    ...((all.data?.links.length ?? 0) > 1 ? [{
      key: 'order', label: t('notices.links.order'), cell: (l) => {
        const i = all.data!.links.indexOf(l)
        const step = (up: boolean) => <Button kind="quiet" className="size-8 px-0" aria-label={t(up ? 'notices.links.up' : 'notices.links.down', { name: labelOf(l, i18n.language) })} disabled={move.isPending || (up ? i === 0 : i === all.data!.links.length - 1)} onClick={() => move.mutate({ id: l.id, up })}>{up ? <ArrowUp className="size-4" /> : <ArrowDown className="size-4" />}</Button>
        return <span className="-my-1 flex">{step(true)}{step(false)}</span>
      },
    } satisfies Column<EditedLink>] : []),
  ]
  const close = () => { setEditing(null); setLink(null) }
  return (
    <Page title={t('notices.title')} intro={t('notices.intro')}>
      <Await of={all}>{(d) => <>
        <Part title={t('notices.list')} hint={t('notices.listHint')}><Table label={t('notices.list')} columns={places} rows={d.notices} onOpen={setEditing} keep={['state', 'text']} /></Part>
        {move.isError && <Notice tone="bad">{text(move.error)}</Notice>}
        <Part title={t('notices.links.list')} hint={t('notices.links.listHint')} action={d.links.length > 0 && add}>
          {d.links.length > 0 ? <Table label={t('notices.links.list')} columns={links} rows={d.links} onOpen={setLink} keep={['url', 'minRole', 'order']} /> : <Empty title={t('notices.links.empty')} hint={t('notices.links.emptyHint')} action={add} />}
        </Part>
      </>}</Await>
      <Drawer open={editing !== null} onClose={close} title={editing ? t(`notices.place.${editing.place}`) : ''} description={editing ? t(`notices.where.${editing.place}`) : undefined}>
        {editing && <Opened key={editing.id} value={editing}>{(n) => <NoticeForm notice={n} unseen={!!all.data?.unseen.includes(n.place)} onDone={close} />}</Opened>}
      </Drawer>
      <Drawer open={link !== null} onClose={close} title={link === 'new' || !link ? t('notices.links.add') : labelOf(link, i18n.language)}>
        {link && <Opened key={link === 'new' ? 0 : link.id} value={link === 'new' ? null : link}>{(l) => <LinkForm link={l} onDone={close} />}</Opened>}
      </Drawer>
    </Page>
  )
}

function Part({ title, hint, action, children }: { title: string; hint: string; action?: ReactNode; children: ReactNode }) {
  return (
    <Card className="overflow-hidden">
      <header className="flex flex-wrap items-center justify-between gap-3 border-b px-5 py-3"><div className="min-w-0"><h2 className="text-base font-semibold">{title}</h2><p className="text-[13px] text-muted">{hint}</p></div>{action}</header>
      {children}
    </Card>
  )
}

const limits: Partial<Record<Text['place'], number>> = { signIn: 1000, footer: 300 }

function NoticeForm({ notice, unseen, onDone }: { notice: Text; unseen: boolean; onDone: () => void }) {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const [v, setV] = useState({ textEn: notice.textEn, textZh: notice.textZh })
  const save = useRecordSave<Text>({
    record: notice, name: (n) => t(`notices.place.${n.place}`), send: (body) => api<Text>(`/notices/${notice.id}`, { method: 'PUT', body }),
    onSuccess: () => { void client.invalidateQueries({ queryKey: ['notices'] }); onDone() },
  })
  const { text, field } = useProblems(save.error)
  const languages = [['textEn', 'English', 'en'], ['textZh', '中文', 'zh-CN']] as const
  return (
    <Form form={save.form} error={save.error} onSubmit={({ shown }) => save.mutate({ ...v, shown: shown === 'on' })} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Notice tone="bad">{text(save.error)}</Notice>}
        {unseen && <Notice tone="warn">{t(`notices.unseenWhy.${notice.place}`)} <PageLink to={opens[notice.place]!}>{t(`notices.unseenGo.${notice.place}`)}</PageLink></Notice>}
        <p className="text-muted">{t('notices.oneIsEnough')}</p>
        {(i18n.language === 'zh' ? languages.toReversed() : languages).map(([name, label, lang]) => (
          <div key={name} className="space-y-2">
            <Written name={name} label={label} line={notice.place === 'footer'} longest={limits[notice.place] ?? 10_000} value={v[name]} error={field(name)} onChange={(x) => setV((old) => ({ ...old, [name]: x }))} />
            {v[name].trim() && <section aria-label={`${t('notices.preview')}: ${label}`} className="rounded-lg border border-dashed px-4 py-3"><p className="mb-1.5 text-[13px] text-muted">{t('notices.preview')}</p><NoticeBody draft lang={lang} text={madeFor(notice.place, v[name].trim())} /></section>}
          </div>
        ))}
        <MarkdownHelp lines={['strong', 'link', 'inside', ...(notice.place === 'footer' ? [] : ['title', 'list', 'numbers', 'table'])]} />
        <Check name="shown" label={t('notices.show')} hint={t('notices.showHint')} defaultChecked={notice.shown} />
      </div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={onDone} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></footer>
    </Form>
  )
}

function Written({ name, label, line, longest, value, error, onChange }: { name: string; label: string; line: boolean; longest: number; value: string; error?: string; onChange: (v: string) => void }) {
  const id = useId()
  if (line) return <Field name={name} label={label} maxLength={longest} value={value} error={error} onChange={(e) => onChange(e.target.value)} />
  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block font-medium">{label}</label>
      <textarea id={id} name={name} rows={6} maxLength={longest} value={value} aria-invalid={error ? true : undefined} aria-describedby={error ? `${id}-note` : undefined} onChange={(e) => onChange(e.target.value)} className={`block w-full rounded-lg border bg-surface px-3 py-2 ${error ? 'border-bad' : ''}`} />
      {error && <p id={`${id}-note`} className="text-[13px] text-bad">{error}</p>}
    </div>
  )
}

function LinkForm({ link, onDone }: { link: EditedLink | null; onDone: () => void }) {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const done = () => { void client.invalidateQueries({ queryKey: ['notices'] }); onDone() }
  const save = useRecordSave<EditedLink>({ record: link, name: (l) => labelOf(l, i18n.language), send: (body) => api<EditedLink>(link ? `/menu-links/${link.id}` : '/menu-links', { method: link ? 'PUT' : 'POST', body }), onSuccess: done })
  const remove = useMutation({ mutationFn: () => api<void>(`/menu-links/${link!.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(labelOf(link!, i18n.language), 'deleted'); done() } })
  const { text, field } = useProblems(save.error)
  const names = i18n.language === 'zh' ? ['labelZh', 'labelEn'] as const : ['labelEn', 'labelZh'] as const
  // The server names the English field when both are empty.
  const unnamed = save.error instanceof ApiError && save.error.fields.labelEn === 'one_language'
  return (
    <Form form={save.form} error={[save.error, remove.error]} onSubmit={({ labelEn, labelZh, url, minRole }) => save.mutate({ labelEn, labelZh, url, minRole })} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Notice tone="bad">{text(save.error)}</Notice>}
        {remove.error && <Notice tone="bad">{text(remove.error)}</Notice>}
        {names.map((name, i) => <Field key={name} name={name} label={t(`notices.links.${name}`)} maxLength={60} autoFocus={!link && i === 0} defaultValue={link?.[name]} error={unnamed ? (i === 0 ? field('labelEn') : undefined) : field(name)} />)}
        <Field name="url" label={t('notices.links.url')} hint={t('notices.links.urlHint')} required mono maxLength={500} defaultValue={link?.url} error={field('url')} />
        <Select name="minRole" label={t('notices.links.who')} defaultValue={link?.minRole ?? 'viewer'} error={field('minRole')} options={pageRoles.map((r) => ({ value: r, label: t(`platform.documents.role.${r}`) }))} />
      </div>
      <footer className="flex items-center gap-2 border-t px-6 py-4">
        {link && <DeleteButton busy={remove.isPending} onDelete={() => remove.mutate()} />}
        <span className="ml-auto flex gap-2"><Cancel onClick={onDone} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
      </footer>
    </Form>
  )
}
