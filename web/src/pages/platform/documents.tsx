import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Navigate } from '@tanstack/react-router'
import { ChevronRight, Download, File, FileText, Folder as FolderIcon, FolderPlus, Pencil, Upload } from 'lucide-react'
import { type DragEvent, type ReactNode, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api, tabHeader } from '@/lib/api'
import { cn } from '@/lib/cn'
import { useFormat } from '@/lib/format'
import { useSession } from '@/lib/session'
import { useAllMembers } from '@/pages/members/data'
import { Ago, Await, Pick, queryString, useProblem, useUrlState } from '@/pages/platform/parts'
import { Button } from '@/ui/button'
import { Radios } from '@/ui/choice'
import { Chooser } from '@/ui/chooser'
import { Opened, useRecordSave } from '@/ui/conflict'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { FilterBar } from '@/ui/filters'
import { Cancel, Form, useForm } from '@/ui/form'
import { PageLink, RecordLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'
import { type Column, PAGE_SIZE, Table } from '@/ui/table'
import { Time } from '@/ui/time'

export type Doc = {
  id: number; revision: number; memberId: number | null; folderId: number | null; folder: string; name: string; description: string; minRole: string; updatedAt: string
  version: number; size: number; sha256: string; readable: boolean; downloads?: number; people?: number
}
type Folder = { id: number; version: number; memberId: number | null; parentId: number | null; name: string; description: string; documents: number }
type Listing = { member: { id: number; name: string } | null; folder: Folder | null; path: { id: number; name: string }[]; folders: Folder[]; items: Doc[]; total: number }
export type DocumentsSearch = { member?: number; folder?: number; view?: 'members'; q?: string; page?: number; /** A link led to a document that is not there for this reader. */ missing?: number }
type Panel = { kind: 'upload'; file?: File } | { kind: 'document'; doc: Doc } | { kind: 'folder'; folder?: Folder } | { kind: 'member' } | null

const roles = ['public', 'viewer', 'manager', 'operator']
const link = 'text-brand hover:underline'

function In({ search, className, current, children }: { search: DocumentsSearch; className?: string; current?: boolean; children: ReactNode }) {
  return <PageLink to={`/documents${queryString(search)}`} aria-current={current ? 'page' : undefined} className={cn(link, className)}>{children}</PageLink>
}

export function DocumentsPage() {
  const { t } = useTranslation()
  const me = useSession()
  const operator = me?.role === 'operator'
  const [state, setState] = useUrlState<DocumentsSearch>()
  const { member, folder, q, page } = state
  const own = !operator && !!me && member === me.memberId
  const [panel, setPanel] = useState<Panel>(null)
  const [over, setOver] = useState(false)
  const listing = state.view !== 'members'
  const list = useQuery({ queryKey: ['documents', { member, folder, q, page }], queryFn: ({ signal }) => api<Listing>(`/documents${queryString({ member, folder, q, page })}`, { signal }), placeholderData: keepPreviousData, enabled: listing })
  const drop = operator && listing ? {
    onDragOver: (e: DragEvent) => { if (e.dataTransfer.types.includes('Files')) { e.preventDefault(); setOver(true) } },
    onDragLeave: (e: DragEvent) => { if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOver(false) },
    onDrop: (e: DragEvent) => { e.preventDefault(); setOver(false); const file = e.dataTransfer.files[0]; if (file) setPanel({ kind: 'upload', file }) },
  } : {}
  const tab = (on: boolean) => cn('rounded-lg px-3 py-1.5 text-ink hover:bg-raised hover:no-underline', on && 'bg-brand-soft font-medium')
  const tabs = me && (
    <nav aria-label={t('platform.documents.libraries')} className="flex flex-wrap gap-1">
      <In search={{}} current={listing && !member} className={tab(listing && !member)}>{t('platform.documents.general')}</In>
      {operator ? <In search={{ view: 'members' }} current={!listing || !!member} className={tab(!listing || !!member)}>{t('platform.documents.members')}</In>
        : <In search={{ member: me.memberId }} current={own} className={tab(own)}>{t('platform.documents.own', { name: me.memberName })}</In>}
    </nav>
  )
  const data = list.data
  // What is not for everyone may be for this visitor after signing in.
  if (!me && !q && (data ? data.folders.length + data.total === 0 : list.error instanceof ApiError && [401, 404].includes(list.error.status)))
    return <Navigate to={'/login' as '/'} search={{ next: location.pathname + location.search } as never} replace />
  return (
    <Page title={t('platform.documents.title')} intro={t(operator ? 'platform.documents.introStaff' : 'platform.documents.intro')} actions={operator && (listing
      ? <><Button onClick={() => setPanel({ kind: 'folder' })}><FolderPlus className="size-4" />{t('platform.documents.newFolder')}</Button><Button kind="primary" onClick={() => setPanel({ kind: 'upload' })}><Upload className="size-4" />{t('platform.documents.upload')}</Button></>
      : <Button kind="primary" onClick={() => setPanel({ kind: 'member' })}>{t('platform.documents.openMember')}</Button>)}>
      {state.missing && <Notice tone="warn">{t(operator ? 'platform.documents.missingStaff' : 'platform.documents.missing')}</Notice>}
      {tabs}
      {!listing ? <Members state={state} onState={setState} /> : <>
        <FilterBar state={state} onState={setState} keep={['member', 'folder', 'view', 'missing']} search={t('platform.documents.search')} />
        {(folder || (member && operator)) && data && !q && (
          <nav aria-label={t('platform.documents.place')}><ol className="flex flex-wrap items-center gap-1">
            <li>{data.folder ? <In search={{ member }}>{data.member?.name ?? t('platform.documents.general')}</In> : data.member && <RecordLink kind="member" id={data.member.id} className="font-medium">{data.member.name}</RecordLink>}</li>
            {data.path.map((p) => <li key={p.id} className="flex items-center gap-1"><ChevronRight aria-hidden className="size-4 text-muted" /><In search={{ member, folder: p.id }}>{p.name}</In></li>)}
            {data.folder && <li className="flex items-center gap-1"><ChevronRight aria-hidden className="size-4 text-muted" /><span aria-current="page" className="font-medium">{data.folder.name}</span>
              {operator && <Button kind="quiet" className="h-7 px-2" aria-label={t('platform.documents.editFolder', { name: data.folder.name })} onClick={() => setPanel({ kind: 'folder', folder: data.folder! })}><Pencil className="size-3.5" /></Button>}</li>}
          </ol></nav>
        )}
        {data?.folder?.description && !q && <p className="max-w-3xl whitespace-pre-line text-muted">{data.folder.description}</p>}
        <section {...drop} className={cn('overflow-hidden rounded-xl border bg-surface', over && 'outline-2 outline-dashed outline-brand')}>
          <Await of={list}>{(d) => d.folders.length + d.total === 0
            ? q ? <Empty title={t('list.noMatch')} hint={t('list.noMatchHint')} action={<Button onClick={() => setState({ member, folder })}>{t('list.clear')}</Button>} />
              : <Empty title={t('platform.documents.empty')} hint={t(operator ? 'platform.documents.emptyStaff' : 'platform.documents.emptyHint')} action={operator && <Button kind="primary" onClick={() => setPanel({ kind: 'upload' })}><Upload className="size-4" />{t('platform.documents.upload')}</Button>} />
            : <Files data={d} operator={operator} searching={!!q} busy={list.isPlaceholderData} member={member} onOpen={(doc) => setPanel({ kind: 'document', doc })} />}
          </Await>
          {data && <Pager page={page ?? 1} total={data.total} onPage={(n) => setState({ ...state, page: n })} />}
        </section>
      </>}
      <Drawer open={panel !== null} onClose={() => setPanel(null)}
        title={panel?.kind === 'document' ? panel.doc.name : panel?.kind === 'folder' ? panel.folder?.name ?? t('platform.documents.newFolder') : panel?.kind === 'member' ? t('platform.documents.openMember') : t('platform.documents.upload')}
        description={panel?.kind === 'upload' && data?.member ? t('platform.documents.uploadFor', { name: data.member.name }) : undefined}>
        {panel?.kind === 'upload' && <UploadForm member={member} folder={folder} file={panel.file} onDone={() => setPanel(null)} />}
        {panel?.kind === 'document' && <Opened key={panel.doc.id} value={panel.doc}>{(doc) => <DocumentPanel doc={doc} onDone={() => setPanel(null)} />}</Opened>}
        {panel?.kind === 'folder' && <Opened value={panel.folder}>{(value) => <FolderForm member={member} parent={folder} value={value} onDone={(gone) => { setPanel(null); if (gone) setState({ member, folder: panel.folder?.parentId ?? undefined }) }} />}</Opened>}
        {panel?.kind === 'member' && <MemberFinder onPick={(id) => { setPanel(null); setState({ member: id }) }} />}
      </Drawer>
    </Page>
  )
}

/** Give the link no attribute "download": the server says that a file is to be kept, and once the session has ended a browser could keep the sign-in page as the file. */
const href = (d: Doc, view = false, version?: number) => `/api/documents/${d.id}/download${queryString({ view: view ? 1 : undefined, version })}`

type Line = { id: number; folder?: Folder; doc?: Doc }
/** Folders first, then the documents of this page. */
function Files({ data, operator, searching, busy, member, onOpen }: { data: Listing; operator: boolean; searching: boolean; busy: boolean; member?: number; onOpen: (d: Doc) => void }) {
  const { t } = useTranslation()
  const f = useFormat()
  const rows: Line[] = [...data.folders.map((folder) => ({ id: -folder.id, folder })), ...data.items.map((doc) => ({ id: doc.id, doc }))]
  const name = ({ folder: x, doc: d }: Line) => {
    const Icon = x ? FolderIcon : d!.readable ? FileText : File
    return (
      <span className="flex items-start gap-2.5"><Icon aria-hidden className={cn('mt-0.5 size-4.5 shrink-0', x ? 'text-brand' : 'text-muted')} />
        <span className="min-w-0">
          {x ? <In search={{ member, folder: x.id }} className="font-medium">{x.name}</In>
            : <a href={href(d!, d!.readable)} {...(d!.readable && { target: '_blank', rel: 'noreferrer' })} className={cn(link, 'break-words font-medium')}>{d!.name}</a>}
          {searching && d?.folder && <span className="ml-2 text-[13px] text-muted">{t('platform.documents.in', { name: d.folder })}</span>}
          {(x ?? d)!.description && <span className={cn('block whitespace-pre-line text-[13px] text-muted', x && 'line-clamp-2')}>{(x ?? d)!.description}</span>}
        </span></span>
    )
  }
  const columns: Column<Line>[] = [
    { key: 'name', label: t('platform.documents.name'), className: 'min-w-56', cell: name },
    { key: 'updated', label: t('platform.documents.updated'), className: 'whitespace-nowrap', cell: ({ doc: d }) => d && <><Ago at={d.updatedAt} />{d.version > 1 && <span className="block text-[13px] text-muted">{t('platform.documents.version', { number: d.version })}</span>}</> },
    { key: 'size', label: t('platform.documents.size'), numeric: true, className: 'whitespace-nowrap', cell: ({ folder: x, doc: d }) => (x ? <span className="text-muted">{t('platform.documents.count', { count: x.documents })}</span> : f.bytes(d!.size)) },
    ...(!operator ? [] : [
      { key: 'access', label: t('platform.documents.access'), className: 'whitespace-nowrap', cell: ({ doc: d }: Line) => d && t(`platform.documents.role.${d.minRole}`) },
      { key: 'downloads', label: t('platform.documents.downloads'), numeric: true, className: 'whitespace-nowrap', cell: ({ doc: d }: Line) => d && <>{f.number(d.downloads ?? 0)}{!!d.people && <span className="block text-[13px] text-muted">{t('platform.documents.people', { count: d.people })}</span>}</> },
    ]),
    {
      key: 'actions', label: t('platform.jobs.actions'), className: 'whitespace-nowrap text-right', cell: ({ doc: d }) => d && <>
        <a href={href(d)} aria-label={t('platform.documents.downloadName', { name: d.name })} className="inline-flex size-9 items-center justify-center rounded-lg text-muted hover:bg-raised hover:text-ink"><Download className="size-4" /></a>
        {operator && <Button kind="quiet" className="px-2.5" aria-label={t('platform.documents.manage', { name: d.name })} onClick={() => onOpen(d)}><Pencil className="size-4" /></Button>}
      </>,
    },
  ]
  return <Table label={t('platform.documents.title')} columns={columns} rows={rows} keep={['actions', 'updated', 'size']} busy={busy} />
}

function Pager({ page, total, onPage }: { page: number; total: number; onPage: (n: number) => void }) {
  const { t } = useTranslation()
  if (total <= PAGE_SIZE && page === 1) return null
  return (
    <nav aria-label={t('list.pages')} className="flex items-center justify-between border-t px-4 py-3 text-muted">
      <span>{t('list.range', { from: Math.min((page - 1) * PAGE_SIZE + 1, total), to: Math.min(page * PAGE_SIZE, total), total })}</span>
      <span className="flex gap-2"><Button disabled={page <= 1} onClick={() => onPage(page - 1)}>{t('list.previous')}</Button><Button disabled={page * PAGE_SIZE >= total} onClick={() => onPage(page + 1)}>{t('list.next')}</Button></span>
    </nav>
  )
}

function Members({ state, onState }: { state: DocumentsSearch; onState: (s: DocumentsSearch) => void }) {
  const { t } = useTranslation()
  const { q, page } = state
  const list = useQuery({ queryKey: ['documents', 'members', { q, page }], queryFn: ({ signal }) => api<{ items: { id: number; name: string; documents: number; updatedAt: string }[]; total: number }>(`/documents/members${queryString({ q, page })}`, { signal }), placeholderData: keepPreviousData })
  return <>
    <FilterBar state={state} onState={onState} keep={['view']} search={t('platform.documents.searchMembers')} />
    <section className="overflow-hidden rounded-xl border bg-surface">
      <Await of={list}>{(d) => d.total === 0 ? <Empty title={t(q ? 'list.noMatch' : 'platform.documents.noMembers')} hint={t(q ? 'platform.documents.noMemberMatch' : 'platform.documents.noMembersHint')} /> : (
        <ul className="divide-y divide-line">{d.items.map((m) => (
          <li key={m.id} className="flex items-baseline justify-between gap-4 px-4 py-2.5 hover:bg-raised/60"><In search={{ member: m.id }} className="font-medium">{m.name}</In><span className="text-right text-[13px] text-muted">{t('platform.documents.count', { count: m.documents })} · <Ago at={m.updatedAt} /></span></li>
        ))}</ul>
      )}</Await>
      {list.data && <Pager page={page ?? 1} total={list.data.total} onPage={(n) => onState({ ...state, page: n })} />}
    </section>
  </>
}

function MemberFinder({ onPick }: { onPick: (id: number) => void }) {
  const { t } = useTranslation()
  const members = useAllMembers()
  return <div data-instant className="flex-1 overflow-y-auto px-6 py-5"><Chooser label={t('platform.audit.member')} items={members.items} onChange={(id) => { if (id) onPick(id) }} hint={t('platform.documents.findMember')} /></div>
}

/** Sends a form and reports progress, which fetch cannot do for uploads. */
function send(path: string, form: FormData, progress: (part: number) => void, signal: AbortSignal) {
  return new Promise<Doc>((resolve, reject) => {
    const x = new XMLHttpRequest()
    x.open('POST', `/api${path}`)
    x.responseType = 'json'
    for (const [name, value] of Object.entries(tabHeader())) x.setRequestHeader(name, value)
    x.upload.onprogress = (e) => e.lengthComputable && progress(e.loaded / e.total)
    x.onload = () => {
      if (x.status < 300) return resolve(x.response as Doc)
      const e = (x.response as { error?: { code: string; message: string; fields?: Record<string, string>; details?: unknown } } | null)?.error
      reject(new ApiError(x.status, e?.code ?? 'internal', e?.message ?? x.statusText, e?.fields, e?.details))
    }
    x.onerror = () => reject(new ApiError(0, 'offline', 'The server cannot be reached'))
    x.onabort = () => reject(new ApiError(0, 'cancelled', 'Cancelled'))
    signal.addEventListener('abort', () => x.abort())
    x.send(form)
  })
}

function useUpload(path: string, onDone: (d: Doc) => void) {
  const client = useQueryClient()
  const [part, setPart] = useState(0)
  const stop = useRef<AbortController>(null)
  const limit = useQuery({ queryKey: ['documents', 'limits'], queryFn: ({ signal }) => api<{ bytes: number }>('/documents/limits', { signal }) }).data?.bytes
  const run = useMutation({
    mutationFn: (form: FormData) => {
      const file = form.get('file')
      // Do not send a gigabyte only to be told that it is too much.
      if (limit && file instanceof window.File && file.size > limit) return Promise.reject(new ApiError(413, 'too_large', 'Too large', {}, { bytes: limit }))
      setPart(0)
      stop.current = new AbortController()
      return send(path, form, setPart, stop.current.signal)
    },
    onSuccess: (d) => { void client.invalidateQueries({ queryKey: ['documents'] }); onDone(d) },
  })
  return { run, part, limit, cancel: () => stop.current?.abort(), errors: run.error instanceof ApiError ? run.error.fields : {} }
}

function Problem({ error }: { error: unknown }) {
  const { text } = useProblem()
  const { t } = useTranslation()
  const f = useFormat()
  if (error instanceof ApiError && error.code === 'too_large') return <Notice tone="bad">{t('platform.documents.tooLarge', { size: f.bytes((error.details as { bytes: number } | undefined)?.bytes ?? 0) })}</Notice>
  return <Notice tone="bad">{text(error)}</Notice>
}

function FileInput({ label, file, onFile, limit, error }: { label: string; file?: File; onFile: (f?: File) => void; limit?: number; error?: string }) {
  const { t } = useTranslation()
  const f = useFormat()
  const id = useId()
  const [over, setOver] = useState(false)
  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block font-medium">{label}<span aria-hidden className="ml-0.5 text-bad">*</span></label>
      <div onDragOver={(e) => { e.preventDefault(); setOver(true) }} onDragLeave={() => setOver(false)} onDrop={(e) => { e.preventDefault(); setOver(false); onFile(e.dataTransfer.files[0]) }}
        className={cn('rounded-lg border border-dashed px-4 py-5 text-center', over && 'border-brand bg-brand-soft', error && 'border-bad')}>
        <input id={id} type="file" aria-invalid={error ? true : undefined} aria-describedby={`${id}-note`} onChange={(e) => onFile(e.target.files?.[0])} className="max-w-full cursor-pointer file:mr-3 file:h-9 file:cursor-pointer file:rounded-lg file:border file:border-solid file:border-line file:bg-surface file:px-3.5 file:font-medium" />
        <p id={`${id}-note`} className={cn('mt-2 text-[13px]', error ? 'text-bad' : 'text-muted')}>{error ?? (file ? `${file.name} · ${f.bytes(file.size)}` : [t('platform.documents.dropHere'), limit && t('platform.documents.limit', { size: f.bytes(limit) })].filter(Boolean).join(' · '))}</p>
      </div>
    </div>
  )
}

