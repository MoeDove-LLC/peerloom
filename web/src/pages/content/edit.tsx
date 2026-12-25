import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useParams } from '@tanstack/react-router'
import { ExternalLink } from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useFormat } from '@/lib/format'
import { type OwnPage, type PageFile, pageRoles, sendFile, titleOf, useProblems } from '@/pages/content/data'
import { PickFile, Remove } from '@/pages/content/logo'
import { Markdown, MarkdownHelp } from '@/pages/content/markdown'
import { useGo, useUrlState } from '@/pages/members/nav'
import { Await, Card, Check, Select } from '@/pages/members/parts'
import { Button, buttonClass } from '@/ui/button'
import { useRecordSave } from '@/ui/conflict'
import { Field } from '@/ui/field'
import { Form } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { say, sayDone } from '@/ui/messages'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

const LIMIT = 5 * 1024 * 1024
const LONGEST = 100_000
const names = ['slug', 'titleEn', 'titleZh', 'bodyEn', 'bodyZh', 'minRole', 'inMenu'] as const
type Fields = Pick<OwnPage, (typeof names)[number]>
const fieldsOf = (p: Fields) => Object.fromEntries(names.map((n) => [n, p[n]])) as Fields
const same = (a: Fields, b: Fields) => names.every((n) => a[n] === b[n])
/** "House rules" becomes "house-rules". */
const addressFor = (title: string) => title.toLowerCase().normalize('NFKD').replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 64)

/** Only operators read a new page until somebody opens it, so nothing is published by accident. */
export function NewOwnPage() {
  const { address = '' } = useUrlState<{ address?: string }>()[0]
  return <Editor value={null} files={[]} start={{ slug: address, titleEn: '', titleZh: '', bodyEn: '', bodyZh: '', minRole: address === 'support' ? 'public' : 'operator', inMenu: true }} />
}

export function EditOwnPage() {
  const { id } = useParams({ strict: false }) as { id: string }
  const query = useQuery({ queryKey: ['own-pages', 'one', id], queryFn: ({ signal }) => api<OwnPage & { files: PageFile[] }>(`/own-pages/${id}`, { signal }), refetchOnWindowFocus: false })
  return <Await of={query}>{({ files, ...p }) => <Editor key={p.id} value={p} files={files} start={fieldsOf(p)} />}</Await>
}

