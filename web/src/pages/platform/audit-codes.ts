// What the activity log holds as a code instead of a name, by the field without
// capitals and dots: the earlier platform wrote "peeringpolicy" for the same
// thing. Several areas use "kind", so each is tried in turn. A star stands for
// the code where it is not the last part of the key. internal/api/audit_words_test.go
// reads this list and names what is missing.
const groups: Record<string, string[]> = {
  state: ['platform.state', 'routing.state'], linkstate: ['platform.state'], statea: ['platform.state'], stateb: ['platform.state'], role: ['people.role', 'network.role'], minrole: ['platform.documents.role'], status: ['members.status'],
  kind: ['members.kind', 'routing.kindOf', 'ports.core', 'platform.auditCode'], peeringpolicy: ['members.policy'], nochours: ['members.hours'], billinginvoicemethod: ['members.invoice'], billingfrequency: ['members.frequency'],
  software: ['routing.software'], lookingglassaccess: ['routing.access'], cable: ['patch.cable'], connector: ['patch.connector'], chargeable: ['patch.charge'], defaultchargeable: ['patch.charge'], ownedby: ['patch.owner'], mark: ['peering.mark'],
  advertise: ['routing.rules.advertiseAction'], receive: ['routing.rules.receiveAction'], membermacs: ['ports.settings.memberMacs_*'], countsfrom: ['network.racks'], mounted: ['patch.panel'], colonumbering: ['platform.auditCode'],
  language: ['platform.settings.audience', 'patch.settings'], duplex: ['ports'], security: ['people.smtp'], notemail: ['post.notices'], follow: ['platform.auditCode'], mail: ['patch.mail.kind'], key: ['ports.check'], result: ['ports.result'], oper: ['network.oper'], admin: ['network.oper'],
  flowcontrol: ['network.consoleConnections.flow'], parity: ['network.consoleConnections.*Parity'], md5changed: ['platform.auditField'],
  // Of a secret, the log only says that there is one.
  password: ['platform.auditCode'], apikey: ['platform.auditCode'], accesskey: ['platform.auditCode'], community: ['platform.auditCode'], md5: ['platform.auditCode'],
  memberrules: ['routing.settings.rulesBy'],
  target: ['templates.output', 'templates.place', 'templates.mail'], routerkind: ['routing.kindOf'],
  peeringdbnewpeople: ['platform.settingOption.peeringdb.newPeople'],
  trafficmrtgformat: ['platform.settingOption.traffic.mrtgFormat'], trafficflowmacs: ['platform.settingOption.traffic.flowMacs'],
  peeringdbclientsecret: ['platform.auditCode'],
  type: ['registry.type'], channel: ['registry.channel'], members: ['registry.members'], style: ['registry.style'], outcome: ['registry.result'],
  ripekey: ['platform.auditCode'], ripetestkey: ['platform.auditCode'],
  counted: ['reports.counted'], weekday: ['reports.day'],
  token: ['platform.auditCode'], choice: ['platform.auditCode'], records: ['platform.auditCode'],
}
export const bare = (code: string) => code.replace(/[^a-z\d]/gi, '').toLowerCase()
/** "Ethernet1 role" is the role of one of many ports, "peeringdb.apiKey" a setting. */
export const last = (field: string) => field.slice(Math.max(field.lastIndexOf(' '), field.lastIndexOf('.')) + 1)

/** The texts that may say what a stored value means, best first. */
export function codeTexts(field: string, value: string): string[] {
  if (!/^\w[\w -]*$/.test(value)) return []
  const code = value.replaceAll(' ', '_')
  // Settings that say who may see something: "traffic.members", "peering.matrix".
  const audience = field.includes('.') && ['public', 'viewer', 'manager', 'operator', 'own'].includes(value) ? ['platform.settings.audience'] : []
  return [...(groups[bare(field)] ?? groups[bare(last(field))] ?? []), ...audience].map((g) => (g.includes('*') ? g.replace('*', code) : `${g}.${code}`))
}
