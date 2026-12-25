/** The server of RADB keeps copies of the large registries, so all of these are asked there. */
export const registryHost = 'whois.radb.net'
/** What exchanges usually ask, for the list in the form of a source. Nothing here is asked before somebody saves one. */
export const wellKnown = ['RIPE', 'RIPE,RIPE-NONAUTH', 'ARIN', 'APNIC', 'LACNIC', 'AFRINIC', 'RADB', 'ALTDB', 'LEVEL3', 'RADB,RIPE', 'RADB,ARIN', 'RIPE,ARIN', 'RADB,APNIC,ARIN']
