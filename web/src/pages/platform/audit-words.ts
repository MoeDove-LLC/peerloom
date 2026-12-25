import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { countryName } from '@/lib/countries'
import { useFormat } from '@/lib/format'
import { bare, codeTexts, last } from '@/pages/platform/audit-codes'
import { counted } from '@/pages/platform/audit-counts'
import { differing } from '@/pages/platform/audit-diff'
import { olderCode, olderFields } from '@/pages/platform/audit-older'

type Entry = { action: string; entity: string; summary: string }
type Texts = { [key: string]: string | Texts }
/** The names of fields by their codes without capitals and dots: the earlier platform wrote "maxprefixesv6". */
function index(texts: Texts | undefined, prefix = '', out = new Map<string, string>()) {
  for (const [k, v] of Object.entries(texts ?? {})) { if (typeof v === 'object') index(v, prefix + k, out); else if (!out.has(bare(prefix + k))) out.set(bare(prefix + k), v) }
  return out
}
const moment = /^\d{4}-\d\d-\d\dT\d\d:\d\d(:\d\d(\.\d+)?)?(Z|[+-]\d\d:\d\d)$/, calendar = /^\d{4}-\d\d-\d\d$/
/** Chinese puts a space before and after a Latin word: "新建 API 密钥". */
const spaced = (s: string) => s.replace(/(\p{Script=Han})([A-Za-z\d])/gu, '$1 $2').replace(/([A-Za-z\d])(\p{Script=Han})/gu, '$1 $2')
/** An action that stands alone, as in a list of actions: "Changed the state of …". */
export const alone = (s: string) => s.replace(/[:：,]$/, '').replace(/(\b(for|to|of|as|on|in|about)|\bthe published|给|到|关于|已发布的)$/, '$1 …')
// "peeringPolicy" becomes "peering policy": for a field that has no name yet.
const spelled = (code: string) => code.replace(/([a-z\d])([A-Z])/g, '$1 $2').replaceAll('_', ' ').toLowerCase()

/** The activity log stores codes. This is the one place that knows what they are called. */
export function useAuditWords() {
  const { t, i18n } = useTranslation()
  const format = useFormat()
  return useMemo(() => {
    // exists is also true for a group of texts, such as the settings about members.
    const first = (keys: string[], otherwise: string) => { const key = keys.find((k) => typeof i18n.getResource(i18n.language, 'translation', k) === 'string'); return key ? t(key) : otherwise }
    const action = (a: string) => first([`platform.action.${a}`], spelled(a))
    const entity = (e: string) => first([`platform.entity.${e}`], spelled(e))
    const bundle = i18n.getResourceBundle(i18n.language, 'translation') as { platform?: { auditField?: Texts }; members?: { field?: Texts } } | undefined
    const known = index(bundle?.members?.field, '', index(bundle?.platform?.auditField))
    // Several groups have a field of the same name. inside: the field that holds this one.
    const named = (f: string, inside = '') => first([`platform.auditField.${inside}_${f}`, `platform.auditField.${f}`, `members.field.${f}`, `platform.setting.${f}`, `ports.settings.${f}`], known.get(bare(f)) ?? known.get(bare(olderFields.get(bare(f)) ?? '')) ?? '')
    const field = (f: string, inside?: string): string => {
      const name = named(f, inside), at = last(f), before = f.slice(0, -at.length - 1)
      if (name || at === f) return name || spelled(f)
      // The text of a letter, "info.en", and one of many ports, "Ethernet1 role".
      const letter = first([`patch.mail.kind.${before}`], '')
      if (letter) return `${letter} (${first([`platform.settings.audience.${at}`], at)})`
      return f.includes(' ') && named(at) ? `${before}: ${named(at)}` : spelled(f)
    }
    const zh = i18n.language === 'zh'
    // Lists and groups are written out, one entry to a line: "Server: 192.0.2.1, Port: 3323".
    const value = (v: unknown, f: string): string => {
      if (v === null || v === undefined || v === '') return ''
      if (typeof v === 'boolean') return t(v ? 'conflict.yes' : 'conflict.no')
      if (v === '(hidden)') return t('platform.auditCode.hidden') // a secret in an entry of the older system
      if (typeof v === 'string' && moment.test(v)) return format.time(v)
      if (typeof v === 'string' && calendar.test(v)) return format.day(v)
      if (typeof v === 'string' && /country$/i.test(f)) return countryName(v, i18n.language)
      if (typeof v === 'string' && /macs?$/i.test(f) && /^[\da-f]{12}$/.test(v)) return v.match(/../g)!.join(':')
      if (typeof v === 'string') return first(codeTexts(f, v), v)
      if (Array.isArray(v)) return v.map((x) => value(x, f)).filter(Boolean).join(v.some((x) => typeof x === 'object') ? '\n' : zh ? '、' : ', ')
      if (typeof v !== 'object') return String(v)
      // The number of a record says nothing beside its name, and nothing at all for an entry of a list.
      const spare = (k: string) => k === 'id' || k === 'version' || (k.endsWith('Id') && [k.slice(0, -2), k.replace(/Id$/, 'Name')].some((n) => (v as Record<string, unknown>)[n])) || (/^port[AB]$/.test(k) && k.replace('port', 'name') in v)
      return Object.entries(v).filter(([k]) => !spare(k)).map(([k, x]) => [field(k, f), value(x, k), x] as const).filter(([, said]) => said).map(([k, said, x]) => (typeof x === 'object' && !Array.isArray(x) ? (zh ? `${k}（${said}）` : `${k} (${said})`) : zh ? `${k}：${said}` : `${k}: ${said}`)).join(zh ? '，' : ', ')
    }
    return {
      action, entity, field,
      /** Before and after in words. Of lists and groups, only what differs. */
      pair: (f: string, [before, after]: [unknown, unknown], entity: string) => {
        const say = (v: unknown) => { const key = olderCode(entity, bare(f), v); return key ? t(key) : value(v, f) }
        const [a, b] = differing(before, after)
        return [say(a), say(b)] as const
      },
      /** "Changed port" */
      sentence: (e: Entry) => spaced(t('platform.audit.sentence', { action: action(e.action), entity: entity(e.entity) })),
      /** What the change was about. Most are names; the rest is put into words here. */
      summary: (e: Entry) => {
        if (e.entity === 'routing_settings' || e.entity === 'patch_settings') return '' // there is only one of them
        if (e.entity === 'port_link' && e.summary === 'state') return '' // what earlier entries had for the name of the port
        if (e.entity === 'setting') return first([`platform.settings.elsewhere.${e.summary}`], e.summary)
        if (e.entity === 'notice') return first([`notices.place.${e.summary}`], e.summary)
        if (e.entity === 'report') return first([`reports.name.${e.summary}`], e.summary)
        if (e.entity === 'job') return first([`platform.job.${e.summary}`], e.summary)
        if (e.entity === 'settings') return e.summary.split(', ').map((k) => first([`platform.setting.${k}`, `platform.settings.section.${k}`, `platform.settings.elsewhere.${k}`], k)).join(zh ? '、' : ', ')
        const c = counted(e)
        return c ? t(`platform.audit.${c.text}`, c.values) : e.summary
      },
    }
  }, [t, i18n, i18n.language, format])
}
