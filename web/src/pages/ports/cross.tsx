import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { ApiError, api } from '@/lib/api'
import { type Page, type Port, type PortLink, fieldsOf, query, useWords } from '@/pages/ports/lib'
import { Problem, Select, Sheet, Toggle } from '@/pages/ports/parts'
import { Chooser } from '@/ui/chooser'
import { Field } from '@/ui/field'
import { useForm } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { say } from '@/ui/messages'
import { Notice } from '@/ui/notice'

/** The patch panel port chosen for a link, and the second strand when the two are not joined yet. */
export type Cross = { patchPortId: number; partnerId: number | null }
type Free = { id: number; panel: string; name: string; number: number; pairId: number | null; cable: string; rack: string; switch: string; switchPort: string }
type Slot = { id: number; name: string; number: number }

const choices = (id: number) => ({ queryKey: ['patch', 'port', id, 'choices'], queryFn: ({ signal }: { signal?: AbortSignal }) => api<{ partners: Slot[] }>(`/patch/ports/${id}/choices`, { signal }) })

/** A free patch panel port in the building of the switch, for the cable of one link. Fibre takes two strands, so the next one is proposed with it. */
export function CrossChooser({ facilityId, facility, value, onChange, errors, at = '', later, taken = [] }: {
  facilityId: number; facility: string; value: Cross | null; onChange: (c: Cross | null) => void; errors: Record<string, string>; at?: string
  /** Panel ports that other links of the same form have chosen. */
  taken?: number[]
  /** What the empty choice is called, where the cross-connect can wait. */
  later?: string
}) {
  const { t, field } = useWords()
  const client = useQueryClient()
  const [typed, setTyped] = useState('')
  const [chosen, setChosen] = useState<Free | null>(null)
  const list = useQuery({
    queryKey: ['patch', 'free', facilityId, typed], enabled: facilityId > 0, placeholderData: keepPreviousData,
    queryFn: ({ signal }) => api<Page<Free>>(`/patch/ports?${query({ free: 'now', facility: facilityId, q: typed, size: 100 })}`, { signal }),
  })
  const found = list.data?.items ?? []
  // What was chosen stays known when a later search does not find it.
  const now = chosen?.id === value?.patchPortId ? chosen : found.find((p) => p.id === value?.patchPortId)
  const single = !!now && now.pairId === null && now.cable !== 'utp'
  const partners = useQuery({ ...choices(value?.patchPortId ?? 0), enabled: !!value && single })
  const latest = useRef<number | null>(null)
  const pick = async (id: number | null) => {
    const p = found.find((x) => x.id === id)
    latest.current = id
    setChosen(p ?? null)
    onChange(id === null ? null : { patchPortId: id, partnerId: null })
    if (!p || p.pairId !== null || p.cable === 'utp') return
    const next = (await client.fetchQuery(choices(p.id)).catch(() => null))?.partners.find((s) => s.number === p.number + 1 && !taken.includes(s.id))
    if (next && latest.current === p.id) onChange({ patchPortId: p.id, partnerId: next.id })
  }
  const none = list.data?.total === 0 && typed === ''
  const hint = none ? <>{t('ports.cross.noneFree', { facility })} <PageLink to="/network/panels#new" target="_blank" className="whitespace-nowrap text-brand hover:underline">{t('patch.panel.add')}</PageLink></> : t((list.data?.total ?? 0) > found.length ? 'ports.cross.hintMany' : 'ports.cross.hint', { facility, count: list.data?.total ?? 0 })
  return (
    <div className="grid items-start gap-4 sm:grid-cols-2">
      <Chooser label={t('ports.cross.port')} required={later === undefined} blank={later} value={value?.patchPortId ?? null} onChange={(id) => void pick(id)} onSearch={setTyped} busy={list.isFetching}
        items={found.filter((p) => !taken.includes(p.id)).map((p) => ({ value: p.id, label: `${p.panel} ${p.name}`, detail: t(`patch.cable.${p.cable}`), group: p.rack, disabled: p.switchPort ? t('ports.cross.wiredTo', { port: `${p.switch} ${p.switchPort}` }) : undefined }))}
        error={field(errors[`${at}patchPortId`])} hint={hint} />
      {single && (partners.data?.partners.length ?? 0) > 0 && (
        <Select label={t('patch.partner')} hint={t('patch.partnerHint')} value={value?.partnerId ?? ''} onChange={(e) => value && onChange({ ...value, partnerId: Number(e.target.value) || null })} error={field(errors[`${at}partnerId`])}>
          <option value="">{t('patch.single')}</option>{partners.data!.partners.filter((s) => !taken.includes(s.id)).map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
        </Select>
      )}
    </div>
  )
}

/** Where the exchange says what stands in its letters: whoever issues the first one may not know. */
export function LetterLink() {
  const { t } = useWords()
  return <span className="block">{t('ports.cross.letterMore')} <PageLink to="/network/panels/settings" target="_blank">{t('patch.settings.title')}</PageLink></span>
}

/** Records the cross-connect of a link that has none, from the page of the port. */
export function CrossForm({ port, link, facilityId, onClose, onDone }: { port: Port; link: PortLink; facilityId: number; onClose: () => void; onDone: () => void }) {
  const { t, field } = useWords()
  const client = useQueryClient()
  const form = useForm()
  const [cross, setCross] = useState<Cross | null>(null)
  // A port that is in service has its cable already.
  const [connected, setConnected] = useState(link.state === 'connected')
  const [reference, setReference] = useState('')
  const [noNumber, setNoNumber] = useState(false)
  const save = useMutation({
    mutationFn: () => api<{ panel: string; name: string }>(`/patch/ports/${cross!.patchPortId}/actions`, { body: { action: 'allocate', memberId: port.memberId, switchPortId: link.switchPortId, ...(cross!.partnerId ? { partnerId: cross!.partnerId } : {}), connected, ...(connected ? { coloCircuitRef: reference, ...(noNumber && reference.trim() === '' ? { withoutReference: true } : {}) } : {}) } }),
    onError: () => { for (const queryKey of [['patch', 'free'], ['ports', port.id]]) void client.invalidateQueries({ queryKey }) },
    onSuccess: (p) => { form.reset(); say(t('ports.cross.assigned', { place: `${p.panel} ${p.name}`, port: `${link.switch} ${link.name}` })); void client.invalidateQueries({ queryKey: ['patch'] }); void client.invalidateQueries({ queryKey: ['ports'] }); onDone() },
  })
  const [missing, setMissing] = useState<Record<string, string> | null>(null)
  // The step does not fit any more when somebody else has taken the panel port.
  const lost = save.error instanceof ApiError && save.error.code === 'step_not_allowed'
  const errors: Record<string, string> = missing ?? (lost ? { patchPortId: 'not_free' } : fieldsOf(save.error))
  // The switch port got a cable from somebody else: another panel port does not help then.
  const wired = errors.switchPortId === 'taken'
  // The member and the switch port are given here, so what is wrong with them speaks against the choice.
  const wrong = errors.patchPortId ?? (wired ? undefined : errors.switchPortId) ?? errors.memberId
  return (
    <Sheet form={form} error={[missing, lost ? 'lost' : save.error]} changed={cross !== null} onClose={onClose} submit={t('act.assign')} busy={save.isPending}
      onSubmit={() => { setMissing(cross ? null : { patchPortId: 'required' }); if (cross) save.mutate() }}>
      {wired ? <Notice tone="bad">{t('ports.cross.portWired', { port: `${link.switch} ${link.name}` })}</Notice> : !lost && <Problem error={save.error} />}
      <p className="text-muted">{t('ports.cross.intro', { member: port.member, port: `${link.switch} ${link.name}` })}</p>
      <CrossChooser facilityId={facilityId} facility={link.facility} value={cross} onChange={(c) => { setMissing(null); setCross(c) }} errors={wrong ? { ...errors, patchPortId: wrong } : errors} />
      <Toggle label={t('patch.alreadyConnected')} hint={connected ? undefined : <>{t('ports.cross.letterHint')} <LetterLink /></>} checked={connected} onChange={setConnected} />
      {connected && <Field label={t('patch.coloCircuitRef')} hint={t('patch.coloCircuitHint')} mono value={reference} onChange={(e) => setReference(e.target.value)} error={field(errors.coloCircuitRef)} />}
      {connected && reference.trim() === '' && <Toggle label={t('patch.withoutReference')} checked={noNumber} onChange={setNoNumber} />}
    </Sheet>
  )
}
