import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  api,
  apiURL,
  formatClock,
  LogEntry,
  MODE_LABEL,
  Settings,
  Status,
  TAKEOVER_LABEL,
} from '../api'
import { Badge, Card, Icon, Segmented, Spinner, Toggle } from '../components/ui'
import type { Notify } from '../App'

type LogFilter = 'all' | 'error' | 'warn' | 'info' | 'kernel'

const LEVEL_LABEL: Record<string, string> = {
  error: '错误',
  warn: '警告',
  info: '信息',
  kernel: '内核',
}
const LEVEL_STYLE: Record<string, string> = {
  error: 'text-rose-300',
  warn: 'text-amber-300',
  info: 'text-slate-300',
  kernel: 'text-sky-300/80',
}
const LEVEL_BADGE: Record<string, string> = {
  error: 'bg-rose-500/10 text-rose-300 border-rose-500/20',
  warn: 'bg-amber-500/10 text-amber-300 border-amber-500/20',
  info: 'bg-slate-500/10 text-slate-300 border-slate-500/20',
  kernel: 'bg-sky-500/10 text-sky-300 border-sky-500/20',
}

export default function SettingsView({
  status,
  notify,
  refresh,
}: {
  status: Status
  notify: Notify
  refresh: () => Promise<void>
}) {
  const s = status.settings
  const [mixedPort, setMixedPort] = useState(String(s.mixedPort))
  const [allowLan, setAllowLan] = useState(s.allowLan)
  const [staggerMs, setStaggerMs] = useState(s.staggerMs)
  const [smartFallbackProxy, setSmartFallbackProxy] = useState(s.smartFallbackProxy)
  const [logLevel, setLogLevel] = useState(s.logLevel || 'info')
  const [autoStart, setAutoStart] = useState(s.autoStart)
  const [mihomoPath, setMihomoPath] = useState(s.mihomoPath || '')
  const [saving, setSaving] = useState(false)
  const [granting, setGranting] = useState(false)
  const [logs, setLogs] = useState<LogEntry[]>([])
  const [logsAuto, setLogsAuto] = useState(true)
  const [logFilter, setLogFilter] = useState<LogFilter>('all')
  const [logQuery, setLogQuery] = useState('')
  const logBox = useRef<HTMLDivElement | null>(null)

  const syncFromStatus = () => {
    setMixedPort(String(s.mixedPort))
    setAllowLan(s.allowLan)
    setStaggerMs(s.staggerMs)
    setSmartFallbackProxy(s.smartFallbackProxy)
    setLogLevel(s.logLevel || 'info')
    setAutoStart(s.autoStart)
    setMihomoPath(s.mihomoPath || '')
  }

  useEffect(() => {
    syncFromStatus()
  }, [s.mixedPort, s.allowLan, s.staggerMs, s.smartFallbackProxy, s.logLevel, s.autoStart, s.mihomoPath])

  const loadLogs = async () => {
    try {
      const list = await api<LogEntry[]>('/api/logs?limit=300')
      setLogs(Array.isArray(list) ? list : [])
    } catch {
      /* ignore transient log fetch errors */
    }
  }

  useEffect(() => {
    loadLogs()
    const id = window.setInterval(loadLogs, 1500)
    return () => window.clearInterval(id)
  }, [])

  const dirty =
    mixedPort !== String(s.mixedPort) ||
    allowLan !== s.allowLan ||
    staggerMs !== s.staggerMs ||
    smartFallbackProxy !== s.smartFallbackProxy ||
    logLevel !== (s.logLevel || 'info') ||
    autoStart !== s.autoStart ||
    mihomoPath.trim() !== (s.mihomoPath || '')

  const filteredLogs = useMemo(() => {
    const q = logQuery.trim().toLowerCase()
    return logs.filter((l) => {
      if (logFilter !== 'all' && l.level !== logFilter) return false
      if (q && !l.message.toLowerCase().includes(q)) return false
      return true
    })
  }, [logs, logFilter, logQuery])

  useEffect(() => {
    if (logsAuto && logBox.current) {
      logBox.current.scrollTop = logBox.current.scrollHeight
    }
  }, [filteredLogs, logsAuto])

  const save = async () => {
    const port = parseInt(mixedPort, 10)
    if (!Number.isFinite(port) || port < 1 || port > 65535) {
      notify('代理端口必须是 1–65535 之间的整数', 'error')
      return
    }
    if (saving) return
    setSaving(true)
    try {
      const body: any = {
        mixedPort: port,
        allowLan,
        staggerMs,
        smartFallbackProxy,
        logLevel,
        autoStart,
        mihomoPath: mihomoPath.trim(),
      }
      const updated = await api<Settings>('/api/settings', { method: 'PUT', body })
      notify(`设置已保存 · 代理端口 ${updated.mixedPort} · 错峰阈值 ${updated.staggerMs}ms`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '保存设置失败', 'error')
    } finally {
      setSaving(false)
    }
  }

  const grantTun = async () => {
    if (granting) return
    setGranting(true)
    try {
      if (status.platform === 'linux') {
        await api('/api/tun/grant', { method: 'POST' })
        notify('已授予 mihomo TUN 权限（cap_net_admin、cap_net_bind_service）', 'success')
      } else {
        await api('/api/elevate', { method: 'POST' })
        notify('已请求管理员权限，请在弹出的 UAC 窗口中确认', 'success')
      }
      await refresh()
    } catch (e: any) {
      notify(e?.message || '提权失败', 'error')
    } finally {
      setGranting(false)
    }
  }

  const staggerHint =
    staggerMs <= 210 ? '更积极地并发代理，适合跨境访问较多、直连不稳定的网络。' : staggerMs >= 450 ? '更信任直连，只有明显慢于阈值时才拉起代理。' : '均衡推荐：给直连约一个往返的时间，再并发代理竞速。'

  return (
    <div className="space-y-6">
      {/* Sticky-like action strip */}
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-white/[0.06] bg-ink-900/60 px-4 py-3 backdrop-blur">
        <div className="flex items-center gap-2 text-xs text-slate-400">
          <span className={`h-1.5 w-1.5 rounded-full ${dirty ? 'bg-amber-400' : 'bg-emerald-400'}`} />
          {dirty ? '设置有修改，尚未保存' : '当前设置已保存并生效'}
        </div>
        <div className="flex items-center gap-2">
          <button className="btn-ghost btn-sm" disabled={!dirty || saving} onClick={syncFromStatus}>
            还原
          </button>
          <button className="btn-primary btn-sm" disabled={!dirty || saving} onClick={save}>
            {saving ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="save" className="h-3.5 w-3.5" />}
            保存设置
          </button>
        </div>
      </div>

      <div className="grid gap-6 xl:grid-cols-3">
        <div className="space-y-6 xl:col-span-2">
          <Card
            eyebrow="Proxy"
            title="代理端口与系统行为"
            subtitle="修改端口、局域网访问或日志级别后会重新生成简洁的 runtime.yaml 并热重载内核。"
          >
            <div className="grid gap-5 md:grid-cols-2">
              <div>
                <label className="label">混合代理端口（HTTP / SOCKS5）</label>
                <input
                  className="input font-mono"
                  value={mixedPort}
                  onChange={(e) => setMixedPort(e.target.value.replace(/[^\d]/g, ''))}
                />
                <p className="mt-1.5 text-[11px] text-slate-500">
                  当前生效：<span className="font-mono text-slate-400">127.0.0.1:{s.mixedPort}</span>
                </p>
              </div>
              <div>
                <label className="label">日志级别</label>
                <select className="input" value={logLevel} onChange={(e) => setLogLevel(e.target.value)}>
                  <option value="silent">silent · 关闭</option>
                  <option value="error">error · 仅错误</option>
                  <option value="warning">warning · 警告及以上</option>
                  <option value="info">info · 推荐</option>
                  <option value="debug">debug · 调试</option>
                </select>
                <p className="mt-1.5 text-[11px] text-slate-500">调试日志会明显增多，日常使用建议保持 info。</p>
              </div>

              <ToggleRow
                title="允许局域网连接"
                desc="监听 0.0.0.0，让同一网络下的其他设备也可以使用此代理。"
                checked={allowLan}
                onChange={setAllowLan}
              />
              <ToggleRow
                title="开机自启"
                desc={status.platform === 'windows' ? '登录 Windows 后自动启动 Vane（当前用户启动项）。' : '登录桌面后自动启动 Vane（~/.config/autostart）。'}
                checked={autoStart}
                onChange={setAutoStart}
              />
            </div>
          </Card>

          <Card
            eyebrow="Smart Fallback"
            title="智能模式兜底策略"
            subtitle="决定未命中国内 / 海外规则、也不在锁定表中的流量走哪条路径。"
          >
            <div className="grid gap-3 md:grid-cols-2">
              <RadioCard
                active={!smartFallbackProxy}
                onClick={() => setSmartFallbackProxy(false)}
                title="自动测速"
                badge="推荐"
                desc="进入 Smart Router：先经过 JS 脚本、学习缓存与 DNS 污染检测，再对直连与代理做错峰竞速。"
              />
              <RadioCard
                active={smartFallbackProxy}
                onClick={() => setSmartFallbackProxy(true)}
                title="纯净海外直出"
                desc="未知流量直接交给 Vane-Proxy 代理节点，不经过 Smart Router 竞速，适合希望所有未分类域名都走代理的场景。"
              />
            </div>

            <div className="mt-6">
              <div className="mb-2 flex items-center justify-between">
                <label className="label mb-0">错峰竞速阈值</label>
                <span className="rounded-md border border-sky-400/20 bg-sky-400/10 px-2 py-0.5 font-mono text-xs text-sky-200">
                  {staggerMs} ms
                </span>
              </div>
              <input
                type="range"
                min={150}
                max={600}
                step={10}
                value={staggerMs}
                onChange={(e) => setStaggerMs(parseInt(e.target.value, 10))}
                className="w-full accent-sky-400"
              />
              <div className="mt-1 flex justify-between text-[10px] text-slate-600">
                <span>150ms · 更快切换</span>
                <span>300ms · 默认</span>
                <span>600ms · 更信任直连</span>
              </div>
              <p className="mt-2 text-[11px] leading-relaxed text-slate-500">{staggerHint}</p>
            </div>
          </Card>

          <Card eyebrow="Advanced" title="mihomo 内核" subtitle="通常无需修改；切换路径后会尝试停止旧内核并使用新内核启动。">
            <label className="label">内核路径（可选）</label>
            <input
              className="input font-mono text-xs"
              placeholder="留空：依次搜索程序目录、bin、PATH 与数据目录"
              value={mihomoPath}
              onChange={(e) => setMihomoPath(e.target.value)}
            />
            <p className="mt-1.5 break-all text-[11px] text-slate-500">
              当前使用：<span className="font-mono text-slate-400">{status.kernel.binPath || '未找到'}</span>
              {status.kernel.version ? ` · ${status.kernel.version}` : ''}
            </p>
          </Card>
        </div>

        <div className="space-y-6">
          <Card
            eyebrow="TUN"
            title="TUN 权限状态"
            right={
              <Badge tone={status.tun.ready ? 'green' : 'amber'}>
                <span className={`h-1.5 w-1.5 rounded-full ${status.tun.ready ? 'bg-emerald-400' : 'bg-amber-400'}`} />
                {status.tun.ready ? '已就绪' : '需要提权'}
              </Badge>
            }
          >
            <div className="flex items-start gap-3">
              <div
                className={`flex h-10 w-10 shrink-0 items-center justify-center rounded-xl ${
                  status.tun.ready ? 'bg-emerald-400/15 text-emerald-200' : 'bg-amber-400/15 text-amber-200'
                }`}
              >
                <Icon name="shield" className="h-5 w-5" />
              </div>
              <div className="min-w-0">
                <div className="text-sm font-medium text-slate-100">{status.tun.ready ? '虚拟网卡模式可用' : '虚拟网卡模式需要额外权限'}</div>
                <div className="mt-1 break-all text-[11px] leading-relaxed text-slate-500">{status.tun.detail || '—'}</div>
              </div>
            </div>
            <div className="mt-3 rounded-xl border border-white/[0.05] bg-ink-950/50 px-3 py-2 font-mono text-[10px] break-all text-slate-500">
              {status.tun.binPath || '未找到 mihomo 内核'}
            </div>
            {!status.tun.ready && (
              <button className="btn-primary mt-4 w-full" disabled={granting} onClick={grantTun}>
                {granting ? <Spinner className="h-4 w-4" /> : <Icon name="shield" className="h-4 w-4" />}
                {status.platform === 'linux' ? '一键授予 TUN 权限' : '以管理员身份重启'}
              </button>
            )}
            <p className="mt-3 text-[11px] leading-relaxed text-slate-500">
              {status.platform === 'linux'
                ? '执行一次 pkexec setcap cap_net_admin,cap_net_bind_service=+ep <mihomo>，之后普通用户即可启停 TUN。'
                : 'Windows 的 TUN 模式需要管理员权限；点击后会通过 UAC 重新拉起管理员实例。'}
            </p>
          </Card>

          <Card eyebrow="Runtime" title="运行信息">
            <div className="space-y-2 text-xs">
              <InfoRow label="版本" value={`v${status.version}`} />
              <InfoRow label="平台" value={status.platform} />
              <InfoRow label="当前模式" value={MODE_LABEL[status.mode] || status.mode} />
              <InfoRow label="接管方式" value={TAKEOVER_LABEL[status.takeover] || status.takeover} />
              <InfoRow label="Smart Router" value={status.smartRouter.addr || '—'} mono />
              <InfoRow label="中继端口" value={String(status.relayPort)} mono />
              <InfoRow label="系统代理" value={status.systemProxy.enabled ? status.systemProxy.addr || '已接管' : '未启用'} />
              <InfoRow label="数据目录" value={status.dataDir} mono />
            </div>
          </Card>
        </div>
      </div>

      <Card
        eyebrow="Logs"
        title="运行日志"
        subtitle="应用日志与 mihomo 内核输出，实时刷新（最多保留最近 300 条）。"
        right={
          <div className="flex items-center gap-2">
            <label className="flex cursor-pointer items-center gap-1.5 text-[11px] text-slate-400">
              <input type="checkbox" checked={logsAuto} onChange={(e) => setLogsAuto(e.target.checked)} className="accent-sky-400" />
              自动滚动
            </label>
            <button className="btn-ghost btn-sm" onClick={loadLogs}>
              <Icon name="refresh" className="h-3.5 w-3.5" /> 刷新
            </button>
            <a className="btn-ghost btn-sm" href={apiURL('/api/logs/export')} download>
              <Icon name="download" className="h-3.5 w-3.5" /> 导出
            </a>
          </div>
        }
      >
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <Segmented
              value={logFilter}
              onChange={setLogFilter}
              items={[
                { key: 'all', label: '全部' },
                { key: 'error', label: '错误' },
                { key: 'warn', label: '警告' },
                { key: 'info', label: '信息' },
                { key: 'kernel', label: '内核' },
              ]}
            />
            <div className="relative">
              <Icon name="search" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-500" />
              <input
                className="input h-[34px] w-44 rounded-xl py-1 pl-8 text-xs"
                placeholder="搜索日志内容"
                value={logQuery}
                onChange={(e) => setLogQuery(e.target.value)}
              />
            </div>
          </div>
          <span className="text-[11px] text-slate-500">
            显示 {filteredLogs.length} / {logs.length} 条
          </span>
        </div>
        <div ref={logBox} className="h-80 overflow-y-auto rounded-xl border border-white/[0.06] bg-[#04070d]/75 p-3 font-mono text-[11px] leading-relaxed">
          {filteredLogs.length === 0 ? (
            <div className="py-12 text-center text-slate-600">没有匹配的日志</div>
          ) : (
            filteredLogs.map((l, i) => (
              <div key={i} className="flex gap-2 whitespace-pre-wrap break-all py-[1.5px]">
                <span className="shrink-0 text-slate-600">{formatClock(l.time)}</span>
                <span className={`mt-[1px] h-fit shrink-0 rounded border px-1 text-[9px] leading-4 ${LEVEL_BADGE[l.level] || LEVEL_BADGE.info}`}>
                  {LEVEL_LABEL[l.level] || l.level}
                </span>
                <span className={LEVEL_STYLE[l.level] || 'text-slate-400'}>{l.message}</span>
              </div>
            ))
          )}
        </div>
      </Card>
    </div>
  )
}

