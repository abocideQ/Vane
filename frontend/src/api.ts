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
  powered: boolean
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
  regionGroups?: string[]
  updateAvailable?: boolean
  latestVersion?: string
}

export interface PickedFile {
  name?: string
  size?: number
  dataUrl?: string
  text?: string
  canceled?: boolean
}

export interface UpdateAsset {
  name: string
  size: number
  downloadUrl: string
}

export interface UpdateInfo {
  currentVersion: string
  latestVersion: string
  hasUpdate: boolean
  releaseName?: string
  notes?: string
  publishedAt?: string
  htmlUrl?: string
  prerelease?: boolean
  assets: UpdateAsset[]
  recommendedAsset?: string
  checkedAt?: string
  checked: boolean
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
  source?: string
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

export interface PowerResult {
  powered: boolean
  mode: Mode
  takeover: Takeover
  note?: string
}

export interface VaneEvent {
  type: 'traffic' | 'learning' | 'log' | 'mode' | 'power' | 'status' | 'node' | 'override' | 'settings' | 'takeover' | 'notice' | string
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
    __VANE_TOKEN__?: string
  }
}

declare const __VANE_DEV_TOKEN__: string | undefined

// The Wails desktop shell injects window.__VANE_API_BASE__ pointing at the
// loopback API server; the headless daemon serves the UI and API same-origin.
export function apiBase(): string {
  const base = (typeof window !== 'undefined' && window.__VANE_API_BASE__) || ''
  return base.replace(/\/+$/, '')
}

export function apiURL(path: string): string {
  return `${apiBase()}${path}`
}

// Per-process API token injected into index.html by vane-daemon / Wails.
// In Vite dev mode an explicit VANE_API_TOKEN may be compiled in as a fallback.
export function apiToken(): string {
  const injected = (typeof window !== 'undefined' && window.__VANE_TOKEN__) || ''
  if (injected) return injected
  return typeof __VANE_DEV_TOKEN__ !== 'undefined' ? __VANE_DEV_TOKEN__ || '' : ''
}

export function authHeaders(): Record<string, string> {
  const token = apiToken()
  return token ? { 'X-Vane-Token': token } : {}
}

export async function api<T = any>(
  path: string,
  opts: { method?: string; body?: any } = {},
): Promise<T> {
  const method = opts.method ?? (opts.body !== undefined ? 'POST' : 'GET')
  const init: RequestInit = { method, headers: { ...authHeaders() } }
  if (opts.body !== undefined) {
    ;(init.headers as Record<string, string>)['Content-Type'] = 'application/json'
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
  let url: string
  if (base) {
    const u = new URL(base)
    const proto = u.protocol === 'https:' ? 'wss:' : 'ws:'
    url = `${proto}//${u.host}/api/ws`
  } else {
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:'
    url = `${proto}//${location.host}/api/ws`
  }
  const token = apiToken()
  return token ? `${url}?token=${encodeURIComponent(token)}` : url
}

// apiDownload fetches an authenticated endpoint with the token header and
// triggers a browser download (used for log export).
export async function apiDownload(path: string, filename: string): Promise<void> {
  const res = await fetch(apiURL(path), { headers: { ...authHeaders() } })
  if (!res.ok) throw new ApiError(`下载失败 (${res.status})`, res.status)
  const blob = await res.blob()
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 2000)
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
