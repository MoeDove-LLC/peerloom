/** What a new exchange sets up, by the steps of internal/api/platform_home.go. "#new" opens the form of a list page. */
export const setupPages: Record<string, string> = {
  exchange: '/settings?section=exchange',
  mail: '/settings/mail',
  facility: '/network/facilities#new',
  rack: '/network/racks#new',
  infrastructure: '/network/infrastructures#new',
  switch: '/network/switches/new',
  panel: '/network/panels#new',
  vlan: '/network/vlans#new',
  irr: '/settings/irr-sources#new',
  router: '/network/routers/new',
  member: '/members/new',
  port: '/ports/new',
}

export type Setup = { ready: boolean; steps: { step: string; done: boolean; optional: boolean }[] }
const open = (s: { step: string; done: boolean }) => !s.done
/** What is optional can wait; the others build on each other. */
export const nextStep = ({ steps }: Setup) => (steps.find((s) => open(s) && !s.optional) ?? steps.find(open))?.step

let known: Setup | undefined
/** The home page notes how far the list is, so that a save can tell whether it has finished a step. */
export const noteSetup = (s: Setup) => { known = s }
/** The step to go on with, when the last save has finished one. Asks for nothing as long as nobody has seen the list. */
export async function stepAfter(load: () => Promise<Setup | undefined>): Promise<string | undefined> {
  const before = known?.steps.filter(open).map((s) => s.step) ?? []
  if (before.length === 0) return undefined
  const now = await load()
  if (now) known = now
  return now?.steps.some((s) => s.done && before.includes(s.step)) ? nextStep(now) : undefined
}
