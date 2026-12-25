import { Activity, ChartLine, ChartNoAxesColumnDecreasing, Gauge, Trophy } from 'lucide-react'
import { z } from 'zod'
import { type Page, lazy } from '@/app/page'
import { viewSearch } from '@/pages/traffic/data'

// The router reads "?q=100" as a number; a search is always text.
const text = z.union([z.string(), z.number().transform(String)]).optional().catch(undefined)
const count = z.number().int().min(1).optional().catch(undefined)
const list = viewSearch.extend({ q: text, sort: text, page: count })
const day = z.iso.date().optional().catch(undefined)

// Each file is loaded when one of its pages is opened.
const collection = () => import('@/pages/traffic/collection')
const member = () => import('@/pages/traffic/member')
const overview = () => import('@/pages/traffic/overview')
const ranking = () => import('@/pages/traffic/ranking')
const utilisation = () => import('@/pages/traffic/utilisation')

export const trafficRoutes: Page[] = [
  { path: '/traffic', component: lazy(overview, 'TrafficPage'), search: viewSearch.extend({ of: text }), role: 'public', needs: 'traffic', nav: { label: 'traffic.nav.overview', icon: ChartLine } },
  { path: '/traffic/own', component: lazy(member, 'OwnTrafficPage'), search: viewSearch.extend({ of: text }), role: 'viewer', nav: { label: 'traffic.nav.own', icon: Activity } },
  { path: '/traffic/ranking', component: lazy(ranking, 'RankingPage'), search: list.extend({ day }), role: 'public', nav: { label: 'traffic.nav.ranking', icon: Trophy, words: 'league table top 排行榜' } },
  { path: '/traffic/members/$id', component: lazy(member, 'OtherTrafficPage'), search: viewSearch.extend({ of: text }), role: 'public' },
  { path: '/traffic/utilisation', component: lazy(utilisation, 'UtilisationPage'), search: list.extend({ kind: text, least: count }), role: 'operator', nav: { label: 'traffic.nav.utilisation', icon: Gauge } },
  { path: '/traffic/collection', component: lazy(collection, 'CollectionPage'), role: 'operator', nav: { label: 'traffic.nav.collection', icon: ChartNoAxesColumnDecreasing, words: 'sflow samples snmp counters history 采样 历史 计数器' } },
]
