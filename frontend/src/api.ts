// Typed API client for Vane's local HTTP + WebSocket API.

export type Mode = 'smart' | 'global' | 'direct'
export type Takeover = 'port_only' | 'system_proxy' | 'tun'

export interface Settings {
  mixedPort: number
  allowLan: boolean
  takeover: Takeover
  mode: Mode
  staggerMs: number
  smartFallbackProxy: boolean
  selectedNode: string
  autoStart: boolean
  mihomoPath?: string
  logLevel: string
  customRegionGroups?: Record<string, string[]>
}

export interface KernelStatus {
  running: boolean
  healthy: boolean
  pid: number
  binPath: string
  version?: string
  lastError?: string
}

export interface Status {
  version: string
  platform: string
  mode: Mode
  takeover: Takeover
  settings: Settings
  kernel: KernelStatus
  smartRouter: { addr: string; listening: boolean; learningCount: number }
  traffic: { up: number; down: number }
  selectedNode: string
  guard: { enabledPresets: number; totalPresets: number; customs: number; processes: string[] }
  tun: { ready: boolean; detail: string; binPath: string }
  systemProxy: { enabled: boolean; dirty: boolean; addr?: string }
  autoStart: boolean
  relayPort: number
  dataDir: string
}

export interface UserInfo {
  upload: number
  download: number
  total: number
  expire: number
}

export interface Subscription {
  id: string
  name: string
  url?: string
  kind: string
  nodes: any[]
  userInfo?: UserInfo
  updatedAt: string
  autoUpdate: boolean
  lastError?: string
}

export interface NodeInfo {
  name: string
  type: string
  server: string
  port: number
  subscriptionId: string
  subscriptionName: string
}

export interface GuardPreset {
  id: string
  name: string
  category: 'tunnel' | 'mesh' | 'remote' | string
  enabledByDefault: boolean
  processes: { windows: string[]; linux: string[] }
  fakeIpBypassDomains: string[]
  excludeCIDRs: string[]
  enabled: boolean
}

export interface CustomRule {
  id: string
  name: string
  processName: string
  fakeIpBypassDomains: string[]
  excludeCIDRs: string[]
  createdAt: string
}

export interface GuardView {
  presets: GuardPreset[]
  customs: CustomRule[]
  processes: string[]
  fakeIpFilter: string[]
  routeExcludeCIDRs: string[]
}

export interface ProcessInfo {
  name: string
  exePath: string
  pidCount: number
  isGuarded: boolean
}

export interface Override {
  host: string
  target: string
  type?: string
  createdAt: string
  source?: string
}

export interface LearningEntry {
  id: number
  host: string
  port: number
  decision: string
  reason: string
  source: string
  elapsedMs: number
  cacheTtlSec: number
  group?: string
  time: string
}

export interface LogEntry {
  time: string
  level: string
  message: string
}

export interface ScriptResult {
  decision: string
  elapsedMs: number
  error?: string
  timedOut?: boolean
  degraded?: boolean
  raw?: string
}

export interface SwitchResult {
  mode: Mode
  elapsedMs: number
  closed: number
  kept: number
  failedCloses: number
  targets: Record<string, string>
  disconnectMs: number
}

export interface VaneEvent {
  type: 'traffic' | 'learning' | 'log' | 'mode' | 'status' | 'node' | 'override' | 'settings' | 'takeover' | string
  data: any
}

export class ApiError extends Error {
  constructor(message: string, public status: number) {
    super(message)
  }
}

declare global {
  interface Window {
    __VANE_API_BASE__?: string
  }
}

// The Wails desktop shell injects window.__VANE_API_BASE__ pointing at the
// loopback API server; the headless daemon serves the UI and API same-origin.
export function apiBase(): string {
  const base = (typeof window !== 'undefined' && window.__VANE_API_BASE__) || ''
  return base.replace(/\/+$/, '')
}

export function apiURL(path: string): string {
  return `${apiBase()}${path}`
}

export async function api<T = any>(
  path: string,
  opts: { method?: string; body?: any } = {},
): Promise<T> {
  const method = opts.method ?? (opts.body !== undefined ? 'POST' : 'GET')
  const init: RequestInit = { method }
  if (opts.body !== undefined) {
    init.headers = { 'Content-Type': 'application/json' }
    init.body = JSON.stringify(opts.body)
  }
  let res: Response
  try {
    res = await fetch(apiURL(path), init)
  } catch (e: any) {
    throw new ApiError(`无法连接 Vane 核心: ${e?.message || e}`, 0)
  }
  if (res.status === 204) return undefined as T
  const text = await res.text()
  let data: any = null
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = text
    }
  }
  if (!res.ok) {
    const msg = (data && typeof data === 'object' && (data.error || data.message)) || `请求失败 (${res.status})`
    throw new ApiError(String(msg), res.status)
  }
  return data as T
}

export function wsURL(): string {
  const base = apiBase()
  if (base) {
    const u = new URL(base)
    const proto = u.protocol === 'https:' ? 'wss:' : 'ws:'
    return `${proto}//${u.host}/api/ws`
  }
  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${location.host}/api/ws`
}

export function formatBytes(n: number | undefined | null, perSec = false): string {
  if (!n || n <= 0) return perSec ? '0 B/s' : '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let v = n
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  const fixed = v >= 100 || i === 0 ? v.toFixed(0) : v.toFixed(1)
  return `${fixed} ${units[i]}${perSec ? '/s' : ''}`
}

export function formatTTL(sec: number): string {
  if (!sec || sec <= 0) return '—'
  if (sec >= 86400 && sec % 86400 === 0) return `${sec / 86400}d`
  if (sec >= 3600) return `${Math.round(sec / 3600)}h`
  return `${Math.round(sec / 60)}m`
}

export function formatExpire(unix?: number): string {
  if (!unix || unix <= 0) return '长期有效'
  const d = new Date(unix * 1000)
  const days = Math.ceil((d.getTime() - Date.now()) / 86400000)
  const base = d.toLocaleDateString('zh-CN')
  if (days < 0) return `${base}（已过期）`
  return `${base}（剩余 ${days} 天）`
}

export function formatTime(iso?: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', { hour12: false })
}

export function formatClock(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (isNaN(d.getTime())) return iso
  return d.toLocaleTimeString('zh-CN', { hour12: false })
}

export const MODE_LABEL: Record<string, string> = {
  smart: '智能模式',
  global: '全局代理',
  direct: '全局直连',
}

export const TAKEOVER_LABEL: Record<string, string> = {
  port_only: '仅本地端口',
  system_proxy: '系统代理',
  tun: '虚拟网卡 TUN',
}