function Progress({ part }: { part: number }) {
  const { t } = useTranslation()
  const done = Math.round(part * 100)
  return <div className="space-y-1"><div role="progressbar" aria-label={t('platform.documents.sending')} aria-valuenow={done} aria-valuemin={0} aria-valuemax={100} className="h-1.5 overflow-hidden rounded-full bg-raised"><div className="h-full bg-brand transition-[width]" style={{ width: `${done}%` }} /></div><p className="text-[13px] text-muted">{done < 100 ? `${done}%` : t('platform.documents.storing')}</p></div>
}

function useFolders(member?: number) {
  const { data } = useQuery({ queryKey: ['documents', 'folders', member ?? 0], queryFn: ({ signal }) => api<{ items: Folder[] }>(`/document-folders${queryString({ member })}`, { signal }) })
  const all = data?.items ?? []
  const name = (f: Folder): string => { const up = all.find((x) => x.id === f.parentId); return up ? `${name(up)} / ${f.name}` : f.name }
  const inside = (f: Folder, id: number): boolean => f.id === id || (f.parentId !== null && inside(all.find((x) => x.id === f.parentId)!, id))
  return { options: (without?: number) => all.filter((f) => !without || !inside(f, without)).map((f) => ({ value: String(f.id), label: name(f) })).sort((a, b) => a.label.localeCompare(b.label)) }
}

