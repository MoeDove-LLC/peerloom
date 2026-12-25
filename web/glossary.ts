
type Language = 'en' | 'zh'
type Rule = {
  language: Language
  /** What nobody should read. */
  not: RegExp
  use: string
  /** Texts where the word means something else, by their keys. "ports.lag*" stands for all keys that begin that way. */
  except?: string[]
}

// One word per thing, in each language. The people who run the exchange are
// 运营人员, those who manage a member 管理员, its customers 会员.
export const glossary: Rule[] = [
  { language: 'zh', not: /成员/, use: '会员 (成员 is only a link of a LAG)', except: ['ports.lag*', 'ports.core.lag*', 'ports.warning.lag*', 'network.vendors.lag*'] },
  { language: 'zh', not: /客户(?!端)/, use: '会员', except: ['platform.setting.members.billedByReseller'] },
  { language: 'zh', not: /管理者/, use: '管理员' },
  { language: 'zh', not: /操作员|工作人员|内部人员|运营者/, use: '运营人员' },
  { language: 'zh', not: /经销|转售|代理商/, use: '分销' },
  { language: 'zh', not: /交叉连接|交叉互联/, use: '跳线' },
  { language: 'zh', not: /等待(接线|布线|线缆|连线)/, use: '等待跳线' },
  // Whether a link has light is something else than the state of a port.
  { language: 'zh', not: /已接通|已连接/, use: '已连通', except: ['ports.up', 'ports.core.upOf'] },
  { language: 'zh', not: /交换平台|基础架构/, use: '基础设施' },
  { language: 'zh', not: /(?<!基础)设施|数据中心/, use: '机房' },
  { language: 'zh', not: /网段/, use: '子网' },
  { language: 'zh', not: /前缀上限|前缀数量上限/, use: '最大前缀数' },
  { language: 'zh', not: /授权函|委托书/, use: '授权书' },
  { language: 'zh', not: /反向 ?DNS|反解/, use: '反向解析' },
  { language: 'zh', not: /(MD5|BGP) 密码/, use: 'MD5 密钥' },
  { language: 'en', not: /\b(MD5|BGP) passwords?\b/i, use: 'MD5 key' },
  // The network of the reader is 你们, the reader alone 你. Letters between two companies may be more formal.
  { language: 'zh', not: /贵方|贵单位/, use: '你们' },
  { language: 'zh', not: /路由采集器|路由器服务器/, use: '路由收集器, 路由服务器' },
  // The interface speaks to a member as 你们 and to its reader as 你. Letters may be more formal.
  { language: 'zh', not: /本单位|贵单位|贵方|贵公司/, use: '你们' },
  { language: 'en', not: /\bcustomers?\b/i, use: 'member', except: ['platform.setting.members.billedByReseller'] },
  { language: 'en', not: /\b(awaiting|waiting for)( the)? cable\b|\bwaiting for cross-connect\b/i, use: 'Awaiting cross-connect', except: ['ports.explain.awaitingxconnect'] },
  { language: 'en', not: /\b(cross connects?|crossconnects?|x-?connects?)\b/i, use: 'cross-connect' },
  { language: 'en', not: /\bcabinets?\b/i, use: 'rack', except: ['network.racks.intro'] },
  { language: 'en', not: /\bswitchports?\b/i, use: 'switch port' },
  { language: 'en', not: /\bcore bundles?\b/i, use: 'core link' },
  { language: 'en', not: /\bprefix limit\b/i, use: 'Maximum prefixes' },
  { language: 'en', not: /\b[KMGT]b\/s\b|\b[kmgt]bps\b/i, use: 'Gbit/s' },
  { language: 'zh', not: /\b[KMGT]b\/s\b|\b[kmgt]bps\b/i, use: 'Gbit/s' },
]

const covers = (pattern: string, key: string) => (pattern.endsWith('*') ? key.startsWith(pattern.slice(0, -1)) : key === pattern)
/** Every text of a language that uses a word outside the glossary, one line each. */
export function misnamed(language: Language, texts: Iterable<[string, string]>): string[] {
  const rules = glossary.filter((r) => r.language === language)
  return [...texts].flatMap(([key, text]) => rules.filter((r) => r.not.test(text) && !r.except?.some((e) => covers(e, key))).map((r) => `${language} ${key}: "${r.not.exec(text)![0]}" should be ${r.use}`))
}
