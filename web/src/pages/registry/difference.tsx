import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/cn'
import type { Line } from '@/pages/registry/kit'
import { Button } from '@/ui/button'

const AROUND = 2 // equal lines that stay in view beside a change
const looks = { '+': ['+', 'bg-good/10', 'registry.diff.added'], '-': ['−', 'bg-bad/10', 'registry.diff.removed'], '=': ['', 'text-muted', ''] } as const

/** What a new text changes, line by line. Long runs of equal lines are folded. */
export function Difference({ lines, label }: { lines: Line[]; label: string }) {
  const { t } = useTranslation()
  const [all, setAll] = useState(false)
  const near = lines.map((_, i) => lines.slice(Math.max(0, i - AROUND), i + AROUND + 1).some((l) => l.op !== '='))
  const hidden = near.filter((n) => !n).length
  const rows: { line?: Line; folded?: number; key: number }[] = []
  lines.forEach((line, key) => {
    const last = rows.at(-1)
    if (all || near[key]) rows.push({ line, key })
    else if (last?.folded) last.folded++
    else rows.push({ folded: 1, key })
  })
  const count = (op: Line['op']) => lines.filter((l) => l.op === op).length
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-[13px] text-muted">{t('registry.diff.counts', { added: count('+'), removed: count('-') })}</p>
        {hidden > 0 && <Button kind="quiet" aria-pressed={all} onClick={() => setAll(!all)}>{t(all ? 'registry.diff.less' : 'registry.diff.all')}</Button>}
      </div>
      <div tabIndex={0} role="region" aria-label={label} className="max-h-[28rem] overflow-auto rounded-lg border">
        <ol className="w-max min-w-full py-1 font-mono text-[13px] leading-relaxed">{rows.map(({ line, folded, key }) => {
          if (!line) return <li key={key} className="border-y bg-raised px-3 py-0.5 font-sans text-muted">{t('registry.diff.equal', { count: folded })}</li>
          const [sign, look, say] = looks[line.op]
          return <li key={key} className={cn('flex whitespace-pre px-3', look)}><span aria-hidden className="w-5 shrink-0 select-none font-semibold">{sign}</span>{say && <span className="sr-only">{t(say)} </span>}{line.text}</li>
        })}</ol>
      </div>
    </div>
  )
}
