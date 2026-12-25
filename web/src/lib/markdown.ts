// Reads the Markdown of the pages that an exchange writes itself. The result is
// a tree that pages/content/markdown.tsx draws as React elements, so nothing in
// a text can become HTML. Works in one pass over the text: the preview runs it
// at every key.

export type Inline = string | { t: 'strong' | 'em'; of: Inline[] } | { t: 'code'; text: string } | { t: 'link'; to: string; of: Inline[] } | { t: 'image'; name: string; alt: string } | { t: 'br' }
export type Block =
  | { t: 'heading'; level: number; of: Inline[] } | { t: 'text'; of: Inline[] } | { t: 'code'; text: string } | { t: 'list'; start: number | null; items: Block[][] }
  | { t: 'table'; align: ('left' | 'right' | 'center' | undefined)[]; head: Inline[][]; rows: Inline[][][] }

const DEEPEST = 6
const MARKS = 20 // of emphasis open at a time, so that no text is nested deeper than a browser can draw
const bullet = /^( {0,3})([-*+]|\d{1,9}[.)])( +|$)/
const fence = /^ {0,3}(`{3,}|~{3,})/
const heading = /^ {0,3}(#{1,6})(?= |$)/
const blank = (line: string) => line.trim() === ''
const indent = (line: string) => line.length - line.trimStart().length

export const parse = (text: string): Block[] => blocks(text.replace(/\r\n?/g, '\n').replaceAll('\t', '    ').split('\n'), 0)

function blocks(lines: string[], depth: number): Block[] {
  const out: Block[] = []
  for (let i = 0; i < lines.length;) {
    const line = lines[i]!
    if (blank(line)) { i++; continue }
    const mark = fence.exec(line)?.[1]
    if (mark) {
      const code: string[] = []
      const end = (l: string) => { const s = l.trim(); return s.length >= mark.length && s === mark[0]!.repeat(s.length) }
      for (i++; i < lines.length && !end(lines[i]!); i++) code.push(lines[i]!)
      i++
      out.push({ t: 'code', text: code.join('\n') })
      continue
    }
    const level = heading.exec(line)
    if (level) {
      let title = line.slice(level[0].length).trim()
      const bare = trimEnd(title, '#')
      if (bare === '' || bare.endsWith(' ')) title = bare.trimEnd() // the closing row of "## Title ##"
      out.push({ t: 'heading', level: level[1]!.length, of: inline(title) })
      i++
      continue
    }
    const align = line.includes('|') ? columns(lines[i + 1]) : null
    if (align && cells(line).length === align.length) {
      // A row that is short stays so: a wide head above many rows would make millions of cells.
      const fit = (l: string) => cells(l).slice(0, align.length).map((c) => inline(c))
      const head = fit(line)
      const rows: Inline[][][] = []
      for (i += 2; i < lines.length && lines[i]!.includes('|'); i++) rows.push(fit(lines[i]!))
      out.push({ t: 'table', align, head, rows })
      continue
    }
    const item = depth < DEEPEST ? bullet.exec(line) : null
    if (item) {
      const kind = (m: RegExpExecArray | null) => m && (/\d/.test(m[2]!) ? m[2]!.at(-1) : m[2])
      const items: Block[][] = []
      let m: RegExpExecArray | null = item
      while (i < lines.length && m && kind(m) === kind(item)) {
        const inner = m[1]!.length + m[2]!.length + Math.min(m[3]!.length || 1, 4)
        const own = [lines[i]!.slice(inner)]
        for (i++; i < lines.length; i++) {
          const next = lines[i]!
          // Two spaces are enough to go on inside an item, whatever its number takes.
          if (blank(next)) { if (i + 1 >= lines.length || indent(lines[i + 1]!) < 2) break; own.push('') }
          else if (indent(next) >= 2) own.push(next.slice(Math.min(indent(next), inner)))
          else if (bullet.test(next) || starts(next) || blank(own.at(-1)!)) break
          else own.push(next) // a line of the same paragraph
        }
        items.push(blocks(own, depth + 1))
        let k = i
        while (k < lines.length && blank(lines[k]!)) k++
        m = k < lines.length ? bullet.exec(lines[k]!) : null
        if (m && kind(m) === kind(item)) i = k
      }
      out.push({ t: 'list', start: /\d/.test(item[2]!) ? Number.parseInt(item[2]!) : null, items })
      continue
    }
    const words = [line]
    // A year at the beginning of a line is no list.
    for (i++; i < lines.length && !blank(lines[i]!) && !starts(lines[i]!) && !(depth < DEEPEST && /^ {0,3}([-*+]|1[.)]) /.test(lines[i]!)); i++) words.push(lines[i]!)
    out.push({ t: 'text', of: inline(words.map((w, k) => (k < words.length - 1 ? w.trimStart() : w.trim())).join('\n')) })
  }
  return out
}

const starts = (line: string) => fence.test(line) || heading.test(line)
const trimEnd = (s: string, c: string) => { let n = s.length; while (n > 0 && s[n - 1] === c) n--; return s.slice(0, n) }

/** The cells of a table row. "\|" is a character of a cell. */
function cells(line: string): string[] {
  const s = line.trim()
  const out: string[] = []
  let from = s.startsWith('|') ? 1 : 0
  for (let i = from; i < s.length; i++) {
    if (s[i] === '\\') i++
    else if (s[i] === '|') { out.push(s.slice(from, i)); from = i + 1 }
  }
  if (from < s.length) out.push(s.slice(from))
  return out.map((c) => c.trim().replaceAll('\\|', '|'))
}
/** How the columns are aligned, when this is the row of dashes below the head. */
function columns(line = '') {
  if (!line.includes('-')) return null
  const all = cells(line)
  return all.every((c) => /^:?-+:?$/.test(c)) ? all.map((c) => (c.endsWith(':') ? (c.startsWith(':') ? 'center' : 'right') : c.startsWith(':') ? 'left' : undefined)) : null
}

const punctuation = /[!-/:-@[-`{-~]/
const wide = /[\u2E80-\u9FFF\uF900-\uFAFF\uFF00-\uFFEF]/
/** Whether a character continues a word. Chinese has no gaps, so there every character is a word of its own. */
const inWord = (c = ' ') => /[\p{L}\p{N}_]/u.test(c) && !wide.test(c)
const target = /\((?:<([^<>\n]{0,2000})>|([^\s()]{0,2000}(?:\([^\s()]{0,2000}\)[^\s()]{0,2000}){0,9}))(?: +"[^"\n]{0,2000}")? *\)/y
const written = /https?:\/\/[^\s<>"'`|\\\u0080-\uFFFF]{1,2000}/iy
const angled = /<((?:https?:\/\/|mailto:)[^\s<>]{1,2000}|[^\s<>@]{1,64}@[^\s<>@]{1,255})>/iy
const at = (re: RegExp, s: string, i: number) => { re.lastIndex = i; return re.exec(s) }

/** inside: a link holds no other link, and a picture neither, so a text cannot go into itself for ever. */
function inline(s: string, inside?: 'link' | 'image'): Inline[] {
  const out: Inline[] = []
  const open: { mark: string; at: number }[] = [] // emphasis that has begun. Its mark stands in out as a text
  const never = new Set<number>() // lengths of rows of backticks that do not come again
  const ends = inside === 'image' ? new Map<number, number>() : brackets(s)
  const say = (text: string) => { if (typeof out.at(-1) === 'string' && open.at(-1)?.at !== out.length - 1) out[out.length - 1] += text; else out.push(text) }
  for (let i = 0; i < s.length;) {
    const c = s[i]!
    if (c === '\\' && i + 1 < s.length && (punctuation.test(s[i + 1]!) || s[i + 1] === '\n')) {
      if (s[i + 1] === '\n') out.push({ t: 'br' }); else say(s[i + 1]!)
      i += 2
      continue
    }
    if (c === '\n') {
      const last = out.at(-1)
      const hard = s.endsWith('  ', i)
      if (typeof last === 'string' && open.at(-1)?.at !== out.length - 1) out[out.length - 1] = last.trimEnd()
      // Chinese has no spaces between its words, so a line that ends there leaves none.
      if (hard) out.push({ t: 'br' }); else if (!(wide.test(s[i - 1] ?? '') && wide.test(s[i + 1] ?? ''))) say(' ')
      i++
      continue
    }
    if (c === '`') {
      let n = 1
      while (s[i + n] === '`') n++
      let end = -1
      for (let k = i + n; !never.has(n) && k < s.length && end < 0;) {
        k = s.indexOf('`', k)
        if (k < 0) break
        let m = 1
        while (s[k + m] === '`') m++
        if (m === n) end = k
        k += m
      }
      if (end < 0) { never.add(n); say('`'.repeat(n)); i += n; continue }
      const text = s.slice(i + n, end).replaceAll('\n', ' ')
      out.push({ t: 'code', text: /^ .*[^ ].* $/.test(text) ? text.slice(1, -1) : text })
      i = end + n
      continue
    }
    const image = c === '!' && s[i + 1] === '['
    if (image || c === '[') {
      const from = i + (image ? 2 : 1)
      const end = ends.get(from - 1)
      const to = end !== undefined && (image || !inside) ? at(target, s, end + 1) : null
      if (end !== undefined && to) {
        const place = to[1] ?? to[2] ?? ''
        out.push(image ? { t: 'image', name: place, alt: plain(inline(s.slice(from, end), 'image')) } : { t: 'link', to: place, of: inline(s.slice(from, end), 'link') })
        i = end + 1 + to[0].length
        continue
      }
      say(s.slice(i, from))
      i = from
      continue
    }
    if (c === '<') {
      const m = inside ? null : at(angled, s, i)
      if (m) { const mail = !/^(https?|mailto):/i.test(m[1]!); out.push({ t: 'link', to: (mail ? 'mailto:' : '') + m[1]!, of: [m[1]!.replace(/^mailto:/i, '')] }); i += m[0].length; continue }
    }
    if ((c === 'h' || c === 'H') && !inside && !inWord(s[i - 1])) {
      const m = at(written, s, i)
      if (m) {
        let url = m[0]
        // What ends a sentence or an emphasis is no part of the address.
        while (/[.,;:!?*_\])]$/.test(url) && !(url.endsWith(')') && url.includes('('))) url = url.slice(0, -1)
        out.push({ t: 'link', to: url, of: [url] })
        i += url.length
        continue
      }
    }
    if (c === '*' || c === '_') {
      let run = 1
      while (run < 4 && s[i + run] === c) run++
      const size = run >= 3 && open.at(-1)?.mark === c ? 1 : Math.min(2, run)
      const mark = c.repeat(size)
      const before = s[i - 1] ?? ' ', after = s[i + size] ?? ' '
      const joins = (x?: string) => c === '_' && inWord(x) // as in snake_case
      if (!/\s/.test(before) && !joins(s[i + run])) {
        const k = open.findLastIndex((x) => x.mark === mark)
        const begun = open[k]
        if (begun && begun.at < out.length - 1) {
          open.length = k
          const of = join(out.splice(begun.at + 1))
          out[begun.at] = { t: size === 2 ? 'strong' : 'em', of }
          i += size
          continue
        }
      }
      if (!/\s/.test(after) && !joins(before)) {
        if (open.length === MARKS) open.shift()
        open.push({ mark, at: out.length })
        out.push(mark)
      } else say(mark)
      i += size
      continue
    }
    let end = i + 1
    while (end < s.length && !/[\\\n`![<hH*_]/.test(s[end]!)) end++
    say(s.slice(i, end))
    i = end
  }
  return join(out)
}

/** Neighbouring texts as one: marks that belong to nothing are ordinary characters. */
function join(list: Inline[]): Inline[] {
  const out: Inline[] = []
  for (const x of list) if (typeof x === 'string' && typeof out.at(-1) === 'string') out[out.length - 1] += x; else out.push(x)
  return out
}

/** Which bracket ends the one that begins at a place. */
function brackets(s: string) {
  const ends = new Map<number, number>()
  const open: number[] = []
  for (let i = 0; i < s.length; i++) {
    if (s[i] === '\\') i++
    else if (s[i] === '[') open.push(i)
    else if (s[i] === ']') { const from = open.pop(); if (from !== undefined) ends.set(from, i) }
  }
  return ends
}

/** The words without their looks, for the text that stands for a picture. */
export const plain = (list: Inline[]): string => list.map((x) => (typeof x === 'string' ? x : x.t === 'br' ? ' ' : x.t === 'image' ? x.alt : x.t === 'code' ? x.text : plain(x.of))).join('')

/** Where a link leads: only to websites, mail and pages of this site. null for anything else, such as "javascript:". */
export function destination(to: string): { href: string; inside: boolean } | null {
  if (/^mailto:[^\s]+$/i.test(to)) return { href: to, inside: false }
  if (!/^(https?:\/\/|\/(?![/\\]))/i.test(to) || !URL.canParse(to, 'http://here.invalid')) return null
  const url = new URL(to, 'http://here.invalid')
  if (!to.startsWith('/')) return { href: url.href, inside: false }
  // "/.//evil.example" becomes "//evil.example", which is another website.
  return url.host === 'here.invalid' && !url.pathname.startsWith('//') ? { href: url.pathname + url.search + url.hash, inside: true } : null
}
