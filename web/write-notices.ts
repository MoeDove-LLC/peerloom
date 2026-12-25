// Writes ../THIRD-PARTY-NOTICES: the licences of everything that is part of the
// built program. After a library was added, removed or updated, in web:
// node write-notices.ts
import { execFileSync } from 'node:child_process'
import { readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { type Rolldown, build } from 'vite'
import { delivered, file } from './notices.ts'

type Part = { name: string; source: string; text: string }
const root = join(import.meta.dirname, '..')
const licence = /^(licen[cs]e|copying|notice)/i

// Files that are about something the program does not contain.
const besides: Record<string, RegExp> = {
  'modernc.org/sqlite': /3RD-PARTY|SQLITE_VEC/, // its tests and an extension; what it is built from is listed here by itself
  'modernc.org/memory': /LOGO/,
}
// Licences that go together with version 2 of the GPL. The Apache License does
// not, nor does a BSD licence that asks for a line in advertising.
const kinds: [string, RegExp][] = [
  ['MPL-2.0', /Mozilla Public License/], ['OFL-1.1', /SIL OPEN FONT LICENSE/], ['BSD', /Redistribution and use in source and binary forms/],
  ['MIT', /Permission is hereby granted, free of charge/], ['ISC', /Permission to use, copy, modify, and(\/or)? distribute/], ['public domain', /Public Domain/],
]
const refused = /Apache License|GNU (Lesser|Affero|Library)|All advertising materials/i

function texts(name: string, dir: string) {
  const files = readdirSync(dir).filter((f) => licence.test(f) && !besides[name]?.test(f)).sort()
  if (files.length === 0) throw new Error(`${name} has no licence file in ${dir}`)
  // Vite lists after its own licence what its command line tool contains.
  return files.map((f) => readFileSync(join(dir, f), 'utf8').replace(/\r/g, '').split('\n# Licenses of bundled dependencies')[0]!.trim()).join('\n\n')
}

/** The modules in the program for Linux, as "path version directory". */
function goModules(): Part[] {
  const run = (...args: string[]) => execFileSync('go', args, { cwd: root, encoding: 'utf8', env: { ...process.env, GOOS: 'linux', CGO_ENABLED: '0' } }).trim()
  const lines = run('list', '-deps', '-f', '{{with .Module}}{{if .Version}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}', './cmd/peerloom').split('\n').filter(Boolean)
  return [
    { name: 'Go, its runtime and standard library', source: 'https://go.dev/dl/', text: texts('go', run('env', 'GOROOT')) },
    ...[...new Set(lines)].sort().map((l) => {
      const [path = '', version = '', dir = ''] = l.split(' ')
      return { name: `${path} ${version}`, source: `https://proxy.golang.org/${path.replace(/[A-Z]/g, (c) => `!${c.toLowerCase()}`)}/@v/${version}.zip`, text: texts(path, dir) }
    }),
  ]
}

const fonts = (): Part[] => [['Noto Sans', 'OFL-NotoSans.txt', 'noto-sans'], ['Noto Sans SC', 'OFL-NotoSansSC.txt', 'noto-sans-sc']].map(([name, text, npm]) =>
  ({ name: `${name}, font in letters of authority`, source: `https://www.npmjs.com/package/@expo-google-fonts/${npm}`, text: readFileSync(join(root, 'internal/loa/font', text!), 'utf8').trim() }))

const modules = new Set<string>()
const collect = { name: 'collect', enforce: 'pre' as const, generateBundle: (_: unknown, bundle: Rolldown.OutputBundle) => { for (const f of Object.values(bundle)) if (f.type === 'chunk') f.moduleIds.forEach((m) => modules.add(m)) } }
// The build itself may stop at the file, which is still the old one.
await build({ logLevel: 'silent', build: { write: false }, plugins: [collect] }).catch((e: unknown) => { if (modules.size === 0) throw e })
const web = [...delivered(modules)].map(([name, dir]) => { const at = name.lastIndexOf(' '); return { name, source: `https://www.npmjs.com/package/${name.slice(0, at)}/v/${name.slice(at + 1)}`, text: texts(name.slice(0, at), dir) } })
const blocks: { parts: Part[]; text: string; kind: string }[] = []
for (const p of [...goModules(), ...fonts(), ...web]) {
  const all = kinds.filter(([, r]) => r.test(p.text)).map(([k]) => k)
  const found = all[0] === 'MPL-2.0' || all[0] === 'OFL-1.1' ? [all[0]] : all // these two quote words of others
  if (found.length === 0) throw new Error(`the licence of ${p.name} is not known here. Look whether it goes together with version 2 of the GPL`)
  if (!found.includes('MPL-2.0') && refused.test(p.text)) throw new Error(`the licence of ${p.name} does not go together with version 2 of the GPL`)
  const same = blocks.find((b) => b.text === p.text)
  if (same) same.parts.push(p)
  else blocks.push({ parts: [p], text: p.text, kind: found.join(', ') })
}
const line = '='.repeat(78)
writeFileSync(file, `Peerloom contains the parts named below. Each has a licence of its own, which
follows the names. Peerloom itself is under the GNU General Public License,
version 2 only. Made by web/write-notices.ts.

${blocks.map((b) => `${line}

${b.parts.map((p) => `  ${p.name}\n    ${p.source}`).join('\n')}

Licence: ${b.kind}

${b.text}
`).join('\n')}`)
console.log(`${blocks.length} licences for ${blocks.reduce((n, b) => n + b.parts.length, 0)} parts`)
