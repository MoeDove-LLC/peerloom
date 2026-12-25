import assert from 'node:assert/strict'
import { test } from 'node:test'
import { type Block, type Inline, destination, parse } from '../src/lib/markdown.ts'

// A short form to compare with: tags in brackets.
const short = (list: Inline[]): string => list.map((x) => (typeof x === 'string' ? x : x.t === 'br' ? '[br]' : x.t === 'code' ? `[code ${x.text}]` : x.t === 'image' ? `[img ${x.name} ${x.alt}]` : x.t === 'link' ? `[a ${x.to} ${short(x.of)}]` : `[${x.t} ${short(x.of)}]`)).join('')
const block = (b: Block): string => {
  switch (b.t) {
    case 'heading': return `h${b.level}(${short(b.of)})`
    case 'text': return `p(${short(b.of)})`
    case 'code': return `pre(${b.text})`
    case 'list': return `${b.start === null ? 'ul' : `ol${b.start}`}(${b.items.map((i) => i.map(block).join('')).join(' | ')})`
    case 'table': return `table(${b.align.map((a) => a ?? '-').join()}: ${[b.head, ...b.rows].map((r) => r.map(short).join(', ')).join(' / ')})`
  }
}
const said = (text: string) => parse(text).map(block).join('\n')
const check = (cases: Record<string, string>) => { for (const [text, want] of Object.entries(cases)) assert.equal(said(text), want, JSON.stringify(text)) }

