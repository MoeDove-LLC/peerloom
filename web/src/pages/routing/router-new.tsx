import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '@/lib/api'
import { useFresh } from '@/lib/fresh'
import { type Common, PolicyFields, type RouterOptions, ServiceFields, useRouterOptions } from '@/pages/routing/router-form'
import { Loaded, Panel, Select, fieldsOf, useGo, useTexts } from '@/pages/routing/kit'
import type { Router } from '@/pages/routing/routers'
import { Button, buttonClass } from '@/ui/button'
import { Field } from '@/ui/field'
import { Cancel, Form, useForm } from '@/ui/form'
import { PageLink } from '@/ui/link'
import { Empty, Notice } from '@/ui/notice'
import { Page } from '@/ui/page'

type Row = { handle: string; name: string; shortName: string; routerId: string; peeringIp: string; mgmtHost: string; lookingGlassUrl: string }
const spots = [{ server: 1, family: 4 }, { server: 1, family: 6 }, { server: 2, family: 4 }, { server: 2, family: 6 }] as const
const key = (s: { server: number; family: number }) => `${s.server}-${s.family}`

export function NewRoutersPage() {
  const { t } = useTranslation()
  const options = useRouterOptions()
  // The form starts with the first VLAN, which may have been added a moment ago.
  const fresh = useFresh(options)
  return (
    <Page title={t('routing.new.title')} intro={t('routing.new.intro')} back={{ to: '/network/routers', label: t('routing.router.title') }}>
      {!fresh ? <Loaded query={{ ...options, data: undefined } as typeof options}>{() => null}</Loaded>
        : fresh.vlans.length === 0 ? <Panel><Empty title={t('routing.new.noVlan')} hint={t('routing.new.noVlanHint')} action={<PageLink to="/network/vlans#new" className={buttonClass('primary')}>{t('ports.vlans.add')}</PageLink>} /></Panel>
        : <SetForm options={fresh} />}
    </Page>
  )
}

