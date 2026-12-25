import {
  BookMarked, ArrowLeftRight, Building2, Cable, ChartLine, CirclePlus, ClipboardCheck, Contact, DoorOpen, EthernetPort, GitCompareArrows, FilePlus, Image, FileCode2, KeyRound, KeySquare, Link, ListChecks, LockKeyhole, Mails, Megaphone, MapPlus, Network, Orbit, PanelTop, Plug, Router, Server, ShieldCheck, ShieldQuestionMark, Spline, Tag, Tags, UserPlus, UsersRound,
} from 'lucide-react'
import type { Icon } from '@/app/page'
import { pages } from '@/app/pages'
import type { Fn, Has } from '@/lib/functions'
import { type Role, rank } from '@/lib/session'

/**
 * What the command palette can start. "#new" opens the form on a list page,
 * which calls useNew for it. Pages decide who may open them; roles is for
 * actions that not every reader of the page may take.
 */
export type Action = {
  to: string; label: string; icon: Icon; roles?: Role[]
  /** What people type for it, in both languages. Never shown. */
  words: string
  /** Asks for a member after the action: "offboard heanet". $id in the address is its number. */
  per?: 'member'
  /** The function it belongs to, where that is not the one of its page. */
  needs?: Fn
}
const operator: Role[] = ['operator']
export const actions: Action[] = [
  { to: '/members/new', label: 'members.add', icon: UsersRound, words: 'add new create register member customer 添加 新增 新建 创建 登记 会员 客户' },
  { to: '/ports/new', label: 'ports.add', icon: Plug, words: 'set up setup add new create connect provision port interface connection 开通 添加 新增 新建 创建 端口 接口 接入' },
  { to: '/ports/new?member=$id', label: 'ports.add', icon: Plug, per: 'member', words: 'set up setup add new port for 开通 添加 新增 新建 端口' },
  { to: '/network/vlans#new', label: 'ports.vlans.add', icon: Tags, words: 'add new create vlan lan 添加 新增 新建 创建 虚拟 局域网' },
  { to: '/network/switches/new', label: 'network.switches.add', icon: EthernetPort, words: 'add new create switch device 添加 新增 新建 创建 交换机 设备' },
  { to: '/network/routers/new', label: 'routing.router.add', icon: Router, words: 'add new create router routers route server servers collector set up rs 添加 新增 新建 创建 路由器 路由服务器 路由收集器' },
  { to: '/people#new', label: 'people.add.title', icon: UserPlus, roles: operator, words: 'add new create invite person user account people staff 添加 新增 新建 创建 邀请 用户 账号 人员' },
  { to: '/people#new', label: 'people.invite.title', icon: UserPlus, roles: ['manager'], words: 'add new create invite person user account people colleague 添加 新增 新建 创建 邀请 用户 账号 同事' },
  { to: '/network/cross-connects?view=now', label: 'act.assign', icon: Cable, words: 'assign allocate add new order cross-connect crossconnect cross connect xconnect xc cable patch 分配 添加 新增 跳线 线缆' },
  { to: '/route-servers/rules', label: 'routing.rules.publishTitle', icon: ClipboardCheck, needs: 'editRules', roles: ['manager', 'operator'], words: 'publish apply add change filter route server rule rules 发布 应用 修改 路由服务器 过滤 规则' },
  { to: '/members/$id/offboarding', label: 'members.offboard.title', icon: DoorOpen, per: 'member', words: 'offboard offboarding leave remove delete close terminate member 离开 离网 退出 退网 注销 删除 会员' },
  { to: '/ports?state=quarantine', label: 'act.quarantine', icon: ShieldQuestionMark, roles: operator, words: 'quarantine quarantined test ports port in 隔离 隔离测试 端口' },
  { to: '/network/cross-connects?view=attention', label: 'act.crossConnects', icon: ListChecks, words: 'cross-connects cross connects waiting pending open work to do 等待跳线 待处理 跳线' },
  { to: '/contacts#new', label: 'members.contact.add', icon: Contact, words: 'add new create contact person noc 添加 新增 新建 创建 联系人' },
  { to: '/portal/contacts#new', label: 'members.contact.add', icon: Contact, roles: ['manager'], words: 'add new create contact person noc 添加 新增 新建 创建 联系人' },
  { to: '/network/facilities#new', label: 'facilities.add', icon: Building2, words: 'add new create facility site data centre center building location pop 添加 新增 新建 创建 机房 数据中心 场所' },
  { to: '/network/racks#new', label: 'network.racks.add', icon: Server, words: 'add new create rack cabinet 添加 新增 新建 创建 机柜' },
  { to: '/network/panels#new', label: 'patch.panel.add', icon: PanelTop, words: 'add new create patch panel odf 添加 新增 新建 创建 配线架' },
  { to: '/network/infrastructures#new', label: 'network.infrastructures.add', icon: Network, words: 'add new create infrastructure fabric lan 添加 新增 新建 创建 基础设施' },
  { to: '/network/core-links/new', label: 'ports.core.add', icon: Spline, words: 'add new create core link bundle trunk backbone 添加 新增 新建 创建 核心链路 骨干' },
  { to: '/account/api-keys#new', label: 'people.keys.add', icon: KeyRound, words: 'add new create api key token 添加 新增 新建 创建 密钥 令牌' },
  { to: '/account/app-passwords#new', label: 'access.apps.add', icon: KeySquare, words: 'add new create application app password radius tacacs device switch login 添加 新增 新建 创建 应用密码 网络设备 登录' },
  { to: '/settings/mailing-lists#new', label: 'access.lists.add', icon: Mails, words: 'add new create mailing list mailman newsletter subscribers 添加 新增 新建 创建 邮件列表 订阅 群发' },
  { to: '/account/security', label: 'people.password.submit', icon: LockKeyhole, words: 'change new set password passphrase 修改 更改 更换 设置 新 密码 口令' },
  { to: '/account/security', label: 'people.twoStep.title', icon: ShieldCheck, words: 'set up turn on off two-step two step factor 2fa mfa totp authenticator app recovery codes code 开启 关闭 两步验证 双重 验证器 验证码 恢复码' },
  { to: '/ports', label: 'act.macs', icon: Tag, roles: ['viewer', 'manager'], words: 'add change my mac macs address addresses hardware ethernet card 添加 修改 我的 物理 硬件 网卡 MAC 地址' },
  { to: '/settings/registry-objects#new', label: 'registry.add', icon: BookMarked, words: 'add new create registry object as-set aut-num ripe radb irr rpsl 添加 新增 新建 创建 注册库 对象' },
  { to: '/comparison#new', label: 'registry.source.add', icon: GitCompareArrows, words: 'add new create compare exchange other ixp ix-f members 添加 新增 新建 创建 比较 对比 交换中心' },
  { to: '/settings?section=traffic', label: 'platform.settings.section.traffic', icon: ChartLine, words: 'traffic statistics settings graphs who may see public mrtg smokeping 流量 统计 设置 图表 谁可以查看 公开' },
  { to: '/settings/pages/new', label: 'content.page.add', icon: FilePlus, words: 'add new create write page pages text website 添加 新增 新建 创建 撰写 页面 网页' },
  { to: '/settings?section=exchange', label: 'content.site.title', icon: Image, words: 'logo of the exchange our own upload change picture 交换中心 标志 徽标 图片 上传 更换' },
  { to: '/members?view=logos', label: 'content.gallery.title', icon: Image, roles: operator, words: 'logo logos picture pictures gallery of members 标志 徽标 图片 会员' },
  { to: '/portal/company', label: 'content.logo.title', icon: Image, needs: 'logos', roles: ['viewer', 'manager'], words: 'logo our picture upload change replace remove 我们的 标志 徽标 图片 上传 更换 移除' },
  { to: '/settings/notices', label: 'notices.act', icon: Megaphone, words: 'write add new edit change notice announcement message text banner home page sign-in login footer maintenance 撰写 添加 新增 修改 公告 通知 横幅 首页 登录 页脚 维护' },
  { to: '/settings/notices#new', label: 'notices.links.add', icon: Link, words: 'add new create link links menu website wiki url 添加 新增 新建 创建 链接 菜单 网站 维基' },
  { to: '/atlas/new', label: 'atlas.new.title', icon: Orbit, words: 'measure measurement start new run ripe atlas probe probes path paths traceroute asymmetric routing 探针 测量 新建 启动 路径 路由跟踪 非对称 路由' },
  { to: '/settings/templates/new?kind=lines', label: 'templates.lines.add', icon: FileCode2, words: 'add new create own custom extra lines snippet template skin router bird configuration config 添加 新增 自定义 配置行 模板 路由器 配置' },
  { to: '/settings/maps#new', label: 'maps.external.add', icon: MapPlus, words: 'add new create map weather map weathermap external cacti 添加 新增 新建 创建 外部 地图 拓扑图 流量图' },
  { to: '/settings/reverse-dns', label: 'ptr.keep', icon: ArrowLeftRight, words: 'ptr reverse dns cloudflare rdns arpa zone records host names 反向解析 反解 反向 区域 主机名 记录' },
  { to: '/traffic/collection/samples', label: 'flows.samples.title', icon: ArrowLeftRight, words: 'sflow samples collector unknown mac addresses traffic between members set up 采样 采集器 未知 MAC 地址 会员间流量 设置' },
  { to: '/network/vendors#new', label: 'network.vendors.add', icon: CirclePlus, words: 'add new create vendor manufacturer 添加 新增 新建 创建 厂商' },
]

/** The actions this reader may take, in the order of the list. */
export function actionsFor(role: Role, has: Has): Action[] {
  return actions.filter((a) => {
    const page = pages.find((p) => p.path === a.to.replace(/[?#].*/, ''))
    return !!page && has(a.needs ?? page.needs) && (a.roles ? a.roles.includes(role) : page.role === 'public' || rank[role] >= rank[page.role])
  })
}
