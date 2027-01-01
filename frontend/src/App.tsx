import React, { useCallback, useEffect, useRef, useState } from 'react'
import { api, wsURL, Status, LearningEntry, VaneEvent, MODE_LABEL, TAKEOVER_LABEL } from './api'
import { Badge, Icon, IconName, Spinner } from './components/ui'
import HomeView from './views/HomeView'
import NodesView from './views/NodesView'
import GuardView from './views/GuardView'
import SmartView from './views/SmartView'
import SettingsView from './views/SettingsView'

export type ViewKey = 'home' | 'nodes' | 'guard' | 'smart' | 'settings'
export type Notify = (msg: string, kind?: 'info' | 'success' | 'error') => void

const NAV: { key: ViewKey; label: string; icon: IconName; desc: string; short: string }[] = [
  { key: 'home', label: '首页', icon: 'home', desc: '三档秒切、接管方式与实时状态', short: '首页' },
  { key: 'nodes', label: '节点与订阅', icon: 'nodes', desc: '多格式订阅、节点测速与快速切换', short: '节点' },
  { key: 'guard', label: '隧道守护', icon: 'shield', desc: '永不失效的隧道与进程直连白名单', short: '守护' },
  { key: 'smart', label: '智能分流与脚本', icon: 'sparkles', desc: '学习流、永久锁定与 JS 路由钩子', short: '智能' },
  { key: 'settings', label: '设置', icon: 'settings', desc: '端口、竞速阈值、权限与日志', short: '设置' },
]

