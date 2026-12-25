/** Exchanges that publish the list of their members, as suggestions for the form. The numbers are those in their files. */
const inex = 'https://www.inex.ie/ixp/api/v4/member-export/ixf/1.0'
const linx = 'https://portal.linx.net/members.json'
export const known: { name: string; url: string; ixpId: number }[] = [
  { name: 'INEX LAN1', url: inex, ixpId: 1 }, { name: 'INEX LAN2', url: inex, ixpId: 2 }, { name: 'INEX LAN3', url: inex, ixpId: 3 },
  { name: 'LONAP', url: 'https://portal.lonap.net/api/v4/member-export/ixf/1.0', ixpId: 1 },
  ...['LON1', 'LON2', 'Manchester', 'Scotland', 'NoVA', 'Wales', 'JED-IX', 'ManxIX'].map((lan, i) => ({ name: `LINX ${lan}`, url: linx, ixpId: i })),
]