function ToggleRow({
  title,
  desc,
  checked,
  onChange,
}: {
  title: string
  desc: string
  checked: boolean
  onChange: (v: boolean) => void
}) {
  return (
    <div className="flex items-center justify-between gap-4 rounded-xl border border-white/[0.06] bg-white/[0.02] px-4 py-3">
      <div className="min-w-0">
        <div className="text-sm font-medium text-slate-100">{title}</div>
        <div className="mt-1 text-[11px] leading-relaxed text-slate-500">{desc}</div>
      </div>
      <Toggle checked={checked} onChange={onChange} />
    </div>
  )
}

function RadioCard({
  active,
  onClick,
  title,
  desc,
  badge,
}: {
  active: boolean
  onClick: () => void
  title: string
  desc: string
  badge?: string
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={`rounded-2xl border p-4 text-left transition ${
        active
          ? 'border-sky-400/45 bg-gradient-to-br from-sky-400/[0.11] via-sky-400/[0.03] to-transparent'
          : 'border-white/[0.06] bg-white/[0.015] hover:border-white/[0.14] hover:bg-white/[0.03]'
      }`}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <span className="text-sm font-semibold text-slate-100">{title}</span>
          {badge && <Badge tone="sky">{badge}</Badge>}
        </div>
        <span
          className={`flex h-4 w-4 shrink-0 items-center justify-center rounded-full border ${
            active ? 'border-sky-400 bg-sky-400' : 'border-white/20 bg-transparent'
          }`}
        >
          {active && <span className="h-1.5 w-1.5 rounded-full bg-slate-950" />}
        </span>
      </div>
      <p className="mt-2 text-[11px] leading-relaxed text-slate-400">{desc}</p>
    </button>
  )
}

function InfoRow({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="flex items-start justify-between gap-4">
      <span className="shrink-0 text-slate-500">{label}</span>
      <span className={`break-all text-right text-slate-300 ${mono ? 'font-mono text-[11px]' : ''}`}>{value}</span>
    </div>
  )
}