function RolePick({ value, onChange, member, error }: { value: string; onChange: (v: string) => void; member: boolean; error?: string }) {
  const { t } = useTranslation()
  return <Radios label={t('platform.documents.access')} name="minRole" value={value} onChange={onChange} error={error} options={roles.filter((r) => !member || r !== 'public').map((r) => ({ value: r, label: t(`platform.documents.role.${r}`) }))} />
}

function Area({ label, name, value, rows = 3 }: { label: string; name: string; value?: string; rows?: number }) {
  const id = useId()
  return <div className="space-y-1.5"><label htmlFor={id} className="block font-medium">{label}</label><textarea id={id} name={name} rows={rows} defaultValue={value} maxLength={4000} className="w-full rounded-lg border bg-surface px-3 py-2" /></div>
}

function UploadForm({ member, folder, file: given, onDone }: { member?: number; folder?: number; file?: File; onDone: () => void }) {
  const { t } = useTranslation()
  const { field } = useProblem()
  const folders = useFolders(member)
  const [file, setFile] = useState(given)
  const [name, setName] = useState(given?.name ?? '')
  const [named, setNamed] = useState(false)
  const [role, setRole] = useState('operator')
  const [place, setPlace] = useState(folder ? String(folder) : undefined)
  const asked = useForm()
  const { run, part, limit, cancel, errors } = useUpload('/documents', (d) => { asked.saved(d.name, 'added'); onDone() })
  const choose = (f?: File) => { setFile(f); if (!named) setName(f?.name ?? '') }
  const submit = ({ description, sha256 }: Record<string, string>) => {
    const form = new FormData() // the file goes last, after everything that describes it
    const values = { name, minRole: role, memberId: member, folderId: place, description, sha256 }
    for (const [k, v] of Object.entries(values)) if (v) form.append(k, String(v))
    if (file) form.append('file', file)
    run.mutate(form)
  }
  return (
    <Form form={asked} error={run.error} changed={!!file && !run.isSuccess} onSubmit={submit} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {run.isError && !(run.error instanceof ApiError && run.error.code === 'cancelled') && <Problem error={run.error} />}
        <FileInput label={t('platform.documents.file')} file={file} onFile={choose} limit={limit} error={field(errors.file)} />
        <Field label={t('platform.documents.name')} required maxLength={100} value={name} hint={t('platform.documents.nameHint')} error={field(errors.name)} onChange={(e) => { setNamed(true); setName(e.target.value) }} />
        <RolePick value={role} onChange={setRole} member={!!member} error={field(errors.minRole)} />
        <Pick label={t('platform.documents.folder')} value={place} onChange={setPlace} blank={t('platform.documents.top')} options={folders.options()} />
        <Area label={t('platform.documents.description')} name="description" />
        <Field label={t('platform.documents.checksum')} name="sha256" mono maxLength={64} hint={t('platform.documents.checksumHint')} error={field(errors.sha256)} />
        {run.isPending && <Progress part={part} />}
      </div>
      <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={() => { cancel(); onDone() }} /><Button type="submit" kind="primary" disabled={run.isPending}>{t('platform.documents.upload')}</Button></footer>
    </Form>
  )
}

