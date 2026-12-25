import { useMutation, useQuery } from '@tanstack/react-query'
import { type ReactNode, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError, api } from '@/lib/api'
import { useToday } from '@/lib/today'
import { useKeepMember, useMemberFields, useOptions } from '@/pages/members/data'
import { useGo } from '@/pages/members/nav'
import { Card, Select } from '@/pages/members/parts'
import { SuggestionTable, blank, useLookup } from '@/pages/members/peeringdb'
import { type FieldDef, Inputs, type Values } from '@/pages/members/section'
import { unflatten, useMemberErrors } from '@/pages/members/text'
import { type Member, type MemberRef, kinds } from '@/pages/members/types'
import { Button } from '@/ui/button'
import { Field } from '@/ui/field'
import { Cancel, Form, useForm } from '@/ui/form'
import { Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

type Checks = { errors: Record<string, string>; warnings: { field: string; code: string; members?: MemberRef[] }[] }
// All an associate has: they do not peer.
const basics = ['kind', 'name', 'displayName', 'shortName', 'joinedOn']
const cut = (s: string, n: number) => Array.from(s).slice(0, n).join('').trim()

export function NewMemberPage() {
  const { t } = useTranslation()
  const options = useOptions()
  return <Page title={t('members.add')} intro={t(options && !options.peeringdb ? 'members.newIntroPlain' : 'members.newIntro')} back={{ to: '/members', label: t('members.title') }} narrow><NewMember /></Page>
}

function NewMember() {
  const { t } = useTranslation()
  const { text, field } = useMemberErrors()
  const go = useGo()
  const keep = useKeepMember()
  const defs = useMemberFields()
  const options = useOptions()
  const [entered, setValues] = useState<Values>({ asn: null, kind: 'full', peeringPolicy: 'open', inMatrix: true })
  const values: Values = { joinedOn: useToday(), ...entered }
  // A default is not something anyone typed, so a suggestion may replace it.
  const [typed, setTyped] = useState<Record<string, boolean>>({})
  const [asked, setAsked] = useState<{ asn?: number; shortName?: string }>({})
  const form = useForm()
  const then = useRef<'port' | 'member'>('member') // the button that was pressed
  const nameField = useRef<HTMLInputElement>(null)
  const read = useRef('') // the name from which the two short ones were made
  const lookup = useLookup()
  const checks = useQuery({ queryKey: ['members', 'checks', asked], enabled: !!(asked.asn || asked.shortName), queryFn: ({ signal }) => api<Checks>(`/members/checks?asn=${asked.asn ?? ''}&shortName=${encodeURIComponent(asked.shortName ?? '')}`, { signal }) }).data
  const associate = values.kind === 'associate'
  const save = useMutation({
    mutationFn: (values: Values) => api<Member>('/members', { body: unflatten(Object.fromEntries(Object.entries(values).filter(([k, v]) => !blank(v) && (!associate || basics.includes(k))))) }),
    onSuccess: (m) => { form.saved(m.name, 'added'); keep(m); void go(then.current === 'port' ? `/ports/new?member=${m.id}` : `/members/${m.id}`) },
  })
  // A complaint disappears once the field it is about has been changed.
  const refused = save.error instanceof ApiError ? Object.fromEntries(Object.entries(save.error.fields).filter(([k]) => values[k] === save.variables?.[k])) : {}
  const errors: Record<string, string> = { ...(asked.shortName === values.shortName ? checks?.errors : {}), ...refused }
  const set = (name: string, v: unknown) => { setValues((old) => ({ ...old, [name]: v })); setTyped((old) => ({ ...old, [name]: !blank(v) })) }
  const askShort = (shortName: unknown) => setAsked((old) => ({ ...old, shortName: String(shortName ?? '') || undefined }))
  const nameDone = () => {
    const name = String(values.name ?? '')
    if (!name || name === read.current) return
    read.current = name
    // A name without Latin letters leaves the number.
    const short = name.toLowerCase().replace(/[^a-z0-9]/g, '').slice(0, 10) || (values.asn ? `as${values.asn}` : '')
    setValues((old) => ({ ...old, displayName: typed.displayName ? old.displayName : cut(name, 30), shortName: typed.shortName || !short ? old.shortName : short }))
    if (!typed.shortName && short) askShort(short)
  }
  const visible: FieldDef[] = [...defs.identity, ...defs.routing(options), ...defs.stance, ...defs.noc]
  const free = (name: string) => !typed[name] && name !== 'kind'
  const fill = lookup.data ? Object.keys(lookup.data.fields).filter((k) => free(k) && String(values[k] ?? '') !== String(lookup.data.fields[k])) : []
  // The keyboard goes on in the form, not at the top of the page.
  const closeSuggestions = () => { lookup.reset(); nameField.current?.focus() }
  const useSuggestions = () => {
    const found = lookup.data!.fields
    setValues((old) => ({ ...old, ...Object.fromEntries(fill.map((k) => [k, found[k]])) }))
    if (fill.includes('shortName')) askShort(found.shortName)
    if (fill.includes('name')) read.current = String(found.name)
    closeSuggestions()
  }
  const input = (name: string, extra: Partial<Parameters<typeof Field>[0]> = {}) => (
    <Field name={name} label={t(`members.field.${name}`)} value={String(values[name] ?? '')} onChange={(e) => set(name, e.target.value)} error={field(errors[name])} {...extra} />
  )
  const warnings: ReactNode = asked.asn === values.asn && !!checks?.warnings.length && checks.warnings.map((w) => <span key={w.code} className="block text-warn">{t(`members.warning.${w.code}`, { names: w.members?.map((m) => m.name).join(', ') })}</span>)
  return (
    <Form form={form} error={save.error} className="space-y-5" onSubmit={() => save.mutate(values)}>
      {save.isError && <Notice tone="bad">{text(save.error)}</Notice>}
      <Card title={t('members.section.start')}>
        <div className="space-y-5 px-5 py-5">
          <Select name="kind" label={t('members.field.kind')} value={String(values.kind)} onChange={(e) => set('kind', e.target.value)} options={kinds.map((v) => ({ value: v, label: t(`members.kind.${v}`) }))} hint={t(`members.kindHint.${values.kind}`)} error={field(errors.kind)} />
          {!associate && (
            <div className="flex flex-wrap items-start gap-3">
              {input('asn', { type: 'number', min: 1, mono: true, required: values.kind !== 'internal', autoFocus: true, className: 'min-w-52 flex-1', hint: warnings || t('members.hint.asn'), value: values.asn === null ? '' : String(values.asn),
                onChange: (e) => set('asn', e.target.value === '' ? null : Number(e.target.value)), onBlur: () => setAsked((old) => ({ ...old, asn: Number(values.asn) || undefined })) })}
              {options?.peeringdb && <Button className="sm:mt-7" disabled={!values.asn || lookup.isPending} onClick={() => lookup.mutate(Number(values.asn))}>{lookup.isPending ? t('members.pdb.asking') : t('members.pdb.lookup')}</Button>}
            </div>
          )}
          {lookup.isError && <Notice tone="warn">{text(lookup.error)} {t('members.pdb.byHand')}</Notice>}
          {lookup.data && (
            <div className="rounded-lg border bg-raised/40 p-4">
              <p className="mb-2 font-medium">{t('members.pdb.found', { name: lookup.data.name })}</p>
              <SuggestionTable found={lookup.data} fields={visible} current={values} heading={t('members.pdb.result')} cell={(name) => (fill.includes(name) ? t('members.pdb.willFill') : typed[name] ? <strong className="font-medium">{t('members.pdb.keeps')}</strong> : t('members.pdb.equal'))} />
              <div className="mt-4 flex gap-2"><Button kind="primary" disabled={fill.length === 0} onClick={useSuggestions}>{t('members.pdb.fill', { count: fill.length })}</Button><Button onClick={closeSuggestions}>{t('members.pdb.dismiss')}</Button></div>
            </div>
          )}
          {input('name', { ref: nameField, required: true, onBlur: nameDone })}
          <div className="grid gap-5 sm:grid-cols-2">
            {input('displayName', { hint: t('members.hint.displayCount', { count: Array.from(String(values.displayName ?? '')).length }) })}
            {input('shortName', { required: true, mono: true, hint: t('members.hint.shortName'), onBlur: () => askShort(values.shortName) })}
          </div>
          {input('joinedOn', { type: 'date', required: true, className: 'sm:max-w-60' })}
        </div>
      </Card>
      {!associate && (
        <>
          <Card title={t('members.section.routing')}><div className="px-5 py-5"><Inputs fields={[...defs.routing(options).filter((f) => f.name !== 'asn'), ...defs.stance]} values={values} onChange={set} errors={errors} /></div></Card>
          <Card title={t('members.section.noc')}><div className="px-5 py-5"><Inputs fields={defs.noc} values={values} onChange={set} errors={errors} /></div></Card>
        </>
      )}
      <div className="flex flex-wrap justify-end gap-2">
        <Cancel onClick={() => void go('/members')} />
        <Button type="submit" kind={associate ? 'primary' : 'plain'} disabled={save.isPending} onClick={() => { then.current = 'member' }}>{t(associate ? 'members.create' : 'members.createOnly')}</Button>
        {!associate && <Button type="submit" kind="primary" disabled={save.isPending} onClick={() => { then.current = 'port' }}>{t('members.createAndPort')}</Button>}
      </div>
    </Form>
  )
}
