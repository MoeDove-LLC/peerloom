import type { UseQueryResult } from '@tanstack/react-query'
import { type ReactNode, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/cn'
import { Panel, useTexts } from '@/pages/routing/kit'
import { DiffView } from '@/pages/routing/router'
import { Button } from '@/ui/button'
import { Chooser } from '@/ui/chooser'
import { Notice } from '@/ui/notice'
import { type FieldInfo, type Kind, type Preview, type Problem, places } from './data'

/** What is wrong with a template, in words first and in those of the machine after them. */
export function ProblemNotice({ problem: p }: { problem: Problem }) {
  const { t } = useTranslation()
  const raw = p.code === 'wrong' || p.code === 'bird'
  return (
    <Notice tone="bad">
      <p className="font-medium">{t(`templates.problem.${p.code}`, { name: p.name, field: `{{.${p.name}}}` })}</p>
      {p.code === 'bird' && p.name && <p>{t('templates.preview.inLines', { name: p.name })}</p>}
      {(p.line > 0 || p.at) && <p>{p.line > 0 && t('templates.preview.line', { line: p.line })}{p.line > 0 && p.at && ' · '}{p.at && t('templates.preview.at', { at: p.at })}</p>}
      {p.text && <pre className="mt-1 overflow-x-auto font-mono text-[13px]">{p.text}</pre>}
      {raw && p.detail && <p className="mt-1 text-[13px] break-words text-muted"><code className="font-mono">{p.detail}</code></p>}
    </Notice>
  )
}

export function PreviewPanel({ kind, target, blank, query: q, onCase }: { kind: Kind; target: string; blank: boolean; query: UseQueryResult<Preview>; onCase: (value: string) => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  const d = q.data
  const what = kind === 'lines' ? 'router' : kind === 'mail' ? 'member' : 'with'
  return (
    <Panel title={t('templates.preview.title')} action={<span role="status" className="text-[13px] text-muted">{q.isFetching ? t('templates.preview.working') : ''}</span>}>
      <div className="space-y-4">
        {/* Which case is shown belongs to the page and not to what gets saved. */}
        {d && d.cases.length > 0 && <div data-instant className="max-w-sm"><Chooser label={t(`templates.preview.${what}`)} items={d.cases.map((c) => ({ value: c.with, label: c.label }))} value={d.with} onChange={(v) => onCase(v ?? '')} /></div>}
        {/* The configuration of MRTG is one for all, so there is nothing to choose. */}
        {d && d.cases.length === 0 && (kind !== 'lines' || places[target]) && <p className="text-muted">{t(kind === 'lines' ? 'templates.preview.noRouter' : kind === 'mail' && target !== 'welcome' ? 'templates.preview.exampleMail' : 'templates.preview.example')}</p>}
        {q.isError && <Notice tone="bad"><p>{text.error(q.error)}</p><Button className="mt-3" onClick={() => void q.refetch()}>{t('action.retry')}</Button></Notice>}
        {!d && !q.isError && <p role="status" className="text-muted">{t('list.loading')}</p>}
        {d && <Shown value={d} kind={kind} target={target} blank={blank} />}
      </div>
    </Panel>
  )
}

function Shown({ value: d, kind, target, blank }: { value: Preview; kind: Kind; target: string; blank: boolean }) {
  const { t } = useTranslation()
  return (
    <>
      {d.problem && <ProblemNotice problem={d.problem} />}
      {d.unchecked && <Notice tone="warn">{t('templates.preview.unchecked')}</Notice>}
      {d.fault && <Notice tone="warn"><p>{t('templates.preview.fault')}</p><p className="mt-1 text-[13px] break-words text-muted"><code className="font-mono">{d.fault}</code></p></Notice>}
      {d.checked && !d.checked.error && (
        <p className="text-[13px] text-muted">{d.checked.bird ? t('templates.preview.bird', { version: d.checked.bird }) : t('templates.preview.noBird')}{d.checked.bird && d.checked.include && <> · {t('templates.preview.birdFiles')}</>}</p>
      )}
      {kind === 'mail' && d.subject && <p className="break-words"><span className="text-muted">{t('templates.subject')}{t('ports.colon')}</span> <span className="font-medium">{d.subject}</span></p>}
      {kind === 'lines' ? d.text && <Configuration value={d} hidden={places[target] ? 'masked' : 'maskedSnmp'} blank={blank} /> : d.text ? <Text label={t('templates.preview.title')} wrap={kind === 'mail'}>{d.text}</Text> : !d.problem && <p className="text-muted">{t('templates.preview.empty')}</p>}
      {d.diff && (
        <details className="group">
          <summary className="cursor-pointer font-medium">{t('templates.diff.title')} <span className="font-normal text-muted">{d.diff.added + d.diff.removed === 0 ? t('templates.diff.none') : t('templates.diff.summary', { added: d.diff.added, removed: d.diff.removed })}</span></summary>
          {d.diff.added + d.diff.removed > 0 && <div className="mt-3 space-y-2"><DiffView hunks={d.diff.hunks} />{d.diff.truncated && <p className="text-[13px] text-muted">{t('templates.diff.more')}</p>}</div>}
        </details>
      )}
    </>
  )
}

function Text({ label, wrap, children }: { label: string; wrap?: boolean; children: ReactNode }) {
  return <pre tabIndex={0} aria-label={label} className={cn('max-h-[32rem] overflow-auto rounded-lg border bg-raised/50 px-3 py-2.5 font-mono text-[13px] leading-relaxed', wrap && 'whitespace-pre-wrap break-words')}>{children}</pre>
}

const around = 12
/** A configuration with the exchange's own lines marked. Of a long one only what stands around them is drawn at first. */
function Configuration({ value: d, hidden, blank }: { value: Preview; hidden: string; blank: boolean }) {
  const { t } = useTranslation()
  const [asked, setWhole] = useState<boolean | null>(null)
  const first = useRef<HTMLElement>(null)
  const lines = d.text.split('\n')
  const whole = asked ?? lines.length <= 400
  const mine = d.marks.filter((m) => m.mine)
  const parts: { from: number; to: number; mark?: 'mine' | 'other' }[] = []
  let at = 1
  const plain = (to: number) => { if (to >= at) parts.push({ from: at, to }); at = Math.max(at, to + 1) }
  const drawn = whole ? d.marks : mine.slice(0, 20)
  for (const [i, m] of drawn.entries()) {
    if (!whole && m.from - around > at) { parts.push({ from: at, to: m.from - around - 1, mark: undefined }); at = m.from - around }
    plain(m.from - 1)
    parts.push({ from: m.from, to: m.to, mark: m.mine ? 'mine' : 'other' })
    at = m.to + 1
    if (!whole) plain(Math.min(m.to + around, (drawn[i + 1]?.from ?? lines.length + 1) - 1)) // not into the next mark, or its lines show twice
  }
  if (at <= lines.length) parts.push({ from: at, to: lines.length })
  // The gaps are the unmarked parts that are too long to be the surroundings of a mark.
  const gap = (p: { from: number; to: number; mark?: string }) => !whole && !p.mark && p.to - p.from + 1 > 2 * around + 1
  const top = mine[0]?.from
  useEffect(() => {
    const el = first.current
    const box = el?.closest('pre')
    if (el && box) box.scrollTop = Math.max(0, el.offsetTop - box.offsetTop - 60)
  }, [top, whole])
  let seen = false
  return (
    <div className="space-y-2">
      {mine.length === 0 && !d.problem && !blank && <Notice>{t('templates.preview.absent')}</Notice>}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-[13px] text-muted">{t(`templates.preview.${hidden}`)}</p>
        {(lines.length > 400 || asked !== null) && <Button onClick={() => setWhole(!whole)}>{t(whole ? 'templates.preview.mine' : 'templates.preview.whole')}</Button>}
      </div>
      <Text label={t('templates.preview.title')}>
        {parts.map((p) => {
          if (gap(p)) return <span key={p.from} className="block border-y border-dashed py-1 text-muted select-none">{t('templates.preview.skipped', { count: p.to - p.from + 1 })}</span>
          const words = `${lines.slice(p.from - 1, p.to).join('\n')}\n`
          if (!p.mark) return <span key={p.from}>{words}</span>
          const here = p.mark === 'mine' && !seen
          if (here) seen = true
          return <mark key={p.from} ref={here ? first : undefined} className={cn('block border-l-4 pl-2 text-ink', p.mark === 'mine' ? 'border-brand bg-brand-soft' : 'border-line bg-raised')}>{words}</mark>
        })}
      </Text>
    </div>
  )
}

/** The names a template can use. path is the group they are in, seen from here. */
export function Fields({ fields, onInsert }: { fields: FieldInfo[]; onInsert: (text: string) => void }) {
  const { t } = useTranslation()
  const outside = fields.find((f) => f.kind !== 'list')
  return (
    <Panel title={t('templates.fields.title')} hint={t('templates.fields.hint')}>
      <FieldList fields={fields} path="" onInsert={onInsert} />
      {outside && fields.some((f) => f.kind === 'list') && <p className="mt-3 text-[13px] text-muted">{t('templates.fields.outside', { example: `{{$.${outside.name}${outside.kind === 'group' ? `.${outside.fields?.[0]?.name}` : ''}}}` })}</p>}
    </Panel>
  )
}
function FieldList({ fields, path, onInsert }: { fields: FieldInfo[]; path: string; onInsert: (text: string) => void }) {
  const { t } = useTranslation()
  return (
    <ul className="space-y-2">
      {fields.map((f) => {
        const name = `${path}.${f.name}`
        const snippet = f.kind === 'list' ? `{{range ${name}}}\n{{end}}` : f.kind === 'switch' ? `{{if ${name}}}{{end}}` : `{{${name}}}`
        const example = f.kind === 'switch' ? t(f.example === 'true' ? 'templates.fields.yes' : 'templates.fields.no') : f.kind === 'list' ? t('templates.fields.list') : f.example || t('templates.fields.none')
        return (
          <li key={f.name}>
            <div className="flex flex-wrap items-baseline gap-x-2">
              {f.kind === 'group' ? <span className="font-mono text-[13px] font-medium">{name}</span>
                : <button type="button" aria-label={t('templates.fields.insert', { name })} onClick={() => onInsert(snippet)} className="cursor-pointer font-mono text-[13px] font-medium text-brand hover:underline">{name}</button>}
              {f.kind !== 'group' && <span className="min-w-0 text-[13px] break-all text-muted">{example}</span>}
            </div>
            <p className="text-[13px] text-muted">{t(`templates.field.${f.name}`)}</p>
            {f.fields && f.fields.length > 0 && (f.kind === 'group'
              ? <div className="mt-1.5 border-l pl-3"><FieldList fields={f.fields} path={name} onInsert={onInsert} /></div>
              : <details className="mt-1"><summary className="cursor-pointer text-[13px]">{t('templates.fields.each', { name })}</summary><div className="mt-1.5 border-l pl-3"><FieldList fields={f.fields} path="" onInsert={onInsert} /></div></details>)}
          </li>
        )
      })}
    </ul>
  )
}

const samples = [['{{.Name}}', 'value'], ['{{if .Name}}…{{else}}…{{end}}', 'if'], ['{{range .List}}…{{end}}', 'range'], ['{{/* … */}}', 'comment'], ['{{- .Name -}}', 'trim']] as const
export function Language({ functions }: { functions: Preview['functions'] }) {
  const { t } = useTranslation()
  const rows = (list: (readonly [string, string])[]) => <dl className="space-y-2">{list.map(([use, about]) => <div key={use}><dt className="font-mono text-[13px] break-all">{use}</dt><dd className="text-[13px] text-muted">{about}</dd></div>)}</dl>
  return (
    <Panel title={t('templates.language.title')}>
      {rows(samples.map(([use, key]) => [use, t(`templates.language.${key}`)] as const))}
      <details className="mt-3"><summary className="cursor-pointer font-medium">{t('templates.functions')}</summary><div className="mt-2">{rows(functions.map((f) => [f.use, t(`templates.function.${f.name}`)] as const))}</div></details>
    </Panel>
  )
}
