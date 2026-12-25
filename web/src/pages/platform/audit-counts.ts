// A change to several records is one entry. Its summary has the name of the
// place, numbers and fixed English words, which are put into the reader's here.
// web/test/audit.test.ts names an entry of the server that is missing.
const patterns: [entity: string, says: RegExp, text: string][] = [
  ['patch_panel', /^(?<panel>.*): (?<count>\d+) ports$/, 'panelPorts'],
  ['patch_panel', /^(?<name>.*): (?<ports>\d+) ports, (?<past>\d+) past connections, (?<files>\d+) files$/, 'panelGone'],
  ['switch_port', /^(?<panel>.*): (?<count>\d+) ports (added|changed|deleted)$/, 'panelPorts'],
  ['vlan', /^(?<name>.*) \((?<addresses>\d+) addresses, (?<rules>\d+) route server rules\)$/, 'vlanGone'],
  ['ip_address', /^(?<name>.*): (?<count>\d+) addresses added in (?<block>\S+), (?<held>\d+) already there$/, 'addressesAdded'],
  ['ip_address', /^(?<name>.*): (?<count>\d+) free addresses removed in (?<block>\S+), (?<held>\d+) kept$/, 'addressesRemoved'],
  ['ip_address', /^(?<name>.*): (?<count>\d+) addresses reserved for (?<use>.*) \((?<range>\S+ - \S+)\)$/, 'addressesReserved'],
  ['ip_address', /^(?<name>.*): (?<count>\d+) addresses released \((?<range>\S+ - \S+)\)$/, 'addressesReleased'],
  ['mail', /^(?<count>\d+) failed$/, 'failedMail'],
  ['irr', /^(?<count>\d+) members$/, 'irrMembers'],
  ['database', /^Imported (?<count>\d+) rows from database "(?<name>.*)" on server version (?<version>.*)$/, 'imported'],
]

/** The text for such an entry, by its key in platform.audit, and what stands in it. */
export function counted({ entity, summary }: { entity: string; summary: string }) {
  for (const [of, says, text] of patterns) {
    const found = of === entity && says.exec(summary)?.groups
    if (found) return { text, values: { ...found, count: Number(found.count ?? 0), range: found.range?.replace(/^(\S+) - \1$/, '$1') } }
  }
  return undefined
}
