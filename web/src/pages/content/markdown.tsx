import { Fragment, type ReactNode, useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { pages } from '@/app/pages'
import { cn } from '@/lib/cn'
import { type Block, type Inline, destination, parse } from '@/lib/markdown'
import type { PageFile } from '@/pages/content/data'
import { PageLink } from '@/ui/link'

/** Whether an address is a page of this interface. The others are files and links of the older system, which only the server knows. */
const isPage = (href: string) => {
  const at = href.replace(/[?#].*/, '').split('/')
  return pages.some((p) => { const own = p.path.split('/'); return own.length === at.length && own.every((s, i) => s.startsWith('$') || s === at[i]) })
}
const link = 'text-brand underline underline-offset-2'
const sizes = ['text-xl font-semibold', 'text-lg font-semibold', 'text-base font-semibold', 'font-semibold', 'font-semibold', 'font-semibold']

/**
 * Draws the text of a page that the exchange has written: only elements made
 * here, never HTML from the text. Pictures are the files of the page at. draft
 * shows what readers would not see: links and pictures that lead nowhere.
 */
export function Markdown({ text, at, files, draft }: { text: string; at: string; files: PageFile[]; draft?: boolean }) {
  const { t } = useTranslation()
  const tree = useMemo(() => parse(text), [text])
  const wrong = (what: string, why: string, node: ReactNode) => (draft ? <span className="rounded bg-bad/10 text-bad">{node} ({t(why, { name: what })})</span> : node)
  const words = (list: Inline[]): ReactNode => list.map((x, i) => <Fragment key={i}>{word(x)}</Fragment>)
  const word = (x: Inline): ReactNode => {
    if (typeof x === 'string') return x
    switch (x.t) {
      case 'strong': return <strong className="font-semibold">{words(x.of)}</strong>
      case 'em': return <em>{words(x.of)}</em>
      case 'code': return <code className="rounded bg-raised px-1 py-0.5 font-mono text-[0.92em] wrap-anywhere">{x.text}</code>
      case 'br': return <br />
      case 'link': {
        const to = destination(x.to)
        if (!to) return wrong(x.to, 'content.page.badLink', words(x.of))
        if (!to.inside) return <a href={to.href} className={cn(link, 'wrap-anywhere')} {...(to.href.startsWith('mailto:') ? {} : { target: '_blank', rel: 'noreferrer noopener' })}>{words(x.of)}</a>
        return isPage(to.href) ? <PageLink to={to.href} className={link}>{words(x.of)}</PageLink> : <a href={to.href} className={link}>{words(x.of)}</a>
      }
      case 'image': {
        const file = files.find((f) => f.name.toLowerCase() === x.name.toLowerCase())
        return file ? <img src={`/api/pages/${encodeURIComponent(at)}/files/${encodeURIComponent(file.name)}`} alt={x.alt} className="inline-block h-auto max-w-full rounded-lg" /> : wrong(x.name, 'content.page.badPicture', x.alt)
      }
    }
  }
  // The title of the page is above it, whatever size the text begins with.
  const top = Math.min(...tree.map((b) => (b.t === 'heading' ? b.level : 6)))
  const block = (b: Block): ReactNode => {
    switch (b.t) {
      case 'heading': { const H = `h${Math.min(6, 2 + Math.max(0, b.level - top))}` as 'h2'; return <H className={cn('pt-2 wrap-anywhere first:pt-0', sizes[b.level - 1])}>{words(b.of)}</H> }
      case 'text': return <p className="wrap-anywhere">{words(b.of)}</p>
      case 'code': return <pre tabIndex={0} className="overflow-x-auto rounded-lg border bg-raised px-4 py-3 font-mono text-[13px]"><code>{b.text}</code></pre>
      case 'list': {
        const items = b.items.map((item, i) => <li key={i} className="space-y-2 pl-1">{item.map((x, k) => <Fragment key={k}>{block(x)}</Fragment>)}</li>)
        return b.start === null ? <ul className="list-disc space-y-1 pl-6">{items}</ul> : <ol start={b.start} className="list-decimal space-y-1 pl-6">{items}</ol>
      }
      case 'table': {
        const cell = (i: number) => cn('px-3 py-2 align-top', { left: 'text-left', center: 'text-center', right: 'text-right' }[b.align[i] ?? 'left'])
        return (
          <div tabIndex={0} className="overflow-x-auto rounded-lg border"><table className="w-full">
            <thead className="border-b bg-raised"><tr>{b.head.map((c, i) => <th key={i} scope="col" className={cn(cell(i), 'font-medium')}>{words(c)}</th>)}</tr></thead>
            <tbody className="divide-y divide-line">{b.rows.map((r, i) => <tr key={i}>{r.map((c, k) => <td key={k} className={cell(k)}>{words(c)}</td>)}{r.length < b.align.length && <td colSpan={b.align.length - r.length} />}</tr>)}</tbody>
          </table></div>
        )
      }
    }
  }
  return <div className="space-y-4 text-[15px] leading-relaxed">{tree.map((b, i) => <Fragment key={i}>{block(b)}</Fragment>)}</div>
}

/** What can be written, beside what comes of it. */
export function MarkdownHelp({ lines }: { lines: string[] }) {
  const { t } = useTranslation()
  return (
    <details><summary className="cursor-pointer text-[13px] text-brand">{t('content.help.open')}</summary>
      <dl className="mt-2 grid grid-cols-[1fr_1.4fr] gap-x-4 gap-y-2 text-[13px]">{lines.map((k) => <div key={k} className="contents"><dt>{t(`content.help.${k}`)}</dt><dd className="font-mono whitespace-pre-wrap wrap-anywhere">{t(`content.help.${k}Text`)}</dd></div>)}</dl>
    </details>
  )
}
