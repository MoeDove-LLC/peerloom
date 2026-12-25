import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, Plus, TriangleAlert } from 'lucide-react'
import { Dialog } from 'radix-ui'
import { type ReactNode, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { cn } from '@/lib/cn'
import { SiteNotice } from '@/pages/notices/show'
import type { SessionRouter } from '@/pages/ports/lib'
import { RouterList } from '@/pages/ports/sessions'
import { Ago, Badge, Check, DangerButton, Loaded, NoServers, Panel, Select, asn, fieldsOf, useMemberScope, useTexts } from '@/pages/routing/kit'
import { MemberList } from '@/pages/routing/irr'
import { Button } from '@/ui/button'
import { Chooser, type Item } from '@/ui/chooser'
import { Drawer } from '@/ui/drawer'
import { Field } from '@/ui/field'
import { useReturnFocus, useShowError } from '@/ui/focus'
import { Cancel, Form, useForm } from '@/ui/form'
import { RecordLink } from '@/ui/link'
import { say, sayDone } from '@/ui/messages'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

type Action = 'as_is' | 'deny' | 'prepend1' | 'prepend2' | 'prepend3'
type Rule = {
  id: number; peerId: number | null; vlanId: number | null; family: 4 | 6 | null; advertisePrefix: string | null; receivePrefix: string | null; advertise: Action | null; receive: Action | null; enabled: boolean
  peerName: string; peerAsn: number | null; vlan: string
}
type Place = { vlanId: number; vlan: string; family: number }
type Change = { direction: 'advertise' | 'receive'; peerAsn: number; peerName: string; prefix: string; before: Action; after: Action; where: Place[]; everywhere: boolean }
type Warning = { ruleId: number; code: string; direction?: string }
type Book = {
  member: { id: number; name: string; asn: number | null }; usesRouteServers: boolean; canEdit: boolean; byStaff: boolean; draft: Rule[]; live: Rule[]; changed: boolean; added: Rule[]; removed: Rule[]; moved: boolean
  effect: Change[]; warnings: Warning[]; where: Place[]; servers: SessionRouter[]; revision: string
}
type Options = { vlans: { id: number; name: string }[]; peers: { id: number; name: string; asn: number }[]; prefixes: Record<string, string[] | null>; maxLen4: number; maxLen6: number }
const actions: Action[] = ['as_is', 'deny', 'prepend1', 'prepend2', 'prepend3']

export function RulesPage() {
  const { t } = useTranslation()
  const { member, operator } = useMemberScope()
  return member ? <MemberRules key={member} member={member} operator={operator} /> : <MemberList rules title={t('routing.rules.title')} intro={t('routing.rules.choose')} to="/route-servers/rules" />
}

/** A rule as sentences: one for each direction it speaks about. */
function RuleText({ rule: r }: { rule: Rule }) {
  const { t } = useTranslation()
  // The leading space parts a Latin name from Chinese text; elsewhere it collapses.
  const peer = r.peerId === null ? t('routing.rules.anyPeer') : ` ${r.peerName} (${r.peerAsn ? asn(r.peerAsn) : t('routing.rules.peerNoAsn')})`
  const line = (direction: 'advertise' | 'receive', action: Action | null, prefix: string | null) => action && (
    <p><span className="text-muted">{t(`routing.rules.${direction}To`, { peer })}</span> {prefix ? <span className="font-mono text-[13px]">{prefix}</span> : t('routing.rules.anyPrefix')} <span aria-hidden className="text-muted">→</span> <span className={cn('font-medium', action === 'deny' && 'text-bad')}>{t(`routing.rules.${direction}Action.${action}`)}</span></p>
  )
  return <div className="space-y-0.5">{line('advertise', r.advertise, r.advertisePrefix)}{line('receive', r.receive, r.receivePrefix)}</div>
}
function RuleScope({ rule: r }: { rule: Rule }) {
  const { t } = useTranslation()
  return <span className="flex flex-wrap gap-1.5">{r.vlanId !== null && <Badge plain>{r.vlan}</Badge>}{r.family !== null && <Badge plain>IPv{r.family}</Badge>}{!r.enabled && <Badge>{t('routing.rules.off')}</Badge>}</span>
}

function MemberRules({ member, operator }: { member: number; operator: boolean }) {
  const { t } = useTranslation()
  const text = useTexts()
  const client = useQueryClient()
  const key = ['routing', 'rules', member]
  const base = `/members/${member}/route-server-rules`
  const book = useQuery({ queryKey: key, queryFn: ({ signal }) => api<Book>(base, { signal }) })
  const [editing, setEditing] = useState<Rule | 'new' | null>(null)
  const [review, setReview] = useState<'publish' | 'revert' | null>(null)
  const keep = (b: Book) => { client.setQueryData(key, b); void client.invalidateQueries({ queryKey: ['routing', 'members'] }) }
  const order = useMutation({ mutationFn: (ids: number[]) => api<Book>(`${base}/order`, { method: 'PUT', body: { ids } }), onSuccess: (b) => { sayDone(); keep(b) }, onError: () => void book.refetch() })
  // The arrows may be far below the message.
  const list = useRef<HTMLDivElement>(null)
  useShowError(list, order.error)
  const move = (rules: Rule[], from: number, to: number) => { const ids = rules.map((r) => r.id); ids.splice(to, 0, ...ids.splice(from, 1)); order.mutate(ids) }
  const d = book.data
  return (
    <Page title={operator && d ? t('routing.rules.of', { name: d.member.name }) : t('routing.rules.title')} back={operator ? { to: '/route-servers/rules', label: t('routing.rules.title') } : undefined}
      intro={<>{t(operator ? 'routing.rules.intro' : 'routing.rules.introOwn')}{operator && d && <> <RecordLink kind="member" id={d.member.id}>{t('routing.toMember')}</RecordLink></>}</>}
      actions={d?.canEdit && <Button kind={d.changed ? 'plain' : 'primary'} onClick={() => setEditing('new')}><Plus className="size-4" />{t('routing.rules.add')}</Button>}>
      <SiteNotice place="rules" />
      <Loaded query={book}>{(b) => {
        // Whoever changes rules works on the draft, everybody else wants to know what is in force.
        const live = b.changed && (
          <Panel flush title={t('routing.rules.liveList')} hint={t('routing.rules.firstWins')}>
            {b.live.length === 0 ? <Empty title={t('routing.rules.empty')} hint={t('routing.rules.emptyHint')} /> : (
              <ol className="divide-y divide-line">{b.live.map((r, i) => (
                <li key={r.id} className={cn('flex items-start gap-3 px-5 py-3.5', !r.enabled && 'bg-raised/50')}>
                  <span className="w-6 shrink-0 pt-0.5 text-right text-muted tabular-nums">{i + 1}</span>
                  <div className={cn('min-w-0 flex-1 space-y-1.5', !r.enabled && 'opacity-60')}><RuleText rule={r} /><RuleScope rule={r} /></div>
                </li>
              ))}</ol>
            )}
          </Panel>
        )
        return <div ref={list} className="space-y-5">
          {!b.usesRouteServers && b.draft.length === 0 && b.live.length === 0 && !b.canEdit ? <Panel><NoServers /></Panel> : (
            <>
              {!b.usesRouteServers && <Notice tone="warn">{t('routing.rules.unused')}</Notice>}
              {b.byStaff && <Notice>{t('routing.rules.byStaff')}</Notice>}
              {order.isError && <Notice tone="bad">{text.error(order.error)}</Notice>}
              {b.changed && (
                <Notice tone="warn">
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div><p className="font-medium">{t('routing.rules.pending')}</p><p>{b.effect.length === 0 ? t('routing.rules.pendingNothing') : t('routing.rules.pendingHint')}</p></div>
                    {b.canEdit && <span className="flex gap-2"><Button onClick={() => setReview('revert')}>{t('routing.rules.revert')}</Button><Button kind="primary" onClick={() => setReview('publish')}>{t('routing.rules.review')}</Button></span>}
                  </div>
                </Notice>
              )}
              {!b.canEdit && live}
              {b.warnings.filter((w) => w.ruleId === 0).map((w) => <Notice key={w.direction} tone="warn">{t(`routing.rules.warning.${w.code}.${w.direction}`)}</Notice>)}
              <Panel flush title={b.changed ? t('routing.rules.draftList') : t('routing.rules.liveList')} hint={t('routing.rules.firstWins')}>
                {b.draft.length === 0 ? <Empty title={t('routing.rules.empty')} hint={t(b.changed ? 'routing.rules.emptyDraftHint' : 'routing.rules.emptyHint')} /> : (
                  <ol className="divide-y divide-line">{b.draft.map((r, i) => (
                    <li key={r.id} className={cn('flex items-start gap-3 px-5 py-3.5', !r.enabled && 'bg-raised/50')}>
                      <span className="w-6 shrink-0 pt-0.5 text-right text-muted tabular-nums">{i + 1}</span>
                      <div className="min-w-0 flex-1 space-y-1.5">
                        <div className={cn(!r.enabled && 'opacity-60')}><RuleText rule={r} /></div>
                        <RuleScope rule={r} />
                        {b.warnings.filter((w) => w.ruleId === r.id).map((w) => <p key={w.code + w.direction} className="flex items-start gap-1.5 text-[13px]"><TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warn" />{t(`routing.rules.warning.${w.code}${w.direction ? `.${w.direction}` : ''}`)}</p>)}
                      </div>
                      {b.canEdit && (
                        <span className="flex shrink-0 items-center">
                          <Button kind="quiet" className="px-2" disabled={i === 0 || order.isPending} aria-label={t('routing.rules.up', { n: i + 1 })} onClick={() => move(b.draft, i, i - 1)}><ArrowUp className="size-4" /></Button>
                          <Button kind="quiet" className="px-2" disabled={i === b.draft.length - 1 || order.isPending} aria-label={t('routing.rules.down', { n: i + 1 })} onClick={() => move(b.draft, i, i + 1)}><ArrowDown className="size-4" /></Button>
                          <Button kind="quiet" aria-label={t('routing.rules.editNth', { n: i + 1 })} onClick={() => setEditing(r)}>{t('routing.edit')}</Button>
                        </span>
                      )}
                    </li>
                  ))}</ol>
                )}
              </Panel>
              {b.canEdit && live}
              {b.servers.some((s) => s.kind === 'server') && (
                <Panel title={t('routing.rules.servers')} hint={t('routing.rules.serversHint')}>
                  <RouterList label={t('routing.rules.servers')} list={b.servers} note={(s) => (s.kind !== 'server' ? t('routing.rules.noRules')
                    : s.manual ? <span className="flex items-start gap-1.5"><TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warn" />{t(operator ? 'routing.rules.byHandStaff' : 'routing.rules.byHand')}</span>
                    : s.older ? <span className="flex items-start gap-1.5"><TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warn" />{t(operator ? 'routing.rules.olderStaff' : 'routing.rules.older')}</span>
                    : s.paused ? t('routing.state.paused') : s.updatedAt ? <Ago at={s.updatedAt} /> : t('routing.rules.notYet'))} />
                </Panel>
              )}
            </>
          )}
          <Drawer open={editing !== null} onClose={() => setEditing(null)} title={editing === 'new' || !editing ? t('routing.rules.add') : t('routing.rules.editTitle')} description={t('routing.rules.draftOnly')}>
            {editing && <RuleForm base={base} member={member} value={editing === 'new' ? null : editing} rules={b.draft} onDone={(next) => { if (next) keep(next); setEditing(null) }} />}
          </Drawer>
          {review && <Review book={b} what={review} base={base} onDone={(next) => { if (next) keep(next); setReview(null) }} />}
        </div>
      }}</Loaded>
    </Page>
  )
}

function Review({ book: b, what, base, onDone }: { book: Book; what: 'publish' | 'revert'; base: string; onDone: (b?: Book) => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  const client = useQueryClient()
  // After somebody else's change the review shows the rules as they are now.
  const run = useMutation({ mutationFn: () => api<Book>(`${base}/${what}`, { body: { revision: b.revision } }), onError: () => void client.invalidateQueries({ queryKey: ['routing', 'rules'] }), onSuccess: (x) => { say(t(`routing.rules.${what}Done`)); onDone(x) } })
  const body = useRef<HTMLDivElement>(null)
  useShowError(body, run.error)
  const back = useReturnFocus(true)
  const list = (label: string, rules: Rule[]) => rules.length > 0 && <div><h3 className="font-medium">{label}</h3><ul className="mt-1.5 space-y-2">{rules.map((r) => <li key={r.id} className="rounded-lg border px-3 py-2"><RuleText rule={r} /><RuleScope rule={r} /></li>)}</ul></div>
  return (
    <Dialog.Root open onOpenChange={(o) => !o && onDone()}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-black/40" />
        <Dialog.Content onCloseAutoFocus={back} className="fixed inset-x-0 bottom-0 z-50 mx-auto flex max-h-[90dvh] w-full max-w-3xl flex-col rounded-t-xl border bg-surface shadow-2xl sm:bottom-auto sm:top-[5dvh] sm:rounded-xl">
          <header className="border-b px-6 py-4"><Dialog.Title className="text-lg font-semibold">{t(`routing.rules.${what}Title`)}</Dialog.Title><Dialog.Description className="text-muted">{t(`routing.rules.${what}Hint`)}</Dialog.Description></header>
          <div ref={body} className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
            {run.isError && <Notice tone="bad">{text.error(run.error)}</Notice>}
            {what === 'publish' && <Effect changes={b.effect} />}
            {what === 'publish' && b.warnings.length > 0 && <Notice tone="warn"><ul className="space-y-1">{b.warnings.map((w) => <li key={`${w.ruleId}${w.code}${w.direction}`}>{w.ruleId > 0 && `${t('routing.rules.nth', { n: b.draft.findIndex((r) => r.id === w.ruleId) + 1 })} `}{t(`routing.rules.warning.${w.code}${w.direction ? `.${w.direction}` : ''}`)}</li>)}</ul></Notice>}
            {list(t(what === 'publish' ? 'routing.rules.added' : 'routing.rules.dropped'), b.added)}
            {list(t(what === 'publish' ? 'routing.rules.removed' : 'routing.rules.restored'), b.removed)}
            {b.moved && <p>{t('routing.rules.moved')}</p>}
          </div>
          <footer className="flex justify-end gap-2 border-t px-6 py-4"><Cancel onClick={() => onDone()} /><Button kind="primary" disabled={run.isPending} onClick={() => run.mutate()}>{t(`routing.rules.${what}`)}</Button></footer>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

/** What publishing changes for real routes, worked out by the server. */
function Effect({ changes }: { changes: Change[] }) {
  const { t } = useTranslation()
  if (changes.length === 0) return <Notice>{t('routing.rules.noEffect')}</Notice>
  return (
    <div className="space-y-4">
      {(['advertise', 'receive'] as const).map((direction) => {
        const rows = changes.filter((c) => c.direction === direction)
        const others = rows.some((c) => c.prefix)
        return rows.length > 0 && (
          <div key={direction}>
            <h3 className="font-medium">{t(`routing.rules.effect.${direction}`)}</h3>
            <div className="mt-1.5 overflow-x-auto rounded-lg border">
              <table className="w-full text-left">
                <thead className="border-b text-[13px] text-muted"><tr>{['peer', 'prefix', 'before', 'after'].map((h) => <th key={h} scope="col" className="px-3 py-2 font-medium whitespace-nowrap">{t(`routing.rules.effect.${h}`)}</th>)}</tr></thead>
                <tbody className="divide-y divide-line">{rows.map((c, i) => (
                  <tr key={i}>
                    <td className="px-3 py-2">{c.peerAsn ? `${c.peerName} (${asn(c.peerAsn)})` : t('routing.rules.effect.everybody')}{!c.everywhere && <span className="block text-[13px] text-muted">{c.where.map((w) => `${w.vlan} IPv${w.family}`).join(', ')}</span>}</td>
                    <td className="px-3 py-2">{c.prefix ? <span className="font-mono text-[13px]">{c.prefix}</span> : t(others ? 'routing.rules.effect.others' : 'routing.rules.anyPrefix')}</td>
                    <td className="px-3 py-2 text-muted">{t(`routing.rules.${direction}Action.${c.before}`)}</td>
                    <td className={cn('px-3 py-2 font-medium', c.after === 'deny' && 'text-bad')}>{c.before === c.after ? t('routing.rules.effect.unchanged') : t(`routing.rules.${direction}Action.${c.after}`)}</td>
                  </tr>
                ))}</tbody>
              </table>
            </div>
          </div>
        )
      })}
      <p className="text-[13px] text-muted">{t('routing.rules.effect.communities')}</p>
    </div>
  )
}

function RuleForm({ value, rules, base, member, onDone }: { value: Rule | null; rules: Rule[]; base: string; member: number; onDone: (b?: Book) => void }) {
  const { t } = useTranslation()
  const text = useTexts()
  const suggestions = useId()
  const options = useQuery({ queryKey: ['routing', 'rule-options', member], queryFn: ({ signal }) => api<Options>(`${base}/options`, { signal }) })
  const [v, setV] = useState({ peerId: value?.peerId ?? null, vlanId: value?.vlanId ?? null, family: value?.family ?? null, advertise: value?.advertise ?? null, receive: value?.receive ?? null, advertisePrefix: value?.advertisePrefix ?? '', receivePrefix: value?.receivePrefix ?? '', enabled: value?.enabled ?? true })
  const [first, setFirst] = useState(false)
  const form = useForm()
  const save = useMutation({
    mutationFn: () => api<Book>(value ? `${base}/${value.id}` : base, { method: value ? 'PUT' : 'POST', body: { ...v, advertisePrefix: (v.advertise && v.advertisePrefix.trim()) || null, receivePrefix: (v.receive && v.receivePrefix.trim()) || null, ...(!value && first && rules[0] ? { before: rules[0].id } : {}) } }),
    onSuccess: (b) => { form.saved(t('routing.rules.one'), value ? 'saved' : 'added'); onDone(b) },
  })
  const remove = useMutation({ mutationFn: () => api<Book>(`${base}/${value!.id}`, { method: 'DELETE' }), onSuccess: (b) => { form.saved(t('routing.rules.one'), 'deleted'); onDone(b) } })
  const errors = fieldsOf(save.error)
  const set = (more: Partial<typeof v>) => { save.reset(); setV({ ...v, ...more }) }
  const side = (direction: 'advertise' | 'receive', extra?: ReactNode) => (
    <fieldset className="space-y-4 rounded-lg border p-4">
      <legend className="mb-0! px-1.5 font-medium">{t(`routing.rules.form.${direction}`)}</legend>
      <Select label={t('routing.rules.form.action')} value={v[direction] ?? ''} error={text.field(errors[direction])} options={[{ value: '', label: t('routing.rules.form.nothing') }, ...actions.map((a) => ({ value: a, label: t(`routing.rules.${direction}Action.${a}`) }))]} onChange={(e) => set({ [direction]: (e.target.value || null) as Action | null })} />
      {extra}
      {v[direction] && <Field label={t('routing.rules.form.prefix')} mono placeholder={v.family === 6 ? '2001:db8::/32' : '192.0.2.0/24'} value={v[`${direction}Prefix`]} disabled={v.family === null} list={direction === 'advertise' ? suggestions : undefined} hint={v.family === null ? t('routing.rules.form.needsFamily') : t('routing.rules.form.prefixHint')} error={text.field(errors[`${direction}Prefix`])} onChange={(e) => set({ [`${direction}Prefix`]: e.target.value })} />}
    </fieldset>
  )
  return (
    <Loaded query={options}>{(o) => {
      const peers: Item<number>[] = o.peers.map((p) => ({ value: p.id, label: p.name, detail: `AS${p.asn}` }))
      if (value?.peerId && !peers.some((p) => p.value === value.peerId)) peers.unshift({ value: value.peerId, label: `${value.peerName} (${t('routing.rules.form.notHere')})` })
      const vlans = o.vlans.map((x) => ({ value: x.id, label: x.name }))
      if (value?.vlanId && !vlans.some((x) => x.value === value.vlanId)) vlans.unshift({ value: value.vlanId, label: value.vlan })
      return (
        <Form form={form} error={[save.error, remove.error]} onSubmit={() => save.mutate()} className="flex min-h-0 flex-1 flex-col">
          <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
            {save.isError && <Notice tone="bad">{text.error(save.error)}</Notice>}
            {remove.isError && <Notice tone="bad">{text.error(remove.error)}</Notice>}
            <Chooser label={t('routing.rules.form.peer')} items={peers} blank={t('routing.rules.anyPeer')} value={v.peerId} error={text.field(errors.peerId)} onChange={(peerId) => set({ peerId })} />
            <div className="grid gap-5 sm:grid-cols-2">
              <Select label={t('routing.rules.form.vlan')} value={v.vlanId ?? ''} error={text.field(errors.vlanId)} options={[{ value: '', label: t('routing.rules.form.anyVlan') }, ...vlans]} onChange={(e) => set({ vlanId: e.target.value ? Number(e.target.value) : null })} />
              <Select label={t('routing.rules.form.family')} value={v.family ?? ''} error={text.field(errors.family)} options={[{ value: '', label: t('routing.rules.form.anyFamily') }, { value: 4, label: 'IPv4' }, { value: 6, label: 'IPv6' }]} onChange={(e) => set({ family: e.target.value ? (Number(e.target.value) as 4 | 6) : null, ...(e.target.value ? {} : { advertisePrefix: '', receivePrefix: '' }) })} />
            </div>
            {side('advertise', v.family !== null && <datalist id={suggestions}>{(o.prefixes[String(v.family)] ?? []).map((p) => <option key={p} value={p} />)}</datalist>)}
            {side('receive')}
            <Check label={t('routing.rules.form.enabled')} hint={t('routing.rules.form.enabledHint')} checked={v.enabled} onChange={(e) => set({ enabled: e.target.checked })} />
            {!value && rules.length > 0 && <Check label={t('routing.rules.form.first')} hint={t('routing.rules.form.firstHint')} checked={first} onChange={(e) => setFirst(e.target.checked)} />}
          </div>
          <footer className="flex items-center gap-2 border-t px-6 py-4">
            {value && <DangerButton label={t('action.delete')} confirm={t('action.confirmDelete')} busy={remove.isPending} onConfirm={() => remove.mutate()} />}
            <span className="ml-auto flex gap-2"><Cancel onClick={() => onDone()} /><Button type="submit" kind="primary" disabled={save.isPending}>{t('routing.rules.form.save')}</Button></span>
          </footer>
        </Form>
      )
    }}</Loaded>
  )
}