type Version = { number: number; size: number; sha256: string; note: string; uploadedBy: string; uploadedAt: string }
type Reader = { id: number; username: string; name: string; times: number; version: number; first: string; last: string }

function DocumentPanel({ doc: first, onDone }: { doc: Doc; onDone: () => void }) {
  const { t } = useTranslation()
  const { field } = useProblem()
  const f = useFormat()
  const client = useQueryClient()
  const [doc, setDoc] = useState(first)
  const [role, setRole] = useState(doc.minRole)
  const [place, setPlace] = useState(doc.folderId ? String(doc.folderId) : undefined)
  const [confirming, setConfirming] = useState(false)
  const [file, setFile] = useState<File>()
  const folders = useFolders(doc.memberId ?? undefined)
  const versions = useQuery({ queryKey: ['documents', doc.id, 'versions'], queryFn: ({ signal }) => api<{ items: Version[] }>(`/documents/${doc.id}/versions`, { signal }) })
  const readers = useQuery({ queryKey: ['documents', doc.id, 'downloads'], queryFn: ({ signal }) => api<{ items: Reader[]; total: number }>(`/documents/${doc.id}/downloads?size=200`, { signal }) })
  const done = () => { void client.invalidateQueries({ queryKey: ['documents'] }); onDone() }
  const save = useRecordSave({
    record: first, name: (d) => d.name, send: (body) => api<Doc>(`/documents/${doc.id}`, { method: 'PUT', body }), onSuccess: done,
    stamp: (d) => ({ revision: d.revision }), // "version" counts the files
    ...inFolder(t, 'folder', folders.options()),
  })
  const remove = useMutation({ mutationFn: () => api<void>(`/documents/${doc.id}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(doc.name, 'deleted'); done() } })
  const next = useForm()
  const [round, setRound] = useState(0) // empties the form for the next version
  const { run, part, limit, errors: fileErrors } = useUpload(`/documents/${doc.id}/versions`, (d) => { next.saved(t('platform.documents.version', { number: d.version }), 'added'); setDoc(d); setFile(undefined); setRound((n) => n + 1) })
  const errors = save.error instanceof ApiError ? save.error.fields : {}
  const replace = ({ note = '' }: Record<string, string>) => {
    const body = new FormData()
    body.append('note', note)
    if (file) body.append('file', file)
    run.mutate(body)
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 overflow-y-auto">
        <Form id="document" form={save.form} error={[save.error, remove.error]} onSubmit={({ name, description }) => save.mutate({ name, description, minRole: role, folderId: place ? Number(place) : null })} className="space-y-5 px-6 py-5">
          {save.notice}
          {save.error && <Problem error={save.error} />}{remove.isError && <Problem error={remove.error} />}
          <Field label={t('platform.documents.name')} name="name" required maxLength={100} defaultValue={first.name} error={field(errors.name)} />
          <Area label={t('platform.documents.description')} name="description" value={first.description} rows={2} />
          <RolePick value={role} onChange={setRole} member={!!doc.memberId} error={field(errors.minRole)} />
          <Pick label={t('platform.documents.folder')} value={place} onChange={setPlace} blank={t('platform.documents.top')} options={folders.options()} />
        </Form>
        <section className="space-y-3 border-t px-6 py-5">
          <h3 className="font-semibold">{t('platform.documents.versions')}</h3>
          <Await of={versions}>{({ items }) => <ul className="divide-y divide-line">{items.map((v) => (
            <li key={v.number} className="py-2">
              <p className="flex flex-wrap items-baseline justify-between gap-x-3"><a href={href(doc, false, v.number)} target="_blank" rel="noreferrer" className={link}>{t('platform.documents.version', { number: v.number })}</a><span className="text-[13px] text-muted"><Time at={v.uploadedAt} exact /> · {v.uploadedBy || t('platform.audit.system')} · {f.bytes(v.size)}</span></p>
              {v.note && <p>{v.note}</p>}<p className="break-all font-mono text-[12px] text-muted">SHA-256 {v.sha256}</p>
            </li>
          ))}</ul>}</Await>
          <details className="rounded-lg border px-4 py-3" open={run.isPending || run.isError || undefined}>
            <summary className="cursor-pointer font-medium">{t('platform.documents.newVersion')}</summary>
            <Form key={round} form={next} error={run.error} changed={!!file} onSubmit={replace} className="space-y-4 pt-4">
              {run.isError && <Problem error={run.error} />}
              <FileInput label={t('platform.documents.file')} file={file} onFile={setFile} limit={limit} error={field(fileErrors.file)} />
              <Field label={t('platform.documents.note')} name="note" maxLength={500} hint={t('platform.documents.noteHint')} error={field(fileErrors.note)} />
              {run.isPending && <Progress part={part} />}
              <Button type="submit" disabled={run.isPending}><Upload className="size-4" />{t('platform.documents.addVersion')}</Button>
            </Form>
          </details>
        </section>
        <section className="space-y-3 border-t px-6 py-5">
          <h3 className="font-semibold">{t('platform.documents.readers')}</h3>
          <Await of={readers}>{(r) => r.total === 0 ? <p className="text-muted">{t('platform.documents.noReaders')}</p> : <>
            <ul className="divide-y divide-line">{r.items.map((x) => (
              <li key={x.id} className="flex items-baseline justify-between gap-4 py-2"><span className="min-w-0">{x.name || x.username}{x.name && <span className="ml-2 text-[13px] text-muted">{x.username}</span>}</span><span className="text-right text-[13px] text-muted">{t('platform.documents.times', { count: x.times })} · <Ago at={x.last} />{x.version < doc.version && ` · ${t('platform.documents.oldVersion', { number: x.version })}`}</span></li>
            ))}</ul>{r.total > r.items.length && <p className="text-[13px] text-muted">{t('platform.queue.more', { shown: r.items.length, total: r.total })}</p>}</>}
          </Await>
        </section>
      </div>
      <footer className="flex items-center gap-2 border-t px-6 py-4">
        {confirming ? <Button kind="danger" autoFocus disabled={remove.isPending} onBlur={() => setConfirming(false)} onClick={() => remove.mutate()}>{t('platform.documents.confirmDelete')}</Button> : <Button kind="danger" onClick={() => setConfirming(true)}>{t('action.delete')}</Button>}
        <span className="ml-auto flex gap-2"><Cancel onClick={onDone} /><Button type="submit" form="document" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
      </footer>
    </div>
  )
}

/** How a conflict names the folder something is in. */
const inFolder = (t: (key: string) => string, word: 'folder' | 'parent', options: { value: string; label: string }[]) => ({
  label: (name: string) => (name === 'folderId' || name === 'parentId' ? t(`platform.documents.${word}`) : undefined),
  show: (name: string, v: unknown) => (name === 'folderId' || name === 'parentId' ? options.find((o) => o.value === String(v))?.label ?? (v ? undefined : t('platform.documents.top')) : undefined),
})

function FolderForm({ member, parent, value, onDone }: { member?: number; parent?: number; value?: Folder; onDone: (gone: boolean) => void }) {
  const { t } = useTranslation()
  const { field } = useProblem()
  const client = useQueryClient()
  const folders = useFolders(member)
  const start = value ? value.parentId : parent
  const [place, setPlace] = useState(start ? String(start) : undefined)
  const [confirming, setConfirming] = useState(false)
  const done = (gone: boolean) => { void client.invalidateQueries({ queryKey: ['documents'] }); onDone(gone) }
  const save = useRecordSave({
    record: value ?? null, name: (f) => f.name, send: (body) => api<Folder>(value ? `/document-folders/${value.id}` : '/document-folders', { method: value ? 'PUT' : 'POST', body }), onSuccess: () => done(false),
    ...inFolder(t, 'parent', folders.options()),
  })
  const remove = useMutation({ mutationFn: (all: boolean) => api<void>(`/document-folders/${value!.id}${all ? '?contents=delete' : ''}`, { method: 'DELETE' }), onSuccess: () => { save.form.saved(value!.name, 'deleted'); done(true) } })
  const errors = save.error instanceof ApiError ? save.error.fields : {}
  const full = remove.error instanceof ApiError && remove.error.code === 'folder_not_empty' ? (remove.error.details as { folders: number; documents: number }) : null
  return (
    <Form form={save.form} error={[save.error, remove.error]} onSubmit={({ name, description }) => save.mutate({ name, description, memberId: member ?? null, parentId: place ? Number(place) : null })} className="flex min-h-0 flex-1 flex-col">
      <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {save.notice}
        {save.error && <Problem error={save.error} />}
        <Field label={t('platform.documents.name')} name="name" required autoFocus maxLength={100} defaultValue={value?.name} error={field(errors.name)} />
        <Area label={t('platform.documents.description')} name="description" value={value?.description} />
        <Pick label={t('platform.documents.parent')} value={place} onChange={setPlace} blank={t('platform.documents.top')} options={folders.options(value?.id)} />
        {errors.parentId && <p className="text-[13px] text-bad">{field(errors.parentId)}</p>}
        {full ? <Notice tone="warn"><p>{t('platform.documents.folderFull', full)}</p><Button kind="danger" className="mt-3" disabled={remove.isPending} onClick={() => remove.mutate(true)}>{t('platform.documents.deleteAll')}</Button></Notice> : remove.isError && <Problem error={remove.error} />}
      </div>
      <footer className="flex items-center gap-2 border-t px-6 py-4">
        {value && (confirming ? <Button kind="danger" autoFocus disabled={remove.isPending} onBlur={() => setConfirming(false)} onClick={() => remove.mutate(false)}>{t('action.confirmDelete')}</Button> : <Button kind="danger" onClick={() => setConfirming(true)}>{t('action.delete')}</Button>)}
        <span className="ml-auto flex gap-2"><Cancel onClick={() => onDone(false)} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('action.save')}</Button></span>
      </footer>
    </Form>
  )
}