function SetForm({ options }: { options: RouterOptions }) {
  const { t } = useTranslation()
  const text = useTexts()
  const go = useGo()
  const client = useQueryClient()
  const form = useForm()
  const [v, setV] = useState<Common>({ vlanId: options.vlans[0]!.id, kind: 'server', asn: options.routers.find((r) => r.kind === 'server')?.asn ?? 0, software: 'bird2', softwareVersion: '', lookingGlassAccess: 'public', quarantine: false, largeCommunities: true, rpki: options.rtrConfigured, passWellKnown: true, skipMd5: false })
  // Members lose nothing while the only collector is updated.
  const [chosenServers, setServers] = useState(0)
  const servers = chosenServers || (v.kind === 'collector' ? 1 : 2)
  const [families, setFamilies] = useState('46')
  // Only what somebody typed is kept; everything else follows the choices above.
  const [typed, setTyped] = useState<Record<string, Partial<Row>>>({})
  const vlan = options.vlans.find((x) => x.id === v.vlanId)
  const short = { server: 'rs', collector: 'rc', as112: 'as112', other: 'router' }[v.kind] ?? 'router'
  const chosen = spots.filter((s) => s.server <= servers && families.includes(String(s.family)))
  const row = (s: (typeof spots)[number]): Row => {
    const mine = typed[key(s)] ?? {}
    const lan = (vlan?.configName ?? '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '')
    const label = `${short.toUpperCase()}${s.server}`
    return {
      handle: [`${short}${s.server}`, lan, `ipv${s.family}`].filter(Boolean).join('-'), name: `${label} ${vlan?.name ?? ''} IPv${s.family}`.replace(/ +/g, ' '), shortName: `${label} v${s.family}`,
      // The usual router ID is the server's own IPv4 address on this VLAN.
      peeringIp: '', routerId: typed[`${s.server}-4`]?.peeringIp ?? '', mgmtHost: typed[`${s.server}-${s.family === 6 ? 4 : 6}`]?.mgmtHost ?? '', lookingGlassUrl: '', ...mine,
    }
  }
  const save = useMutation({
    mutationFn: () => api<{ items: Router[] }>('/routers/set', { body: { ...v, routers: chosen.map((s) => ({ server: s.server, family: s.family, ...row(s) })) } }),
    onSuccess: (r) => { form.saved(r.items.map((x) => x.name).join(', '), 'added'); void client.invalidateQueries({ queryKey: ['routing'] }); go(`/network/routers/${r.items[0]!.id}`, { tab: 'setup' }) },
  })
  const errors = fieldsOf(save.error)
  const change = (more: Partial<Common>) => setV({ ...v, ...more })
  return (
    <Form form={form} error={save.error} onSubmit={() => save.mutate()} className="space-y-5">
      {save.isError && <Notice tone="bad">{text.error(save.error)}</Notice>}
      <Panel title={t('routing.new.service')}>
        <div className="space-y-5">
          <ServiceFields value={v} onChange={change} error={(n) => text.field(errors[n])} options={options} />
          <div className="grid gap-5 sm:grid-cols-2">
            <Select label={t('routing.new.servers')} value={servers} options={[{ value: 2, label: t(v.kind === 'server' ? 'routing.new.two' : 'routing.new.twoPlain') }, { value: 1, label: t('routing.new.one') }]} hint={t(servers === 2 ? 'routing.new.twoHint' : v.kind === 'collector' ? 'routing.new.oneCollector' : 'routing.new.oneHint')} onChange={(e) => setServers(Number(e.target.value))} />
            <Select label={t('routing.new.families')} value={families} options={[{ value: '46', label: 'IPv4 + IPv6' }, { value: '4', label: 'IPv4' }, { value: '6', label: 'IPv6' }]} hint={t('routing.new.familiesHint')} onChange={(e) => setFamilies(e.target.value)} />
          </div>
        </div>
      </Panel>
      {chosen.map((s, i) => {
        const r = row(s)
        const input = (name: keyof Row, extra: Partial<Parameters<typeof Field>[0]> = {}) => (
          <Field label={t(`routing.router.${name}`)} value={r[name]} error={text.field(errors[`routers.${i}.${name}`])} onChange={(e) => setTyped({ ...typed, [key(s)]: { ...typed[key(s)], [name]: e.target.value } })} {...extra} />
        )
        const subnet = s.family === 4 ? vlan?.subnet4 : vlan?.subnet6
        return (
          <Panel key={key(s)} title={t('routing.new.server', { n: s.server, family: s.family })} hint={servers === 2 ? t('routing.new.pairedWith', { n: 3 - s.server, family: s.family }) : undefined}>
            <div className="grid gap-5 sm:grid-cols-2">
              {input('peeringIp', { required: true, mono: true, hint: subnet ? t('routing.new.within', { subnet }) : t('routing.new.noSubnet') })}
              {input('routerId', { required: true, mono: true, hint: t('routing.router.routerIdHint') })}
              {input('handle', { required: true, mono: true, hint: t('routing.router.handleHint') })}
              {input('name', { required: true })}
              {input('shortName', { required: true })}
              {input('mgmtHost', { mono: true })}
              {input('lookingGlassUrl', { mono: true, className: 'sm:col-span-2', placeholder: 'http://rs1.example.net/rs1-ipv4/api', hint: t('routing.router.lookingGlassUrlHint') })}
            </div>
          </Panel>
        )
      })}
      <Panel title={t('routing.new.policy')}><PolicyFields value={v} onChange={change} error={(n) => text.field(errors[n])} options={options} /></Panel>
      <div className="flex justify-end gap-2">
        <Cancel onClick={() => go('/network/routers')} />
        <Button type="submit" kind="primary" disabled={save.isPending}>{t('routing.new.create', { count: chosen.length })}</Button>
      </div>
    </Form>
  )
}