test('blocks', () => check({
  '# One\n## Two ##\n####### seven': 'h1(One)\nh2(Two)\np(####### seven)',
  '#no heading\n# C# and F#': 'p(#no heading)\nh1(C# and F#)',
  'one\ntwo\n\nthree  \nfour\\\nfive': 'p(one two)\np(three[br]four[br]five)',
  '第一行\n第二行': 'p(第一行第二行)',
  '```sh\n# not a heading\n\n  x < y\n```\nafter': 'pre(# not a heading\n\n  x < y)\np(after)',
  '~~~\nnever closed': 'pre(never closed)',
  '': '', ' \n\t\n': '',
}))
test('lists', () => check({
  '- a\n- b\n\n- c': 'ul(p(a) | p(b) | p(c))',
  '3. a\n4. b\ntext goes on': 'ol3(p(a) | p(b text goes on))',
  '- a\n  - b\n    - c\n- d': 'ul(p(a)ul(p(b)ul(p(c))) | p(d))',
  '1. a\n  - two spaces\n2. b': 'ol1(p(a)ul(p(two spaces)) | p(b))',
  '- a\n\n  more of a\n\nafter': 'ul(p(a)p(more of a))\np(after)',
  '* a\n- b': 'ul(p(a))\nul(p(b))',
  'In\n2026. was a year\n1. first': 'p(In 2026. was a year)\nol1(p(first))',
  '- a\n# title': 'ul(p(a))\nh1(title)',
  '-no list': 'p(-no list)',
}))
test('tables', () => check({
  '| Port | Fee |\n|:--|--:|\n| 10G | 100 |\n| a \\| b |\n\nend': 'table(left,right: Port, Fee / 10G, 100 / a | b)\np(end)',
  'a | b\n:-: | -\n**x** | y | z': 'table(center,-: a, b / [strong x], y)',
  'a | b\nno dashes': 'p(a | b no dashes)',
  'a | b\n---': 'p(a | b ---)',
}))
test('inline', () => check({
  '**bold** *soft* __b__ _s_ ***both***': 'p([strong bold] [em soft] [strong b] [em s] [strong [em both]])',
  '*a **b** c*': 'p([em a [strong b] c])',
  '**注意：**请先阅读': 'p([strong 注意：]请先阅读)',
  'snake_case_name 2 * 3 * 4 **': 'p(snake_case_name 2 * 3 * 4 **)',
  '**a *b** c': 'p([strong a *b] c)',
  '`a *b*` ``x ` y`` `open': 'p([code a *b*] [code x ` y] `open)',
  '\\*no\\* \\\\ \\a': 'p(*no* \\ \\a)',
  '[Fees *now*](/pages/fees "title") [x](https://a.example/b_(c)?d=e)': 'p([a /pages/fees Fees [em now]] [a https://a.example/b_(c)?d=e x])',
  '[a [b] c](/x) [not] (a) [open](': 'p([a /x a [b] c] [not] (a) [open]()',
  '![The *plan*](plan.png) [![p](p.png)](/x)': 'p([img plan.png The plan] [a /x [img p.png p]])',
  '![a ![b](b.png)](a.png)': 'p([img a.png a ![b](b.png)])',
  'See https://ix.example/a_b. (https://ix.example) 访问https://ix.example/，谢谢': 'p(See [a https://ix.example/a_b https://ix.example/a_b]. ([a https://ix.example https://ix.example]) 访问[a https://ix.example/ https://ix.example/]，谢谢)',
  '请_务必_阅读，xhttps://a.example': 'p(请[em 务必]阅读，xhttps://a.example)',
  '<noc@ix.example> <https://ix.example/x> <b>no</b>': 'p([a mailto:noc@ix.example noc@ix.example] [a https://ix.example/x https://ix.example/x] <b>no</b>)',
}))
test('links lead to websites, mail and pages here, and nowhere else', () => {
  for (const [to, want] of Object.entries({
    'https://a.example/x y': 'https://a.example/x%20y', 'HTTP://A.example': 'http://a.example/', 'mailto:a@b.example': 'mailto:a@b.example', '/documents?folder=3#x': '/documents?folder=3#x', '/': '/', '/a/../b': '/b',
    '//evil.example': null, '/.//evil.example': null, '/a/%2E%2e//evil.example': null, '/./\\evil.example': null, '/\\evil.example': null, '/\t/evil.example': null, 'javascript:alert(1)': null, 'JaVaScript:alert(1)': null, ' javascript:alert(1)': null, 'data:text/html,x': null, 'vbscript:x': null, 'file:///etc/passwd': null, fees: null, 'www.example.net': null, '': null, 'https://': null,
  })) assert.equal(destination(to)?.href ?? null, want, JSON.stringify(to))
})
// The preview reads the text at every key, and visitors read what an operator wrote.
/** Milliseconds this process has worked: a busy machine must not fail a test. */
const spent = () => { const c = process.cpuUsage(); return (c.user + c.system) / 1000 }
test('long and odd texts take no time', () => {
  const n = 100_000
  for (const odd of ['*a ', '**a', '_', '[', '[]( ', '![', '](', '`', '` `` ', '<', '- ', '  - ', '> ', '|', '| - ', '# ', ' ', '\\', '1. ', '[](a', 'https://', '\n', '-\n', '*_', '***a', '#']) {
    const text = odd.repeat(n / odd.length)
    for (const t of [text, `# ${text}x`, `a | b\n-|-\n${text}`]) {
      const from = spent()
      parse(t)
      const took = spent() - from
      assert.ok(took < 1500, `${JSON.stringify(odd)} took ${Math.round(took)} ms`)
    }
  }
})
// Drawing goes down into what the text holds, and a browser gives up after some thousand steps.
test('nothing is nested without an end', () => {
  const depth = (x: unknown): number => (typeof x === 'object' && x !== null ? 1 + Math.max(0, ...Object.values(x).map(depth)) : 0)
  const n = 6000
  for (const [begin, middle, end] of [['*a **b ', 'x', '** y* '], ['_a *b ', 'x', 'b* a_ '], ['![a', '', '](p.png)'], ['[a', '', '](/x)'], ['- ', 'x', '']] as const) {
    const from = spent()
    const deep = depth(parse(begin.repeat(n) + middle + end.repeat(n)))
    const took = spent() - from
    assert.ok(deep < 80, `${begin} is ${deep} deep`)
    assert.ok(took < 1500, `${begin} took ${Math.round(took)} ms`)
  }
})
test('a wide table with many short rows stays small', () => {
  const [table] = parse(`${'|a'.repeat(5000)}|\n${'|-'.repeat(5000)}|\n${'|b\n'.repeat(20_000)}`)
  assert.ok(table?.t === 'table' && table.rows.length === 20_000 && table.rows.every((r) => r.length === 1))
})
