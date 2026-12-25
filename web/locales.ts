import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import type { Plugin } from 'vite'
import { misnamed } from './glossary.ts'

type Texts = { [key: string]: string | Texts }
const languages = ['en', 'zh'] as const
const dir = join(import.meta.dirname, 'src/locales')

/** Joins the shared texts of a language with those of every module. */
function merge(language: string) {
  const parts = readdirSync(join(dir, 'parts')).filter((f) => f.endsWith(`.${language}.json`)).sort().map((f) => join(dir, 'parts', f))
  const files = [join(dir, `${language}.json`), ...parts]
  const texts: Texts = {}
  for (const file of files) {
    for (const [key, value] of Object.entries(JSON.parse(readFileSync(file, 'utf8')) as Texts)) {
      if (key in texts) throw new Error(`${file}: "${key}" belongs to another file`)
      texts[key] = value
    }
  }
  return { files, texts }
}

/** Every text by its full key, with the values it expects filled in. */
function flatten(texts: Texts, prefix = '', out = new Map<string, string>()) {
  for (const [key, value] of Object.entries(texts)) {
    if (typeof value === 'object') flatten(value, `${prefix}${key}.`, out)
    else out.set(prefix + key, value)
  }
  return out
}
const slots = (text: string) => [...new Set(text.match(/\{\{\s*\w+/g)?.map((s) => s.replace(/\W/g, '')))].sort().join(', ')

/** What keeps the two languages from saying the same, one line each. */
export function differences(): string[] {
  const [en, zh] = languages.map((l) => flatten(merge(l).texts)) as [Map<string, string>, Map<string, string>]
  return [
    ...[...en.keys()].filter((k) => !zh.has(k)).map((k) => `only in English: ${k}`),
    ...[...zh.keys()].filter((k) => !en.has(k)).map((k) => `only in Chinese: ${k}`),
    // English writes "one port" where Chinese keeps the number.
    ...[...en].filter(([k, v]) => zh.has(k) && !k.endsWith('_one') && slots(v) !== slots(zh.get(k)!)).map(([k, v]) => `different values in ${k}: ${slots(v) || 'none'} / ${slots(zh.get(k)!) || 'none'}`),
    ...[...en].filter(([k, v]) => zh.has(k) && (v === '') !== (zh.get(k) === '')).map(([k]) => `empty in one language: ${k}`),
  ]
}

/** Texts that call something by a name outside the glossary, one line each. */
export const wrongWords = () => languages.flatMap((l) => misnamed(l, flatten(merge(l).texts)))

/** Everything the interface says in a language. */
export const saidIn = (language: (typeof languages)[number]) => [...flatten(merge(language).texts).values()]

/** Serves virtual:texts/en and virtual:texts/zh. The build fails when they differ, and when a text uses a word that glossary.ts replaces. */
export function locales(): Plugin {
  const id = /^\0virtual:texts\/(en|zh)$/
  return {
    name: 'peerloom-texts',
    buildStart() {
      const found = differences()
      if (found.length > 0) this.error(`The texts of the two languages differ:\n${found.join('\n')}`)
      const words = wrongWords()
      if (words.length > 0) this.error(`${words.length} texts use a word outside the glossary (web/glossary.ts):\n${words.join('\n')}`)
    },
    resolveId: (source) => (id.test(`\0${source}`) ? `\0${source}` : undefined),
    load(module) {
      const language = id.exec(module)?.[1]
      if (!language) return
      const { files, texts } = merge(language)
      for (const f of files) this.addWatchFile(f)
      return `export default JSON.parse(${JSON.stringify(JSON.stringify(texts))})`
    },
  }
}
