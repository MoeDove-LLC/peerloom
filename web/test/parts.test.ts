import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'

// Pages use the shared parts instead of versions of their own.
const root = join(import.meta.dirname, '../src')
/** What a page should not have, what to use, and the files that may keep it. */
const rules: [RegExp, string, string[]][] = [
  // The last two look something up and save nothing.
  [/<form\b/, 'Form of ui/form.tsx', ['ui/form.tsx', 'pages/login.tsx', 'pages/people/door.tsx', 'app/sign-in-again.tsx', 'app/moved-on.tsx', 'pages/peering/lookup.tsx', 'pages/routing/glass.tsx']],
  [/onClick=\{[^}]*\}[^>]*>\{t\('action\.cancel'\)\}/, 'Cancel of ui/form.tsx', []],
  [/\buseBlocker\b|(?<![.\w])confirm\(|beforeunload/, 'useUnsaved or askFirst of ui/unsaved.tsx', ['ui/unsaved.tsx']],
  [/document\.title/, 'Page of ui/page.tsx', ['app/arrival.tsx']],
  [/mx-auto max-w-[67]xl/, 'Page of ui/page.tsx', ['ui/page.tsx']],
  [/\.toLocale(Date|Time)?String\(|new Intl\.(DateTimeFormat|RelativeTimeFormat)\(/, 'Time of ui/time.tsx or useFormat of lib/format.ts', ['lib/format.ts', 'pages/traffic/data.ts', 'pages/traffic/chart.tsx']],
  [/[GMT]b\/s|`[^`]*[GMT]bit\/s/, 'speed of useFormat in lib/format.ts', ['lib/format.ts']],
  [/maxLength: 2\b/, 'CountryChooser of ui/chooser.tsx', []],
  // The words of a pair are those of a member, its colours those of the exchange.
  [/<Key way=\{way\}.*flows\.way/, 'colourOf of pages/traffic/data.ts', []],
]
const files = readdirSync(root, { recursive: true, encoding: 'utf8' }).filter((f) => /\.tsx?$/.test(f))

test('pages use the shared parts', () => {
  const left = files.flatMap((f) => {
    const lines = readFileSync(join(root, f), 'utf8').split('\n')
    return rules.filter(([, , may]) => !may.includes(f)).flatMap(([not, use]) => lines.flatMap((line, i) => (not.test(line) && !/^\s*(\/\/|\*|\/\*)/.test(line) ? [`${f}:${i + 1}: use ${use}`] : [])))
  })
  assert.deepEqual(left, [])
})
// Two presses within a moment would send twice: the button is switched off only when the page is drawn again.
test('every form of its own takes one press at a time', () => {
  const looksUp = ['pages/peering/lookup.tsx', 'pages/routing/glass.tsx']
  assert.deepEqual(files.filter((f) => { const s = readFileSync(join(root, f), 'utf8'); return /<form\b/.test(s) && !looksUp.includes(f) && !/\bonce\(/.test(s) }), [])
})
// Without this call the reader is asked about input that has been saved.
test('every form says when it was saved', () => {
  const silent = files.filter((f) => { const s = readFileSync(join(root, f), 'utf8'); return /import \{[^}]*\bForm\b[^}]*\} from '@\/ui\/form'/.test(s) && !/\.saved\(|\bform\.reset\(|useRecordSave[(<]|\bform: FormHandle\b/.test(s) }) // the last is a frame for the forms of others
  assert.deepEqual(silent, [])
})
