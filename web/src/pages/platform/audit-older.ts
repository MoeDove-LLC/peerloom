// After a move from IXP Manager the log also holds the entries that it wrote:
// with its own names for fields, and with numbers where this program has words.

const pairs = (list: string) => { const w = list.trim().split(/\s+/); return w.flatMap((k, i) => (i % 2 ? [] : [[k, w[i + 1]!] as const])) }

/** Its fields without capitals and underscores, and the field of the same meaning here. */
export const olderFields = new Map(pairs(`
  noc24hphone nocPhone24h nocwww nocUrl peeringmacro asSetV4 peeringmacrov6 asSetV6 reseller resellerId jurisdiction company.jurisdiction
  address1 company.address1 address2 company.address2 address3 company.address3 towncity city postcode company.postcode
  billingcontactname billing.contactName billingaddress1 billing.address1 billingaddress2 billing.address2 billingaddress3 billing.address3
  billingtowncity city billingpostcode billing.postcode billingcountry country billingemail billing.email billingtelephone billing.phone
  purchaseordernumber billing.purchaseOrderNumber invoicemethod billing.invoiceMethod invoiceemail billing.invoiceEmail vatrate billing.vatRate vatnumber billing.vatNumber billingfrequency billing.frequency
  note body displayas label internalonly internal limitedto maxPerMember cabinetid rackId descr description
  authorisedmobile mobile nologinuntil blockedUntil privs role lastloginfrom lastUsedIp secret password tokenidentifier identifier tokenhash api_key failcount password_fail_count expires expiresAt allowedips networks lastseenat lastUsedAt lastseenfrom lastUsedIp
  isprimary primary peeringdbixid peeringdbId ixfixid ixfId excludefromixfexport hideFromIxf pdbfacilityid peeringdbId locationid facilityId colocation coloReference cololocation coloReference ucountsfrom countsFrom bundlename lagPrefix
  ipv4addr ipv4 ipv6addr ipv6 snmppasswd community serialnumber serial lastpolled polledAt mgmtmacaddress mac snmpenginetime snmp_system_uptime
  ifname name ifalias alias ifhighspeed speedMbps ifmtu mtu ifphysaddress mac ifadminstatus admin ifoperstatus oper iflastchange lastChangeAt lastsnmppoll polledAt lagifindex lag
  mautype optic maustate state mauavailability availability maujacktype jack mauautonegsupported autonegSupported mauautonegadminstate autonegEnabled
  consoleserverid serverId number id peeringmatrix inMatrix peeringmanager inPeeringTool exporttoixf exportIxf network subnet
  channelgroup lagNumber lagframing lag fastlacp lacpFast ratelimit RateLimitMbps fanoutphysicalinterfaceid Fanout mcastenabled multicast bgpmd5secret hasMd5 dstip ip dstport udpPort
  maxbgpprefix maxprefixes physicalinterfaceid portId ipv4subnet subnet ipv6subnet subnet coreinterfacesideaid a coreinterfacesidebid b
  api lookingGlassUrl lgaccess lookingGlassAccess bgplc largeCommunities lastupdatestarted startedAt lastupdated updatedAt pauseupdates paused operatingsystem os operatingsystemversion osVersion rfc1997passthru passWellKnown
  cabletype cable connectortype connector installationdate installedOn colopptype coloNumbering locationnotes notes mountedat mounted
  assignedat assignedOn connectedat connectedOn ceaserequestedat ceaseRequestedOn duplexmasterid pairNumber loacode slug patchpanelportid patchPort
  uploadedat createdAt uploadedby createdBy isprivate private storagelocation path parentdirid parentId docstorecustomerdirectoryid folderId`))

const role = '0 public 1 viewer 2 manager 3 operator', charge = '1 yes 2 no 3 half 4 other', filter = 'AS_IS as_is NO_ADVERTISE deny PREPEND_ONCE prepend1 PREPEND_TWICE prepend2 PREPEND_THRICE prepend3'
/** Its choices by record type and field: the group of texts, then each stored value and the last part of its key. */
const codes = new Map(Object.entries({
  'member type': ['members.kind', '1 full 2 associate 3 internal 4 probono'], 'member status': ['members.status', '1 normal 2 not_connected 3 suspended'],
  'company_billing_detail invoicemethod': ['members.invoice', 'EMAIL email POST post'], 'company_billing_detail billingfrequency': ['members.frequency', 'MONTHLY monthly 2MONTHLY bimonthly QUARTERLY quarterly HALFYEARLY half_yearly ANNUALLY annually NOBILLING none'],
  'user privs': ['people.role', role], 'membership privs': ['people.role', role], 'document minprivs': ['platform.documents.role', role], 'router lgaccess': ['routing.access', role],
  'rack ucountsfrom': ['network.racks', '1 top 2 bottom'], 'switch_port type': ['network.role', '0 unset 1 peering 2 monitor 3 core 4 other 5 management 6 fanout 7 reseller'],
  'console_connection parity': ['network.consoleConnections', '1 evenParity 2 oddParity 3 noneParity'], 'console_connection flowcontrol': ['network.consoleConnections.flow', '1 none 2 rtscts 3 xonxoff'],
  'port_link status': ['platform.state', '1 connected 2 disabled 3 notconnected 4 awaitingxconnect 5 quarantine'], 'core_bundle type': ['ports.core', '1 ecmp 2 l2-lag 3 l3-lag'],
  'router type': ['routing.kindOf', '1 server 2 collector 3 as112 99 other'], 'router software': ['routing.software', '1 bird1 2 quagga 3 frr 4 openbgpd 5 cisco 6 bird2 7 bird3 99 other'],
  'rs_rule actionadvertise': ['routing.rules.advertiseAction', filter], 'rs_rule actionreceive': ['routing.rules.receiveAction', filter],
  'patch_panel cabletype': ['patch.cable', '1 utp 2 smf 3 mmf 999 other'], 'patch_panel connectortype': ['patch.connector', '1 rj45 2 sc 3 lc 4 mu 999 other'],
  'patch_panel colopptype': ['platform.auditCode', '0 simplex 1 duplex'], 'patch_panel mountedat': ['patch.panel', '1 front 2 rear'], 'patch_panel chargeable': ['patch.charge', charge], 'patch_port chargeable': ['patch.charge', charge],
  'patch_port state': ['platform.state', '1 available 2 awaiting_xconnect 3 connected 4 awaiting_cease 5 ceased 6 broken 7 reserved 8 prewired 999 other'], 'patch_port ownedby': ['patch.owner', '1 member 2 ixp 3 provider 4 facility 5 other'],
}).map(([where, [group, list]]) => [where, new Map(pairs(list!).map(([v, key]) => [v, `${group}.${key}`]))]))

/** The key of the text for a choice of the older system. field: without capitals and underscores. */
export const olderCode = (entity: string, field: string, value: unknown) => codes.get(`${entity === 'route_server_filter_prod' ? 'rs_rule' : entity} ${field}`)?.get(String(value))
