import React, { useCallback, useEffect, useRef, useState } from 'react'
import { api, wsURL, Status, LearningEntry, VaneEvent, MODE_LABEL } from './api'
import { Badge, Icon, IconName, Spinner } from './components/ui'
import HomeView from './views/HomeView'
import NodesView from './views/NodesView'
import GuardView from './views/GuardView'
import SmartView from './views/SmartView'
import SettingsView from './views/SettingsView'

export type ViewKey = 'home' | 'nodes' | 'guard' | 'smart' | 'settings'
export type Notify = (msg: string, kind?: 'info' | 'success' | 'error') => void

const NAV: { key: ViewKey; label: string; icon: IconName; desc: string }[] = [
  { key: 'home', label: '首页', icon: 'home', desc: '三档秒切 · 接管方式 · 实时速率' },
  { key: 'nodes', label: '节点与订阅', icon: 'nodes', desc: '多格式本地订阅 · 测速 · 选节点' },
  { key: 'guard', label: '隧道守护', icon: 'shield', desc: '永不失效的第一层隧道与进程白名单' },
  { key: 'smart', label: '智能分流与脚本', icon: 'sparkles', desc: '学习流 · 永久锁定 · JS 钩子沙箱' },
  { key: 'settings', label: '设置', icon: 'settings', desc: '端口 · 竞速阈值 · 权限 · 日志' },
]