export default function App() {
  const [view, setView] = useState<ViewKey>('home')
  const [status, setStatus] = useState<Status | null>(null)
  const [connected, setConnected] = useState(false)
  const [learning, setLearning] = useState<LearningEntry[]>([])
  const [traffic, setTraffic] = useState({ up: 0, down: 0 })
  const [history, setHistory] = useState<{ up: number[]; down: number[] }>({ up: [], down: [] })
  const [toast, setToast] = useState<{ msg: string; kind: 'info' | 'success' | 'error' } | null>(null)
  const toastTimer = useRef<number | undefined>(undefined)
  const seeded = useRef(false)

  const notify = useCallback<Notify>((msg, kind = 'info') => {
    setToast({ msg, kind })
    window.clearTimeout(toastTimer.current)
    toastTimer.current = window.setTimeout(() => setToast(null), 4200)
  }, [])

  const refreshStatus = useCallback(async () => {
    try {
      const s = await api<Status>('/api/status')
      setStatus(s)
      if (!seeded.current && s.traffic) {
        seeded.current = true
        setHistory({ up: [s.traffic.up], down: [s.traffic.down] })
        setTraffic(s.traffic)
      }
    } catch {
      /* keep previous status; the live indicator reflects connectivity */
    }
  }, [])

  useEffect(() => {
    refreshStatus()
    const id = window.setInterval(refreshStatus, 1500)
    return () => window.clearInterval(id)
  }, [refreshStatus])

  useEffect(() => {
    api<LearningEntry[]>('/api/learning?limit=120')
      .then((list) => setLearning(Array.isArray(list) ? list : []))
      .catch(() => {})
  }, [])

  useEffect(() => {
    let ws: WebSocket | null = null
    let closed = false
    let retry: number | undefined
    const connect = () => {
      try {
        ws = new WebSocket(wsURL())
      } catch {
        retry = window.setTimeout(connect, 1500)
        return
      }
      ws.onopen = () => setConnected(true)
      ws.onclose = () => {
        setConnected(false)
        if (!closed) retry = window.setTimeout(connect, 1500)
      }
      ws.onerror = () => {
        try {
          ws?.close()
        } catch {
          /* ignore */
        }
      }
      ws.onmessage = (ev) => {
        try {
          const e = JSON.parse(ev.data) as VaneEvent
          if (e.type === 'traffic') {
            const t = { up: e.data.up || 0, down: e.data.down || 0 }
            setTraffic(t)
            setHistory((prev) => ({
              up: [...prev.up, t.up].slice(-42),
              down: [...prev.down, t.down].slice(-42),
            }))
          } else if (e.type === 'learning') {
            setLearning((prev) => [e.data as LearningEntry, ...prev].slice(0, 150))
          } else if (['mode', 'status', 'node', 'override', 'settings', 'takeover'].includes(e.type)) {
            refreshStatus()
          }
        } catch {
          /* ignore malformed event */
        }
      }
    }
    connect()
    return () => {
      closed = true
      window.clearTimeout(retry)
      try {
        ws?.close()
      } catch {
        /* ignore */
      }
    }
  }, [refreshStatus])

  const currentNav = NAV.find((n) => n.key === view) || NAV[0]

  return (
    <div className="flex min-h-screen">
      {/* Desktop sidebar */}
      <aside className="sticky top-0 hidden h-screen w-[244px] shrink-0 flex-col border-r border-white/[0.06] bg-ink-900/55 px-4 py-6 backdrop-blur-xl md:flex">
        <div className="mb-9 flex items-center gap-3 px-2">
          <div className="relative flex h-10 w-10 items-center justify-center rounded-[14px] bg-gradient-to-br from-sky-400 via-cyan-300 to-indigo-400 text-slate-950 shadow-[0_10px_30px_-8px_rgba(56,189,248,0.7)]">
            <Icon name="zap" className="h-5 w-5" />
          </div>
          <div>
            <div className="flex items-center gap-2">
              <span className="text-[19px] font-bold leading-none tracking-tight text-white">Vane</span>
              <span className="rounded-md border border-white/10 px-1.5 py-0.5 font-mono text-[9px] text-slate-400">
                {status ? `v${status.version}` : '…'}
              </span>
            </div>
            <div className="mt-1.5 text-[10px] tracking-[0.16em] text-slate-500">极简 · 智能 · 零打断</div>
          </div>
        </div>

        <div className="eyebrow mb-2 px-3">工作台</div>
        <nav className="flex flex-1 flex-col gap-1">
          {NAV.map((item) => {
            const active = view === item.key
            return (
              <button
                key={item.key}
                onClick={() => setView(item.key)}
                className={`nav-item group ${active ? 'nav-item-active' : 'text-slate-400 hover:bg-white/[0.04] hover:text-slate-100'}`}
              >
                <Icon
                  name={item.icon}
                  className={`h-[18px] w-[18px] transition-colors ${active ? 'text-sky-300' : 'text-slate-500 group-hover:text-slate-300'}`}
                />
                <span className="font-medium">{item.label}</span>
                {item.key === 'guard' && status && status.guard.enabledPresets + status.guard.customs > 0 && (
                  <span className="ml-auto h-1.5 w-1.5 rounded-full bg-emerald-400 shadow-[0_0_8px_rgba(52,211,153,0.7)]" />
                )}
              </button>
            )
          })}
        </nav>

        <div className="mt-5 rounded-2xl border border-white/[0.06] bg-ink-950/55 p-3.5">
          <div className="eyebrow mb-2.5">运行状态</div>
          <div className="space-y-2 text-xs">
            <div className="flex items-center justify-between">
              <span className="text-slate-500">内核</span>
              {status ? (
                <span
                  className={`flex items-center gap-1.5 ${
                    status.kernel.running && status.kernel.healthy ? 'text-emerald-300' : 'text-rose-300'
                  }`}
                >
                  <span
                    className={`h-1.5 w-1.5 rounded-full ${
                      status.kernel.running && status.kernel.healthy ? 'bg-emerald-400' : 'bg-rose-400'
                    }`}
                  />
                  {status.kernel.running && status.kernel.healthy ? '在线' : status.kernel.running ? '启动中' : '未运行'}
                </span>
              ) : (
                <span className="text-slate-500">连接中…</span>
              )}
            </div>
            <div className="flex items-center justify-between">
              <span className="text-slate-500">模式</span>
              <span className="text-slate-300">{status ? MODE_LABEL[status.mode] || status.mode : '—'}</span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-slate-500">数据流</span>
              <span className={`flex items-center gap-1.5 ${connected ? 'text-sky-300' : 'text-amber-300'}`}>
                <span
                  className={`h-1.5 w-1.5 rounded-full ${connected ? 'animate-pulse bg-sky-400' : 'bg-amber-400'}`}
                />
                {connected ? '实时' : '重连中'}
              </span>
            </div>
          </div>
        </div>
      </aside>

      {/* Main */}
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="sticky top-0 z-30 border-b border-white/[0.05] bg-ink-950/70 backdrop-blur-xl">
          <div className="flex items-center justify-between gap-3 px-4 py-3.5 md:px-8">
            <div className="flex min-w-0 items-center gap-3">
              <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-gradient-to-br from-sky-400 to-indigo-400 text-slate-950 md:hidden">
                <Icon name="zap" className="h-4 w-4" />
              </div>
              <div className="min-w-0">
                <div className="hidden items-center gap-1.5 text-[10px] font-semibold uppercase tracking-[0.18em] text-slate-500 md:flex">
                  Vane <span className="text-slate-700">/</span>{' '}
                  <span className="text-sky-400/80">{currentNav.label}</span>
                </div>
                <h1 className="truncate text-base font-semibold tracking-tight text-white md:mt-0.5 md:text-[19px]">
                  {currentNav.label}
                </h1>
                <p className="hidden truncate text-xs text-slate-500 md:block">{currentNav.desc}</p>
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-2">
              {status && (
                <span className="hidden items-center gap-1.5 rounded-full border border-white/10 bg-white/[0.03] px-2.5 py-1 text-[11px] text-slate-300 sm:inline-flex">
                  <span
                    className={`h-1.5 w-1.5 rounded-full ${
                      status.mode === 'smart' ? 'bg-sky-400' : status.mode === 'global' ? 'bg-violet-400' : 'bg-emerald-400'
                    }`}
                  />
                  {MODE_LABEL[status.mode] || status.mode}
                </span>
              )}
              {status && status.takeover !== 'port_only' && (
                <span className="hidden items-center gap-1.5 rounded-full border border-amber-400/20 bg-amber-400/10 px-2.5 py-1 text-[11px] text-amber-200 lg:inline-flex">
                  {TAKEOVER_LABEL[status.takeover]}
                </span>
              )}
              <span className="hidden rounded-full border border-white/10 px-2.5 py-1 text-[10px] font-medium uppercase tracking-[0.14em] text-slate-400 sm:inline">
                {status?.platform || '…'}
              </span>
            </div>
          </div>
        </header>

        <main className="flex-1 px-4 py-5 pb-24 md:px-8 md:py-7 md:pb-9">
          <div className="mx-auto w-full max-w-[1480px]">
            {!status ? (
              <div className="flex h-[60vh] flex-col items-center justify-center gap-3 text-slate-400">
                <Spinner className="h-7 w-7 text-sky-400" />
                <div className="text-sm">正在连接 Vane 核心…</div>
              </div>
            ) : (
              <div key={view} className="animate-view-in">
                {view === 'home' && (
                  <HomeView
                    status={status}
                    traffic={traffic}
                    history={history}
                    notify={notify}
                    refresh={refreshStatus}
                    onNavigate={setView}
                  />
                )}
                {view === 'nodes' && <NodesView status={status} notify={notify} refresh={refreshStatus} />}
                {view === 'guard' && <GuardView status={status} notify={notify} refresh={refreshStatus} />}
                {view === 'smart' && (
                  <SmartView status={status} learning={learning} setLearning={setLearning} notify={notify} refresh={refreshStatus} />
                )}
                {view === 'settings' && <SettingsView status={status} notify={notify} refresh={refreshStatus} />}
              </div>
            )}
          </div>
        </main>
      </div>

      {/* Mobile bottom navigation */}
      <nav className="fixed inset-x-0 bottom-0 z-40 border-t border-white/10 bg-ink-900/90 px-2 pb-[env(safe-area-inset-bottom)] backdrop-blur-xl md:hidden">
        <div className="flex items-center justify-around py-1.5">
          {NAV.map((item) => {
            const active = view === item.key
            return (
              <button
                key={item.key}
                onClick={() => setView(item.key)}
                className={`flex flex-1 flex-col items-center gap-1 rounded-xl py-1.5 text-[10px] transition ${
                  active ? 'text-sky-300' : 'text-slate-500'
                }`}
              >
                <span className={`flex h-7 w-10 items-center justify-center rounded-lg ${active ? 'bg-sky-400/15' : ''}`}>
                  <Icon name={item.icon} className="h-[18px] w-[18px]" />
                </span>
                {item.short}
              </button>
            )
          })}
        </div>
      </nav>

      {/* Toast */}
      {toast && (
        <div className="pointer-events-none fixed bottom-20 right-4 z-[60] md:bottom-6 md:right-6">
          <div
            className={`animate-toast-in card relative flex max-w-sm items-start gap-3 overflow-hidden px-4 py-3.5 text-sm shadow-2xl ${
              toast.kind === 'error'
                ? 'border-rose-500/30 text-rose-100'
                : toast.kind === 'success'
                  ? 'border-emerald-500/30 text-emerald-50'
                  : 'text-slate-100'
            }`}
          >
            <span
              className={`absolute inset-y-0 left-0 w-1 ${
                toast.kind === 'error' ? 'bg-rose-400' : toast.kind === 'success' ? 'bg-emerald-400' : 'bg-sky-400'
              }`}
            />
            <span
              className={`mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-lg ${
                toast.kind === 'error'
                  ? 'bg-rose-500/15 text-rose-300'
                  : toast.kind === 'success'
                    ? 'bg-emerald-500/15 text-emerald-300'
                    : 'bg-sky-500/15 text-sky-300'
              }`}
            >
              <Icon name={toast.kind === 'error' ? 'alert' : toast.kind === 'success' ? 'check' : 'info'} className="h-3.5 w-3.5" />
            </span>
            <span className="break-words leading-relaxed">{toast.msg}</span>
          </div>
        </div>
      )}
    </div>
  )
}
