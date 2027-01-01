import React, { useCallback, useEffect, useRef, useState } from 'react'
import { api, wsURL, Status, LearningEntry, VaneEvent } from './api'
import { Icon, IconName, Spinner, VaneLogo } from './components/ui'
import HomeView from './views/HomeView'
import NodesView from './views/NodesView'
import GuardView from './views/GuardView'
import SmartView from './views/SmartView'
import SettingsView from './views/SettingsView'

export type ViewKey = 'home' | 'nodes' | 'guard' | 'smart' | 'settings'
export type Notify = (msg: string, kind?: 'info' | 'success' | 'error') => void

const NAV: { key: ViewKey; label: string; icon: IconName }[] = [
  { key: 'home', label: '概览', icon: 'home' },
  { key: 'nodes', label: '节点', icon: 'nodes' },
  { key: 'guard', label: '守护', icon: 'shield' },
  { key: 'smart', label: '分流', icon: 'sparkles' },
  { key: 'settings', label: '设置', icon: 'settings' },
]

export default function App() {
  const [view, setView] = useState<ViewKey>('home')
  const [collapsed, setCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem('vane.sidebar.collapsed') === '1'
    } catch {
      return false
    }
  })
  const [status, setStatus] = useState<Status | null>(null)
  const [online, setOnline] = useState(true)
  const [connected, setConnected] = useState(false)
  const failures = useRef(0)
  const [learning, setLearning] = useState<LearningEntry[]>([])
  const [traffic, setTraffic] = useState({ up: 0, down: 0 })
  const [toast, setToast] = useState<{ msg: string; kind: 'info' | 'success' | 'error' } | null>(null)
  const toastTimer = useRef<number | undefined>(undefined)
  const seeded = useRef(false)

  const notify = useCallback<Notify>((msg, kind = 'info') => {
    setToast({ msg, kind })
    window.clearTimeout(toastTimer.current)
    toastTimer.current = window.setTimeout(() => setToast(null), 3800)
  }, [])

  const refreshStatus = useCallback(async () => {
    try {
      const s = await api<Status>('/api/status')
      failures.current = 0
      setOnline(true)
      setStatus(s)
      if (!seeded.current && s.traffic) {
        seeded.current = true
        setTraffic(s.traffic)
      }
    } catch {
      failures.current += 1
      if (failures.current >= 2) setOnline(false)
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
      ws.onopen = () => {
        setConnected(true)
        refreshStatus()
      }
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
          } else if (e.type === 'notice') {
            const msg = typeof e.data === 'string' ? e.data : e.data?.message
            if (msg) notify(String(msg), 'info')
          } else if (['mode', 'power', 'status', 'node', 'override', 'settings', 'takeover', 'update'].includes(e.type)) {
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
  }, [refreshStatus, notify])

  const toggleCollapsed = () => {
    setCollapsed((v) => {
      const next = !v
      try {
        localStorage.setItem('vane.sidebar.collapsed', next ? '1' : '0')
      } catch {
        /* ignore */
      }
      return next
    })
  }

  const kernelOK = !!status && status.kernel.running && status.kernel.healthy
  const statusText = !online ? '无法连接 Vane 核心' : !status ? '连接中' : !kernelOK && status.kernel.running ? '启动中' : kernelOK ? '已就绪' : '内核异常'
  const statusColor = !online ? 'bg-g-red' : !status ? 'bg-g-dim' : kernelOK ? 'bg-g-green' : status.kernel.running ? 'bg-g-amber' : 'bg-g-red'
  const currentNav = NAV.find((n) => n.key === view) || NAV[0]

  return (
    <div className="flex min-h-screen bg-g-bg">
      {/* Desktop sidebar */}
      <aside
        className={`sticky top-0 hidden h-screen shrink-0 flex-col bg-g-bg py-5 transition-[width] duration-200 md:flex ${
          collapsed ? 'w-[68px] px-3' : 'w-[200px] px-4'
        }`}
      >
        <div className={`mb-8 flex items-center ${collapsed ? 'justify-center' : 'justify-between px-2'}`}>
          <div className="flex items-center gap-2.5">
            <VaneLogo className="h-8 w-8 shrink-0" />
            {!collapsed && <span className="text-[19px] font-medium tracking-tight text-g-text">Vane</span>}
          </div>
          {!collapsed && (
            <button
              onClick={toggleCollapsed}
              title="收起侧边栏"
              className="rounded-full p-1.5 text-g-muted transition-colors hover:bg-g-surface2 hover:text-g-text"
            >
              <Icon name="chevronDown" className="h-4 w-4 rotate-90" />
            </button>
          )}
        </div>

        <nav className="flex flex-1 flex-col gap-1">
          {NAV.map((item) => {
            const active = view === item.key
            return (
              <button
                key={item.key}
                title={item.label}
                onClick={() => setView(item.key)}
                className={`nav-item ${active ? 'nav-item-active' : 'text-g-muted hover:bg-g-surface hover:text-g-text'} ${
                  collapsed ? 'justify-center px-0' : ''
                }`}
              >
                <Icon name={item.icon} className="h-5 w-5 shrink-0" />
                {!collapsed && <span>{item.label}</span>}
                {!collapsed && item.key === 'guard' && status && status.guard.enabledPresets + status.guard.customs > 0 && (
                  <span className="ml-auto h-1.5 w-1.5 rounded-full bg-g-green" />
                )}
                {item.key === 'settings' && status?.updateAvailable && (
                  <span
                    className={`h-1.5 w-1.5 rounded-full bg-g-accent ${collapsed ? 'absolute right-2 top-2' : 'ml-auto'}`}
                    title={`发现新版本 ${status.latestVersion || ''}`}
                  />
                )}
              </button>
            )
          })}
        </nav>

        {collapsed ? (
          <button
            onClick={() => setView('settings')}
            title={`${statusText}${status?.kernel.lastError ? `：${status.kernel.lastError}` : ''}`}
            className="mx-auto mb-1 flex h-8 w-8 items-center justify-center rounded-full hover:bg-g-surface2"
          >
            <span className={`h-2 w-2 rounded-full ${statusColor}`} />
          </button>
        ) : (
          <button
            onClick={() => setView('settings')}
            title={status?.kernel.lastError || (kernelOK ? '内核运行正常' : '查看设置')}
            className="flex items-center gap-2 rounded-full px-3 py-2 text-xs text-g-muted transition-colors hover:bg-g-surface hover:text-g-text"
          >
            <span className={`h-2 w-2 rounded-full ${statusColor}`} />
            {statusText}
          </button>
        )}
        {collapsed && (
          <button
            onClick={toggleCollapsed}
            title="展开侧边栏"
            className="mx-auto mt-2 rounded-full p-1.5 text-g-muted hover:bg-g-surface2 hover:text-g-text"
          >
            <Icon name="chevronDown" className="h-4 w-4 -rotate-90" />
          </button>
        )}
      </aside>

      {/* Main */}
      <div className="flex min-w-0 flex-1 flex-col">
        {/* Minimal mobile header */}
        <header className="sticky top-0 z-30 flex items-center justify-between bg-g-bg/95 px-4 py-3 backdrop-blur md:hidden">
          <div className="flex items-center gap-2.5">
            <VaneLogo className="h-7 w-7 shrink-0" />
            <span className="text-[15px] font-medium tracking-tight">Vane</span>
            <span className="text-g-dim">/</span>
            <span className="text-sm text-g-muted">{currentNav.label}</span>
          </div>
          <span className={`h-2 w-2 rounded-full ${statusColor}`} />
        </header>

        <main className="flex-1 px-4 pb-28 pt-3 md:px-10 md:pb-16 md:pt-10">
          <div className="mx-auto w-full max-w-[880px]">
            {!online && (
              <div className="mb-4 flex items-center gap-2 rounded-2xl border border-g-red/30 bg-g-red/10 px-4 py-3 text-xs text-g-red">
                <Icon name="alert" className="h-4 w-4 shrink-0" />
                无法连接 Vane 核心，正在自动重试…
              </div>
            )}
            {!status ? (
              online ? (
                <div className="flex h-[60vh] flex-col items-center justify-center gap-3 text-g-muted">
                  <Spinner className="h-6 w-6 text-g-accent" />
                  <div className="text-sm">正在连接…</div>
                </div>
              ) : (
                <div className="flex h-[60vh] flex-col items-center justify-center gap-3 rounded-[24px] bg-g-surface px-6 text-center">
                  <Icon name="alert" className="h-6 w-6 text-g-red" />
                  <div className="text-sm text-g-text">无法连接 Vane 核心</div>
                  <div className="text-xs text-g-muted">请确认 Vane 后台正在运行，恢复后会自动重新连接。</div>
                </div>
              )
            ) : (
              <div key={view} className="animate-view-in">
                {view === 'home' && (
                  <HomeView status={status} traffic={traffic} notify={notify} refresh={refreshStatus} onNavigate={setView} />
                )}
                {view === 'nodes' && <NodesView status={status} online={online} notify={notify} refresh={refreshStatus} />}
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
      <nav className="fixed inset-x-0 bottom-0 z-40 border-t border-white/[0.08] bg-[#0a0a0a] pb-[env(safe-area-inset-bottom)] md:hidden">
        <div className="flex items-center justify-around py-1.5">
          {NAV.map((item) => {
            const active = view === item.key
            return (
              <button
                key={item.key}
                onClick={() => setView(item.key)}
                className={`flex flex-1 flex-col items-center gap-0.5 rounded-xl py-1.5 text-[11px] transition-colors ${
                  active ? 'text-g-accent' : 'text-g-muted'
                }`}
              >
                <span className={`flex h-7 w-12 items-center justify-center rounded-full ${active ? 'bg-g-surface2' : ''}`}>
                  <Icon name={item.icon} className="h-[18px] w-[18px]" />
                </span>
                {item.label}
              </button>
            )
          })}
        </div>
      </nav>

      {/* Snackbar */}
      {toast && (
        <div className="pointer-events-none fixed inset-x-0 bottom-24 z-[60] flex justify-center px-4 md:bottom-8">
          <div
            className={`animate-toast-in flex max-w-md items-center gap-2.5 rounded-2xl border border-white/[0.12] bg-[#141414] px-4 py-3 text-sm shadow-xl shadow-black/60 ${
              toast.kind === 'error' ? 'text-g-red' : toast.kind === 'success' ? 'text-g-green' : 'text-g-text'
            }`}
          >
            <Icon name={toast.kind === 'error' ? 'alert' : toast.kind === 'success' ? 'check' : 'info'} className="h-4 w-4 shrink-0" />
            <span className="break-words leading-relaxed">{toast.msg}</span>
          </div>
        </div>
      )}
    </div>
  )
}
