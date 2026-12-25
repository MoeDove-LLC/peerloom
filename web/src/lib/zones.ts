// How Chinese readers look for a time zone: by the city or the country, while
// the zones are named in English. The first name is shown beside the zone.
// Other zones are found by their English names only.
const chinese = `
Asia/Shanghai 上海 北京 广州 深圳 天津 重庆 成都 武汉 杭州 南京 西安 中国
Asia/Urumqi 乌鲁木齐 新疆
Asia/Hong_Kong 香港
Asia/Macau 澳门
Asia/Taipei 台北 台湾
Asia/Tokyo 东京 大阪 日本
Asia/Seoul 首尔 釜山 韩国
Asia/Pyongyang 平壤 朝鲜
Asia/Singapore 新加坡
Asia/Kuala_Lumpur 吉隆坡 马来西亚
Asia/Kuching 古晋
Asia/Bangkok 曼谷 泰国
Asia/Jakarta 雅加达 印度尼西亚 印尼
Asia/Makassar 望加锡 巴厘岛
Asia/Manila 马尼拉 菲律宾
Asia/Saigon Asia/Ho_Chi_Minh 胡志明市 河内 越南
Asia/Phnom_Penh 金边 柬埔寨
Asia/Vientiane 万象 老挝
Asia/Rangoon Asia/Yangon 仰光 缅甸
Asia/Brunei 文莱
Asia/Ulaanbaatar 乌兰巴托 蒙古
Asia/Calcutta Asia/Kolkata 加尔各答 孟买 新德里 德里 班加罗尔 印度
Asia/Dhaka 达卡 孟加拉国
Asia/Colombo 科伦坡 斯里兰卡
Asia/Katmandu Asia/Kathmandu 加德满都 尼泊尔
Asia/Karachi 卡拉奇 伊斯兰堡 巴基斯坦
Asia/Kabul 喀布尔 阿富汗
Asia/Tashkent 塔什干 乌兹别克斯坦
Asia/Almaty 阿拉木图 阿斯塔纳 哈萨克斯坦
Asia/Bishkek 比什凯克 吉尔吉斯斯坦
Asia/Dubai 迪拜 阿布扎比 阿联酋
Asia/Riyadh 利雅得 沙特阿拉伯
Asia/Qatar 多哈 卡塔尔
Asia/Kuwait 科威特
Asia/Bahrain 巴林
Asia/Muscat 马斯喀特 阿曼
Asia/Baghdad 巴格达 伊拉克
Asia/Tehran 德黑兰 伊朗
Asia/Jerusalem 耶路撒冷 特拉维夫 以色列
Asia/Beirut 贝鲁特 黎巴嫩
Asia/Amman 安曼 约旦
Asia/Tbilisi 第比利斯 格鲁吉亚
Asia/Yerevan 埃里温 亚美尼亚
Asia/Baku 巴库 阿塞拜疆
Asia/Vladivostok 海参崴 符拉迪沃斯托克
Asia/Novosibirsk 新西伯利亚
Asia/Yekaterinburg 叶卡捷琳堡
Europe/London 伦敦 曼彻斯特 英国
Europe/Dublin 都柏林 爱尔兰
Europe/Lisbon 里斯本 葡萄牙
Europe/Madrid 马德里 巴塞罗那 西班牙
Europe/Paris 巴黎 马赛 法国
Europe/Brussels 布鲁塞尔 比利时
Europe/Amsterdam 阿姆斯特丹 荷兰
Europe/Luxembourg 卢森堡
Europe/Berlin 柏林 法兰克福 慕尼黑 汉堡 德国
Europe/Zurich 苏黎世 日内瓦 瑞士
Europe/Vienna 维也纳 奥地利
Europe/Rome 罗马 米兰 意大利
Europe/Copenhagen 哥本哈根 丹麦
Europe/Oslo 奥斯陆 挪威
Europe/Stockholm 斯德哥尔摩 瑞典
Europe/Helsinki 赫尔辛基 芬兰
Europe/Tallinn 塔林 爱沙尼亚
Europe/Riga 里加 拉脱维亚
Europe/Vilnius 维尔纽斯 立陶宛
Europe/Warsaw 华沙 波兰
Europe/Prague 布拉格 捷克
Europe/Bratislava 布拉迪斯拉发 斯洛伐克
Europe/Budapest 布达佩斯 匈牙利
Europe/Ljubljana 卢布尔雅那 斯洛文尼亚
Europe/Zagreb 萨格勒布 克罗地亚
Europe/Belgrade 贝尔格莱德 塞尔维亚
Europe/Sofia 索非亚 保加利亚
Europe/Bucharest 布加勒斯特 罗马尼亚
Europe/Athens 雅典 希腊
Europe/Istanbul 伊斯坦布尔 安卡拉 土耳其
Europe/Kiev Europe/Kyiv 基辅 乌克兰
Europe/Minsk 明斯克 白俄罗斯
Europe/Moscow 莫斯科 圣彼得堡 俄罗斯
Atlantic/Reykjavik 雷克雅未克 冰岛
Africa/Cairo 开罗 埃及
Africa/Casablanca 卡萨布兰卡 摩洛哥
Africa/Algiers 阿尔及尔 阿尔及利亚
Africa/Tunis 突尼斯
Africa/Lagos 拉各斯 尼日利亚
Africa/Accra 阿克拉 加纳
Africa/Nairobi 内罗毕 肯尼亚
Africa/Addis_Ababa 亚的斯亚贝巴 埃塞俄比亚
Africa/Johannesburg 约翰内斯堡 开普敦 南非
America/New_York 纽约 华盛顿 迈阿密 亚特兰大 波士顿 美国东部
America/Chicago 芝加哥 达拉斯 休斯敦 美国中部
America/Denver 丹佛 美国山区
America/Phoenix 凤凰城
America/Los_Angeles 洛杉矶 旧金山 西雅图 圣何塞 美国西部
America/Anchorage 安克雷奇 阿拉斯加
Pacific/Honolulu 檀香山 火奴鲁鲁 夏威夷
America/Toronto 多伦多 蒙特利尔 渥太华 加拿大
America/Vancouver 温哥华
America/Mexico_City 墨西哥城 墨西哥
America/Panama 巴拿马
America/Bogota 波哥大 哥伦比亚
America/Lima 利马 秘鲁
America/Caracas 加拉加斯 委内瑞拉
America/Santiago 圣地亚哥 智利
America/Sao_Paulo 圣保罗 里约热内卢 巴西
America/Buenos_Aires America/Argentina/Buenos_Aires 布宜诺斯艾利斯 阿根廷
America/Montevideo 蒙得维的亚 乌拉圭
Australia/Sydney 悉尼 堪培拉 澳大利亚
Australia/Melbourne 墨尔本
Australia/Brisbane 布里斯班
Australia/Adelaide 阿德莱德
Australia/Perth 珀斯
Pacific/Auckland 奥克兰 惠灵顿 新西兰
Pacific/Fiji 斐济`

/** Chinese names by zone. Some browsers use the older name of a zone, others the newer one. */
export const zoneNames = new Map(chinese.trim().split('\n').flatMap((line) => {
  const words = line.split(' ')
  const names = words.filter((w) => !w.includes('/'))
  return words.filter((w) => w.includes('/')).map((zone) => [zone, names] as const)
}))

/** Every time zone for a chooser, and the one that is stored under whatever name. */
export function zoneItems(stored: string, language: string) {
  const zones = ['UTC', ...Intl.supportedValuesOf('timeZone')]
  return (zones.includes(stored) ? zones : [stored, ...zones]).map((z) => ({
    value: z, label: z, detail: language === 'zh' ? zoneNames.get(z)?.[0] : undefined, words: [z.replaceAll(/[/_]/g, ' '), ...(zoneNames.get(z) ?? [])].join(' '),
  }))
}
/** Where this browser is. Empty when it does not know or only counts in UTC. */
export function browserZone() {
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone ?? ''
  return /^(Etc\/)?(UTC|UCT|GMT|Unknown)$/.test(zone) ? '' : zone
}
