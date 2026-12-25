import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { Check, Select } from '@/pages/routing/kit'
import { type Router, routerKinds } from '@/pages/routing/routers'
import { Chooser, type Item } from '@/ui/chooser'
import { Field } from '@/ui/field'
import { PageLink } from '@/ui/link'

export type VlanOption = { id: number; name: string; configName: string; infrastructure: string; subnet4: string; subnet6: string }
export type RouterOptions = { vlans: VlanOption[]; routers: { id: number; handle: string; vlanId: number; family: number; kind: string; asn: number; pairId: number | null }[]; rtrConfigured: boolean }
export const useRouterOptions = () => useQuery({ queryKey: ['routing', 'options'], queryFn: ({ signal }) => api<RouterOptions>('/routers/options', { signal }), staleTime: 0 })

/** What all routers of one service have in common. */
export type Common = Pick<Router, 'vlanId' | 'kind' | 'asn' | 'software' | 'softwareVersion' | 'lookingGlassAccess' | 'quarantine' | 'largeCommunities' | 'rpki' | 'passWellKnown' | 'skipMd5'>
type Errors = (name: string) => string | undefined
type Props<T> = { value: T; onChange: (more: Partial<Common>) => void; error: Errors; options: RouterOptions }

export function ServiceFields<T extends Common>({ value: v, onChange, error, options }: Props<T>) {
  const { t } = useTranslation()
  const vlans: Item<number>[] = options.vlans.map((x) => ({ value: x.id, label: x.name, detail: x.infrastructure }))
  return (
    <div className="grid gap-5 sm:grid-cols-2">
      <Chooser label="VLAN" required items={vlans} value={v.vlanId || null} error={error('vlanId')} onChange={(id) => onChange({ vlanId: id ?? 0 })} />
      <Select label={t('routing.router.kind')} required value={v.kind} options={routerKinds.map((k) => ({ value: k, label: t(`routing.kindOf.${k}`) }))} error={error('kind')} hint={t(`routing.kindHint.${v.kind}`)} onChange={(e) => onChange({ kind: e.target.value })} />
      <Field label={t('routing.router.asn')} required inputMode="numeric" value={v.asn || ''} error={error('asn')} hint={v.kind === 'server' && v.asn > 65535 ? t('routing.router.asnWide') : undefined} onChange={(e) => onChange({ asn: Number(e.target.value.replace(/\D/g, '')) })} />
      <div className="grid grid-cols-2 gap-3">
        <Select label={t('routing.router.software')} required value={v.software} options={['bird2', 'bird3', 'bird1', 'frr', 'openbgpd', 'quagga', 'cisco', 'other'].map((s) => ({ value: s, label: t(`routing.software.${s}`) }))} error={error('software')} onChange={(e) => onChange({ software: e.target.value })} />
        <Field label={t('routing.router.softwareVersion')} value={v.softwareVersion} placeholder={v.software === 'bird3' ? '3.1.4' : '2.17.1'} error={error('softwareVersion')} onChange={(e) => onChange({ softwareVersion: e.target.value })} />
      </div>
      {!['bird2', 'bird3'].includes(v.software) && <p className="text-[13px] text-muted sm:col-span-2">{t('routing.router.noConfig')}</p>}
    </div>
  )
}

export function PolicyFields<T extends Common>({ value: v, onChange, error, options }: Props<T>) {
  const { t } = useTranslation()
  const box = (name: 'largeCommunities' | 'rpki' | 'passWellKnown' | 'skipMd5' | 'quarantine') => <Check label={t(`routing.router.${name}`)} hint={t(`routing.router.${name}Hint`)} checked={v[name]} error={error(name)} onChange={(e) => onChange({ [name]: e.target.checked })} />
  return (
    <div className="grid gap-5 sm:grid-cols-2">
      {box('largeCommunities')}
      <div>{box('rpki')}{!options.rtrConfigured && <p className="mt-1 ml-6.5 text-[13px]"><PageLink to="/settings/routing" target="_blank">{t('routing.router.rpkiSetUp')}</PageLink></p>}</div>
      {box('passWellKnown')}{box('skipMd5')}{box('quarantine')}
      <Select label={t('routing.router.lookingGlassAccess')} value={v.lookingGlassAccess} options={['public', 'viewer', 'manager', 'operator'].map((a) => ({ value: a, label: t(`routing.access.${a}`) }))} error={error('lookingGlassAccess')} onChange={(e) => onChange({ lookingGlassAccess: e.target.value })} />
    </div>
  )
}
