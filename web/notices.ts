// The licences of what is delivered are in ../THIRD-PARTY-NOTICES, which the
// program shows. write-notices.ts makes that file, and the build compares it.
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import type { Plugin } from 'vite'

export const file = join(import.meta.dirname, '../THIRD-PARTY-NOTICES')

/** The packages whose code is in the files that were built, as "name version". */
export function delivered(modules: Iterable<string>): Map<string, string> {
  // The styles come from Tailwind, and the two tools add a few lines of their own.
  const names = new Set(['tailwindcss', 'vite', 'rolldown'])
  for (const id of modules) {
    const name = /.*\/node_modules\/((?:@[^/]+\/)?[^/]+)/.exec(id)?.[1]
    if (name) names.add(name)
  }
  const out = new Map<string, string>()
  for (const name of [...names].sort()) {
    const dir = join(import.meta.dirname, 'node_modules', name)
    out.set(`${name} ${(JSON.parse(readFileSync(join(dir, 'package.json'), 'utf8')) as { version: string }).version}`, dir)
  }
  return out
}

/** Fails the build when the file does not name a package that is in it. */
export function notices(): Plugin {
  return {
    name: 'peerloom-notices',
    generateBundle(_, bundle) {
      const known = readFileSync(file, 'utf8').split('\n')
      const missing = [...delivered(Object.values(bundle).flatMap((f) => (f.type === 'chunk' ? f.moduleIds : []))).keys()].filter((name) => !known.includes(`  ${name}`))
      if (missing.length > 0) this.error(`THIRD-PARTY-NOTICES does not name ${missing.join(', ')}. Run "node write-notices.ts" in web`)
    },
  }
}
