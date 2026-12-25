import { useTranslation } from 'react-i18next'
import { ApiError } from '@/lib/api'
import { useErrorText, useFieldText } from '@/lib/errors'
import { Badge, type Tone } from '@/pages/routing/kit'

export type RegistryObject = {
  id: number; type: 'as-set' | 'aut-num'; name: string; channel: 'ripe' | 'ripe-test' | 'mail'; source: string; before: string; after: string
  members: 'connected' | 'rs' | 'rs4' | 'rs6' | 'none'; style: 'simple' | 'sessions'; announce: string; leaveOut: number[]; automatic: boolean; version: number
}
/** hold: why it does not go out by itself. off: what has to be set up before it can go out at all. */
export type Row = RegistryObject & { entries: number; changed: boolean; hold: '' | 'first' | 'missing' | 'empty' | 'shrunk'; off: string; acceptedAt: string; last: '' | 'accepted' | 'waiting' | 'missing' | 'refused' | 'failed' }
export type Line = { op: '=' | '+' | '-'; text: string }
export type Sent = { id: number; at: string; way: 'person' | 'job' | 'shell'; by: string; result: Exclude<Row['last'], ''>; answer: string; entries: number; mailId: number }
export type Detail = Row & { text: string; hash: string; notes: { code: string; memberId: number; member: string; value: string }[]; own: number[]; entriesBefore: number; changes: Line[]; sends: Sent[]; password: boolean }

/** Sentences of this area first, then the shared ones. */
export function useTexts() {
  const { t, i18n } = useTranslation()
  const shared = useErrorText()
  const sharedField = useFieldText()
  const own = (key: string) => (i18n.exists(`registry.${key}`) ? t(`registry.${key}`) : undefined)
  return {
    error: (e: unknown) => (e instanceof ApiError ? own(`error.${e.code}`) : undefined) ?? shared(e),
    field: (code?: string) => (code ? (own(`fieldError.${code}`) ?? sharedField(code)) : undefined),
  }
}

/** Where an object stands between here and its registry, most urgent first. */
export function standing(o: Row): [Tone, string] {
  if (o.last === 'waiting') return ['warn', 'waiting']
  if (o.changed && (o.last === 'refused' || o.last === 'failed')) return ['bad', o.last]
  if (o.last === 'missing') return ['warn', 'missing']
  if (!o.acceptedAt) return ['quiet', 'never']
  if (!o.changed) return ['good', 'current']
  if (o.automatic && o.hold) return ['warn', 'held']
  return ['warn', o.automatic && !o.off ? 'tonight' : 'changed']
}
export function Standing({ object }: { object: Row }) {
  const { t } = useTranslation()
  const [tone, state] = standing(object)
  return <Badge tone={tone}>{t(`registry.state.${state}`)}</Badge>
}