function Editor({ value, files, start }: { value: OwnPage | null; files: PageFile[]; start: Fields }) {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const go = useGo()
  const problems = useProblems()
  const id = useId()
  const [v, setV] = useState(start)
  const [kept, setKept] = useState(start) // what is stored, as far as this page knows
  const [own, setOwn] = useState(start.slug !== '') // whether somebody has chosen the address
  const [lang, setLang] = useState<'En' | 'Zh'>(() => {
    const [mine, other] = i18n.language === 'zh' ? ['Zh', 'En'] as const : ['En', 'Zh'] as const
    return start[`title${mine}`] + start[`body${mine}`] === '' && start[`title${other}`] + start[`body${other}`] !== '' ? other : mine
  })
  const area = useRef<HTMLTextAreaElement>(null)
  const fill = (p: OwnPage) => { setV(fieldsOf(p)); setKept(fieldsOf(p)) }
  const refresh = () => { void client.invalidateQueries({ queryKey: ['own-pages', 'list'] }); void client.invalidateQueries({ queryKey: ['pages'] }) }
  const save = useRecordSave<OwnPage>({
    record: value, name: (p) => titleOf(p, i18n.language), of: fieldsOf, onTheirs: fill,
    send: (body) => api<OwnPage>(value ? `/own-pages/${value.id}` : '/own-pages', { method: value ? 'PUT' : 'POST', body }),
    onSuccess: (p) => {
      fill(p)
      refresh()
      if (!value) return void go(`/settings/pages/${p.id}`)
      client.setQueryData(['own-pages', 'one', String(p.id)], (old?: OwnPage) => old && { ...old, ...p })
      save.settle(p)
    },
    label: (n) => t(`content.page.field.${n}`),
    show: (n, x) => (n === 'minRole' ? t(`platform.documents.role.${x}`) : n.startsWith('body') && x ? <span className="block max-h-60 overflow-y-auto">{String(x)}</span> : undefined),
  })
  const remove = useMutation({ mutationFn: () => api<void>(`/own-pages/${value!.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.reset(); setKept(v); sayDone(titleOf(value!, i18n.language), 'deleted'); refresh(); void go('/settings/pages') } })
  const errors = save.error instanceof ApiError ? save.error.fields : {}
  // When a text is missing in both languages the server names the English one, but it is missing where somebody writes.
  const code = (n: string) => errors[n] ?? (errors[n.replace(/Zh$/, 'En')] === 'one_language' ? 'one_language' : undefined)
  const error = (n: string) => problems.field(code(n))
  // What is wrong may stand in the language that is not in view.
  useEffect(() => { const bad = Object.keys(errors); if (bad.length > 0 && !bad.some((n) => !/(En|Zh)$/.test(n) || n.endsWith(lang) || errors[n] === 'one_language')) setLang(lang === 'En' ? 'Zh' : 'En') }, [save.error]) // once for each refusal
  const set = (change: Partial<Fields>) => { save.reset(); setV((old) => ({ ...old, ...change })) }
  const title = `title${lang}` as const, body = `body${lang}` as const
  // A picture goes where the cursor is, and to the end as long as nobody has put it anywhere.
  useEffect(() => { const el = area.current; el?.setSelectionRange(el.value.length, el.value.length) }, [lang])
  const insert = (text: string) => {
    const el = area.current
    const [from, to] = [el?.selectionStart ?? v[body].length, el?.selectionEnd ?? v[body].length]
    set({ [body]: v[body].slice(0, from) + text + v[body].slice(to) })
    requestAnimationFrame(() => { el?.focus(); el?.setSelectionRange(from + text.length, from + text.length) })
  }
  const languages = [['En', 'English'], ['Zh', '中文']] as const
  return (
    <Page title={value ? titleOf(value, i18n.language) : t('content.page.add')} back={{ to: '/settings/pages', label: t('content.page.list') }}
      actions={value && <PageLink to={`/pages/${value.slug}`} className={buttonClass()}><ExternalLink className="size-4" />{t('content.page.open')}</PageLink>}>
      <Form form={save.form} error={[save.error, remove.error]} changed={!same(v, kept)} onSubmit={() => save.mutate({ ...v })} className="space-y-5">
        {save.notice}
        {save.error && <Notice tone="bad">{problems.text(save.error)}</Notice>}
        {remove.error && <Notice tone="bad">{problems.text(remove.error)}</Notice>}
        {/* The page compares all fields itself, those of the other language too. */}
        <div data-instant className="space-y-5">
          <Card>
            <div className="space-y-4 px-5 py-4">
              <div role="group" aria-label={t('content.page.language')} className="flex flex-wrap items-center gap-1">
                {languages.map(([l, name]) => <Button key={l} kind={lang === l ? 'plain' : 'quiet'} aria-pressed={lang === l} onClick={() => setLang(l)}>{name}{v[`title${l}`] + v[`body${l}`] === '' && <span className="text-[13px] font-normal text-muted">{t('content.page.blank')}</span>}</Button>)}
                <p className="ml-2 text-[13px] text-muted">{t('content.page.oneIsEnough')}</p>
              </div>
              <Field key={title} label={t('content.page.title')} name={title} maxLength={100} value={v[title]} error={error(title)} onChange={(e) => set({ [title]: e.target.value, ...(own || lang === 'Zh' ? {} : { slug: addressFor(e.target.value) }) })} />
              <div className="grid items-start gap-5 lg:grid-cols-2">
                <div className="min-w-0 space-y-1.5">
                  <label htmlFor={id} className="block font-medium">{t('content.page.text')}</label>
                  <textarea key={body} ref={area} id={id} name={body} rows={22} maxLength={LONGEST} value={v[body]} aria-invalid={code(body) ? true : undefined} aria-describedby={code(body) ? `${id}-note` : undefined} onChange={(e) => set({ [body]: e.target.value })} className={`block w-full rounded-lg border bg-surface px-3 py-2 font-mono text-[13px] ${code(body) ? 'border-bad' : ''}`} />
                  {code(body) && <p id={`${id}-note`} className="text-[13px] text-bad">{error(body)}</p>}
                  <MarkdownHelp lines={['title', 'strong', 'list', 'numbers', 'link', 'inside', 'picture', 'table', 'code']} />
                </div>
                <section aria-label={t('content.page.preview')} className="min-w-0 space-y-1.5">
                  <h2 className="font-medium">{t('content.page.preview')}</h2>
                  <div className="min-h-40 rounded-lg border px-5 py-4 lg:max-h-[36rem] lg:overflow-y-auto">{v[body].trim() ? <Markdown draft text={v[body]} at={value?.slug ?? ''} files={files} /> : <p className="text-muted">{t('content.page.previewEmpty')}</p>}</div>
                </section>
              </div>
              {value ? <Pictures page={value.id} at={value.slug} files={files} onInsert={(f) => insert(`![](${f.name})`)} /> : <p className="border-t pt-4 text-muted">{t('content.page.picturesLater')}</p>}
            </div>
          </Card>
          <Card>
            <div className="grid items-start gap-5 px-5 py-4 sm:grid-cols-2">
              <Field label={t('content.page.address')} name="slug" required mono maxLength={64} value={v.slug} error={error('slug')} hint={`${location.origin}/pages/${v.slug || '…'}${value && v.slug !== value.slug ? `. ${t('content.page.addressChanged')}` : ''}`} onChange={(e) => { setOwn(e.target.value !== ''); set({ slug: e.target.value }) }} />
              <Select label={t('platform.documents.access')} name="minRole" value={v.minRole} error={error('minRole')} hint={t(`content.page.roleHint.${v.minRole}`)} options={pageRoles.map((r) => ({ value: r, label: t(`platform.documents.role.${r}`) }))} onChange={(e) => set({ minRole: e.target.value as Fields['minRole'] })} />
              <Check label={t('content.page.field.inMenu')} hint={t('content.page.menuHint')} checked={v.inMenu} onChange={(e) => set({ inMenu: e.target.checked })} />
            </div>
          </Card>
        </div>
        <footer className="sticky bottom-0 flex flex-wrap items-center gap-2 rounded-xl border bg-surface px-5 py-3">
          {value && <Remove label={t('content.page.delete')} busy={remove.isPending} onRemove={() => remove.mutate()} />}
          <span className="ml-auto flex gap-2"><PageLink to="/settings/pages" className={buttonClass()}>{t('action.cancel')}</PageLink><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
        </footer>
      </Form>
    </Page>
  )
}

/** The pictures of a page. Each is stored and deleted at once, whatever becomes of the text. */
function Pictures({ page, at, files, onInsert }: { page: number; at: string; files: PageFile[]; onInsert: (f: PageFile) => void }) {
  const { t } = useTranslation()
  const f = useFormat()
  const client = useQueryClient()
  const problems = useProblems()
  const keep = (change: (old: PageFile[]) => PageFile[]) => client.setQueryData(['own-pages', 'one', String(page)], (old?: { files: PageFile[] }) => old && { ...old, files: change(old.files) })
  const add = useMutation({ mutationFn: (file: File) => sendFile<PageFile>(`/own-pages/${page}/files`, file, LIMIT), onSuccess: (x) => { keep((old) => [...old, x].sort((a, b) => a.name.localeCompare(b.name))); say(t('content.page.pictureAdded', { name: x.name })) } })
  const remove = useMutation({ mutationFn: (x: PageFile) => api<void>(`/own-pages/${page}/files/${x.id}`, { method: 'DELETE' }), onSuccess: (_, x) => { keep((old) => old.filter((o) => o.id !== x.id)); sayDone(x.name, 'deleted') } })
  return (
    <section aria-label={t('content.page.pictures')} className="space-y-3 border-t pt-4">
      <div className="flex flex-wrap items-center justify-between gap-3"><div><h2 className="font-medium">{t('content.page.pictures')}</h2><p className="text-[13px] text-muted">{t('content.page.picturesHint')}</p></div><PickFile label={t('content.page.addPicture')} accept="image/png,image/jpeg,image/gif,image/webp" busy={add.isPending} onPick={(x) => { remove.reset(); add.mutate(x) }} /></div>
      {add.isError && <Notice tone="bad">{problems.file(add.error)}</Notice>}
      {remove.isError && <Notice tone="bad">{problems.text(remove.error)}</Notice>}
      {files.length > 0 && <ul className="divide-y divide-line rounded-lg border">{files.map((x) => (
        <li key={x.id} className="flex flex-wrap items-center gap-3 px-3 py-2">
          <img src={`/api/pages/${at}/files/${encodeURIComponent(x.name)}`} alt="" className="size-10 rounded border bg-white object-contain" />
          <span className="min-w-0 flex-1 basis-40 wrap-anywhere">{x.name} <span className="text-[13px] text-muted">{f.bytes(x.size)}</span></span>
          <span className="flex gap-2"><Button aria-label={t('content.page.insertName', { name: x.name })} onClick={() => onInsert(x)}>{t('content.page.insert')}</Button><Remove label={t('action.delete')} busy={remove.isPending} onRemove={() => { add.reset(); remove.mutate(x) }} /></span>
        </li>
      ))}</ul>}
    </section>
  )
}
