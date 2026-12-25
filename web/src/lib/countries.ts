// The codes of ISO 3166-1 in use. internal/country has the same list, and
// web/shared_test.go compares the two.
export const countries = `
AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BV BW BY BZ
CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FK FM FO FR
GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO JP
KE KG KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX MY MZ
NA NC NE NF NG NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW
SA SB SC SD SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TW TZ
UA UG UM US UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM ZW`.trim().split(/\s+/)

const names = { en: new Intl.DisplayNames('en', { type: 'region', fallback: 'none' }), zh: new Intl.DisplayNames('zh-CN', { type: 'region', fallback: 'none' }) }
/** The name of a country in the reader's language. A code that is none stands for itself. */
export function countryName(code: string, language: string): string {
  return (countries.includes(code) && names[language === 'zh' ? 'zh' : 'en'].of(code)) || code
}
/** Every country with its name, sorted by it. words has both languages and the code, so that a search finds either. */
export function countryList(language: string) {
  const list = countries.map((code) => ({ code, name: countryName(code, language), words: `${code} ${countryName(code, 'en')} ${countryName(code, 'zh')}` }))
  return list.sort((a, b) => a.name.localeCompare(b.name, language === 'zh' ? 'zh-CN' : 'en'))
}
