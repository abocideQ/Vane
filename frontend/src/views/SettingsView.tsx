import React, { useEffect, useRef, useState } from 'react'
import { api, apiURL, formatClock, LogEntry, Settings, Status } from '../api'
import { Badge, Card, Icon, Spinner, Toggle } from '../components/ui'
import type { Notify } from '../App'

const LEVEL_STYLE: Record<string, string> = {
  error: 'text-rose-300',
  warn: 'text-amber-300',
  info: 'text-slate-300',
  kernel: 'text-sky-300/80',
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
  const [elevating, setElevating] = useState(false)
  const [logs, setLogs] = useState<LogEntry[]>([])
  const [logsAuto, setLogsAuto] = useState(true)
  const logBox = useRef<HTMLDivElement | null>(null)

  // Sync form when server-side settings change (e.g. after save or another view).
  useEffect(() => {
    setMixedPort(String(s.mixedPort))
    setAllowLan(s.allowLan)
    setStaggerMs(s.staggerMs)
    setSmartFallbackProxy(s.smartFallbackProxy)
    setLogLevel(s.logLevel || 'info')
    setAutoStart(s.autoStart)
    setMihomoPath(s.mihomoPath || '')
  }, [s.mixedPort, s.allowLan, s.staggerMs, s.smartFallbackProxy, s.logLevel, s.autoStart, s.mihomoPath])

  const loadLogs = async () => {
    try {
      const list = await api<LogEntry[]>('/api/logs?limit=250')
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

  useEffect(() => {
    if (logsAuto && logBox.current) {
      logBox.current.scrollTop = logBox.current.scrollHeight
    }
  }, [logs, logsAuto])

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
      notify(`设置已保存（代理端口 ${updated.mixedPort}，错峰阈值 ${updated.staggerMs}ms）`, 'success')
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
        notify('已授予 mihomo TUN 权限（cap_net_admin,cap_net_bind_service）', 'success')
      } else {
        await api('/api/elevate', { method: 'POST' })
        notify('已请求管理员权限，请在新窗口中确认 UAC', 'success')
      }
      await refresh()
    } catch (e: any) {
      notify(e?.message || '提权失败', 'error')
    } finally {
      setGranting(false)
    }
  }

  return (
    <div className="space-y-6">
      <div className="grid gap-6 xl:grid-cols-3">
        <Card
          className="xl:col-span-2"
          title="代理与分流设置"
          subtitle="端口 / 允许局域网 / 日志级别变更会重新生成干净的 runtime.yaml 并热重载；错峰阈值与兜底子开关立即生效"
          right={
            <button className="btn-primary btn-sm" disabled={saving} onClick={save}>
              {saving ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="save" className="h-3.5 w-3.5" />}
              保存设置
            </button>
          }
        >
          <div className="grid gap-5 md:grid-cols-2">
            <div>
              <label className="label">混合代理端口（HTTP / SOCKS5）</label>
              <input className="input font-mono" value={mixedPort} onChange={(e) => setMixedPort(e.target.value.replace(/[^\d]/g, ''))} />
              <p className="mt-1 text-[11px] text-slate-500">默认 7890；当前生效端口 {s.mixedPort}</p>
            </div>
            <div>
              <label className="label">日志级别</label>
              <select className="input" value={logLevel} onChange={(e) => setLogLevel(e.target.value)}>
                <option value="silent">silent</option>
                <option value="error">error</option>
                <option value="warning">warning</option>
                <option value="info">info</option>
                <option value="debug">debug</option>
              </select>
            </div>

            <div className="flex items-center justify-between rounded-xl border border-white/[0.06] bg-white/[0.02] px-4 py-3">
              <div>
                <div className="text-sm font-medium text-slate-200">允许局域网连接</div>
                <div className="mt-0.5 text-[11px] text-slate-500">监听 0.0.0.0:{s.mixedPort}，供同一局域网设备使用代理</div>
              </div>
              <Toggle checked={allowLan} onChange={setAllowLan} />
            </div>

            <div className="flex items-center justify-between rounded-xl border border-white/[0.06] bg-white/[0.02] px-4 py-3">
              <div>
                <div className="text-sm font-medium text-slate-200">开机自启</div>
                <div className="mt-0.5 text-[11px] text-slate-500">
                  {status.platform === 'windows' ? '写入 HKCU\\...\\Run' : '写入 ~/.config/autostart/vane.desktop'}
                </div>
              </div>
              <Toggle checked={autoStart} onChange={setAutoStart} />
            </div>

            <div className="md:col-span-2">
              <div className="mb-1.5 flex items-center justify-between">
                <label className="label mb-0">错峰竞速阈值（直连等待多久后并发拉起代理）</label>
                <span className="font-mono text-sm text-sky-300">{staggerMs} ms</span>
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
                <span>150ms（更快切换）</span>
                <span>300ms（默认）</span>
                <span>600ms（更信任直连）</span>
              </div>
            </div>

            <div className="flex items-start justify-between gap-4 rounded-xl border border-white/[0.06] bg-white/[0.02] px-4 py-3 md:col-span-2">
              <div>
                <div className="text-sm font-medium text-slate-200">智能模式兜底策略</div>
                <div className="mt-1 text-[11px] leading-relaxed text-slate-500">
                  <span className={!smartFallbackProxy ? 'text-sky-300' : ''}>自动测直连（默认）</span>：未命中规则的流量交给 Smart Router 脚本 / 缓存 / 错峰竞速。
                  <br />
                  <span className={smartFallbackProxy ? 'text-sky-300' : ''}>纯净海外直走代理</span>：Vane-Fallback 直接选择 Vane-Proxy，不经过 Smart Router（仍保留脚本与事件日志能力需手动切回）。
                </div>
              </div>
              <Toggle checked={smartFallbackProxy} onChange={setSmartFallbackProxy} />
            </div>

            <div className="md:col-span-2">
              <label className="label">mihomo 内核路径（可选，留空自动搜索）</label>
              <input
                className="input font-mono text-xs"
                placeholder="留空：依次搜索程序目录 / bin / PATH / 数据目录"
                value={mihomoPath}
                onChange={(e) => setMihomoPath(e.target.value)}
              />
              <p className="mt-1 text-[11px] text-slate-500">
                当前使用：<span className="font-mono text-slate-400">{status.kernel.binPath || '未找到'}</span>
                {status.kernel.version ? ` · ${status.kernel.version}` : ''}
              </p>
            </div>
          </div>
        </Card>

        <div className="space-y-6">
          <Card title="TUN 权限状态">
            <div className="flex items-center gap-3">
              <div className={`flex h-11 w-11 items-center justify-center rounded-2xl ${status.tun.ready ? 'bg-emerald-500/15 text-emerald-300' : 'bg-amber-500/15 text-amber-300'}`}>
                <Icon name="shield" className="h-5 w-5" />
              </div>
              <div>
                <div className="text-sm font-semibold text-white">{status.tun.ready ? '已就绪' : '权限不足'}</div>
                <div className="mt-0.5 break-all text-[11px] text-slate-500">{status.tun.detail || '—'}</div>
              </div>
            </div>
            <div className="mt-3 rounded-xl bg-ink-950/50 px-3 py-2 font-mono text-[10px] break-all text-slate-500">
              {status.tun.binPath || '未找到 mihomo 内核'}
            </div>
            {!status.tun.ready && (
              <button className="btn-primary mt-4 w-full" disabled={granting} onClick={grantTun}>
                {granting ? <Spinner className="h-4 w-4" /> : <Icon name="shield" className="h-4 w-4" />}
                {status.platform === 'linux' ? '一键授予 TUN 权限（pkexec setcap）' : '以管理员身份重启（UAC）'}
              </button>
            )}
            <p className="mt-3 text-[11px] leading-relaxed text-slate-500">
              {status.platform === 'linux'
                ? '授权一次后，普通用户即可免密启停 TUN。执行命令：pkexec setcap cap_net_admin,cap_net_bind_service=+ep <mihomo_path>'
                : 'Windows 下 TUN 模式需要 Vane 与 mihomo 以管理员身份运行；点击按钮会通过 UAC 重新拉起带管理员权限的新实例。'}
            </p>
          </Card>

          <Card title="运行信息">
            <div className="space-y-1.5 text-xs">
              <InfoRow label="版本" value={`v${status.version}`} />
              <InfoRow label="平台" value={status.platform} />
              <InfoRow label="当前模式" value={status.mode} />
              <InfoRow label="接管方式" value={status.takeover} />
              <InfoRow label="Smart Router" value={status.smartRouter.addr || '—'} />
              <InfoRow label="中继端口" value={String(status.relayPort)} />
              <InfoRow label="数据目录" value={status.dataDir} mono />
            </div>
          </Card>
        </div>
      </div>

      <Card
        title="运行日志"
        subtitle="应用日志与 mihomo 内核输出（最近 250 条）"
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
              <Icon name="download" className="h-3.5 w-3.5" /> 导出日志
            </a>
          </div>
        }
      >
        <div ref={logBox} className="h-80 overflow-y-auto rounded-xl border border-white/[0.06] bg-black/40 p-3 font-mono text-[11px] leading-relaxed">
          {logs.length === 0 ? (
            <div className="py-10 text-center text-slate-600">暂无日志</div>
          ) : (
            logs.map((l, i) => (
              <div key={i} className="flex gap-2 whitespace-pre-wrap break-all py-[1px]">
                <span className="shrink-0 text-slate-600">{formatClock(l.time)}</span>
                <span className={`shrink-0 uppercase ${LEVEL_STYLE[l.level] || 'text-slate-400'}`}>[{l.level}]</span>
                <span className={LEVEL_STYLE[l.level] || 'text-slate-400'}>{l.message}</span>
              </div>
            ))
          )}
        </div>
      </Card>
    </div>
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