export default function App() {
  const [view, setView] = useState<ViewKey>('home')
  const [status, setStatus] = useState<Status | null>(null)
  const [connected, setConnected] = useState(false)
  const [learning, setLearning] = useState<LearningEntry[]>([])
  const [traffic, setTraffic] = useState({ up: 0, down: 0 })
  const [toast, setToast] = useState<{ msg: string; kind: 'info' | 'success' | 'error' } | null>(null)
  const toastTimer = useRef<number | undefined>(undefined)

  const notify = useCallback<Notify>((msg, kind = 'info') => {
    setToast({ msg, kind })
    window.clearTimeout(toastTimer.current)
    toastTimer.current = window.setTimeout(() => setToast(null), 4200)
  }, [])

  const refreshStatus = useCallback(async () => {
    try {
      const s = await api<Status>('/api/status')
      setStatus(s)
      if (s.traffic) setTraffic((prev) => (prev.up === 0 && prev.down === 0 ? s.traffic : prev))
    } catch {
      /* keep previous status; the WS reconnect banner reflects connectivity */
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
            setTraffic({ up: e.data.up || 0, down: e.data.down || 0 })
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
      {/* Sidebar (desktop) */}
      <aside className="sticky top-0 hidden h-screen w-60 shrink-0 flex-col border-r border-white/[0.06] bg-ink-900/60 px-4 py-6 backdrop-blur md:flex">
        <div className="mb-8 flex items-center gap-3 px-2">
          <div className="flex h-10 w-10 items-center justify-center rounded-2xl bg-gradient-to-br from-sky-400 to-indigo-500 text-white shadow-lg shadow-sky-500/20">
            <Icon name="zap" className="h-5 w-5" />
          </div>
          <div>
            <div className="text-lg font-bold tracking-tight text-white">Vane</div>
            <div className="text-[11px] tracking-wider text-slate-500">极简 · 智能 · 零打断</div>
          </div>
        </div>
        <nav className="flex flex-1 flex-col gap-1">
          {NAV.map((item) => {
            const active = view === item.key
            return (
              <button
                key={item.key}
                onClick={() => setView(item.key)}
                className={`group flex items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm transition ${
                  active
                    ? 'bg-sky-500/15 text-sky-200 shadow-[inset_0_0_0_1px_rgba(56,189,248,0.25)]'
                    : 'text-slate-400 hover:bg-white/[0.04] hover:text-slate-200'
                }`}
              >
                <Icon name={item.icon} className={`h-[18px] w-[18px] ${active ? 'text-sky-300' : 'text-slate-500 group-hover:text-slate-300'}`} />
                <span className="font-medium">{item.label}</span>
              </button>
            )
          })}
        </nav>
        <div className="mt-4 rounded-2xl border border-white/[0.05] bg-ink-950/50 p-3">
          <div className="flex items-center justify-between text-xs">
            <span className="text-slate-500">内核</span>
            {status ? (
              <span className={`flex items-center gap-1.5 ${status.kernel.running && status.kernel.healthy ? 'text-emerald-300' : 'text-rose-300'}`}>
                <span className={`h-1.5 w-1.5 rounded-full ${status.kernel.running && status.kernel.healthy ? 'bg-emerald-400' : 'bg-rose-400'}`} />
                {status.kernel.running && status.kernel.healthy ? '在线' : status.kernel.running ? '检查中' : '未运行'}
              </span>
            ) : (
              <span className="text-slate-500">连接中…</span>
            )}
          </div>
          <div className="mt-2 flex items-center justify-between text-xs">
            <span className="text-slate-500">版本</span>
            <span className="font-mono text-slate-400">v{status?.version || '…'}</span>
          </div>
          <div className="mt-2 flex items-center justify-between text-xs">
            <span className="text-slate-500">数据流</span>
            <span className={`flex items-center gap-1 ${connected ? 'text-sky-300' : 'text-amber-300'}`}>
              <span className={`h-1.5 w-1.5 rounded-full ${connected ? 'bg-sky-400' : 'bg-amber-400'}`} />
              {connected ? '实时' : '重连中'}
            </span>
          </div>
        </div>
      </aside>

      {/* Main */}
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="sticky top-0 z-30 flex items-center justify-between gap-3 border-b border-white/[0.05] bg-ink-950/75 px-4 py-3.5 backdrop-blur md:px-8">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-gradient-to-br from-sky-400 to-indigo-500 text-white md:hidden">
              <Icon name="zap" className="h-4 w-4" />
            </div>
            <div>
              <h1 className="text-base font-semibold text-white md:text-lg">{currentNav.label}</h1>
              <p className="hidden text-xs text-slate-500 sm:block">{currentNav.desc}</p>
            </div>
          </div>
          <div className="flex items-center gap-2">
            {status && (
              <Badge tone={status.mode === 'smart' ? 'sky' : status.mode === 'global' ? 'violet' : 'green'}>{MODE_LABEL[status.mode] || status.mode}</Badge>
            )}
            {status?.takeover === 'tun' && <Badge tone="amber">TUN</Badge>}
            {status?.takeover === 'system_proxy' && <Badge tone="amber">系统代理</Badge>}
            <span className="hidden rounded-full border border-white/10 px-2.5 py-1 text-[11px] uppercase tracking-wider text-slate-400 sm:inline">
              {status?.platform || '…'}
            </span>
          </div>
        </header>

        <main className="flex-1 px-4 py-6 pb-24 md:px-8 md:pb-8">
          {!status ? (
            <div className="flex h-[60vh] flex-col items-center justify-center gap-3 text-slate-400">
              <Spinner className="h-7 w-7 text-sky-400" />
              <div className="text-sm">正在连接 Vane 核心…</div>
            </div>
          ) : (
            <>
              {view === 'home' && <HomeView status={status} traffic={traffic} notify={notify} refresh={refreshStatus} onNavigate={setView} />}
              {view === 'nodes' && <NodesView status={status} notify={notify} refresh={refreshStatus} />}
              {view === 'guard' && <GuardView status={status} notify={notify} refresh={refreshStatus} />}
              {view === 'smart' && <SmartView status={status} learning={learning} setLearning={setLearning} notify={notify} refresh={refreshStatus} />}
              {view === 'settings' && <SettingsView status={status} notify={notify} refresh={refreshStatus} />}
            </>
          )}
        </main>
      </div>

      {/* Mobile bottom navigation */}
      <nav className="fixed inset-x-0 bottom-0 z-40 flex items-center justify-around border-t border-white/10 bg-ink-900/95 px-2 py-1.5 backdrop-blur md:hidden">
        {NAV.map((item) => {
          const active = view === item.key
          return (
            <button
              key={item.key}
              onClick={() => setView(item.key)}
              className={`flex flex-1 flex-col items-center gap-0.5 rounded-xl py-1.5 text-[10px] ${active ? 'text-sky-300' : 'text-slate-500'}`}
            >
              <Icon name={item.icon} className="h-5 w-5" />
              {item.label}
            </button>
          )
        })}
      </nav>

      {/* Toast */}
      {toast && (
        <div className="pointer-events-none fixed bottom-20 right-4 z-[60] md:bottom-6 md:right-6">
          <div
            className={`card flex max-w-sm items-start gap-2.5 px-4 py-3 text-sm shadow-2xl ${
              toast.kind === 'error'
                ? 'border-rose-500/30 text-rose-200'
                : toast.kind === 'success'
                  ? 'border-emerald-500/30 text-emerald-100'
                  : 'text-slate-100'
            }`}
          >
            <Icon name={toast.kind === 'error' ? 'alert' : toast.kind === 'success' ? 'check' : 'zap'} className="mt-0.5 h-4 w-4 shrink-0" />
            <span className="break-words">{toast.msg}</span>
          </div>
        </div>
      )}
    </div>
  )
}
