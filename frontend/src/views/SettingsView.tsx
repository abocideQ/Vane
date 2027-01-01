import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  api,
  apiDownload,
  formatBytes,
  formatClock,
  LogEntry,
  MODE_LABEL,
  Settings,
  Status,
  TAKEOVER_LABEL,
  UpdateInfo,
} from '../api'
import { Icon, Segmented, Spinner, Toggle } from '../components/ui'
import type { Notify } from '../App'

type LogFilter = 'all' | 'error' | 'warn' | 'kernel'

const LEVEL_STYLE: Record<string, string> = {
  error: 'text-g-red',
  warn: 'text-g-amber',
  info: 'text-g-text',
  kernel: 'text-g-muted',
}
const LEVEL_LABEL: Record<string, string> = {
  error: '错误',
  warn: '警告',
  info: '信息',
  kernel: '内核',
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
  const [logLevel, setLogLevel] = useState(s.logLevel || 'info')
  const [staggerMs, setStaggerMs] = useState(s.staggerMs)
  const [mihomoPath, setMihomoPath] = useState(s.mihomoPath || '')
  const [busy, setBusy] = useState<string | null>(null)
  const [granting, setGranting] = useState(false)
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [updateInfo, setUpdateInfo] = useState<UpdateInfo | null>(null)
  const [checkingUpdate, setCheckingUpdate] = useState(false)
  const [downloadingUpdate, setDownloadingUpdate] = useState(false)
  const [downloadedPath, setDownloadedPath] = useState('')
  const [updateError, setUpdateError] = useState('')
  const [selectedAsset, setSelectedAsset] = useState('')
  const [logs, setLogs] = useState<LogEntry[]>([])
  const [logsAuto, setLogsAuto] = useState(true)
  const [logFilter, setLogFilter] = useState<LogFilter>('all')
  const [logQuery, setLogQuery] = useState('')
  const logBox = useRef<HTMLDivElement | null>(null)
  const staggerGuard = useRef(false)

  useEffect(() => setMixedPort(String(s.mixedPort)), [s.mixedPort])
  useEffect(() => setLogLevel(s.logLevel || 'info'), [s.logLevel])
  useEffect(() => setStaggerMs(s.staggerMs), [s.staggerMs])
  useEffect(() => setMihomoPath(s.mihomoPath || ''), [s.mihomoPath])

  const patch = async (body: Record<string, any>, key: string, okMsg?: string): Promise<boolean> => {
    if (busy) return false
    setBusy(key)
    try {
      await api<Settings>('/api/settings', { method: 'PUT', body })
      if (okMsg) notify(okMsg, 'success')
      await refresh()
      return true
    } catch (e: any) {
      notify(e?.message || '保存失败', 'error')
      await refresh()
      return false
    } finally {
      setBusy(null)
    }
  }

  const commitPort = async () => {
    if (mixedPort === String(s.mixedPort) || busy) return
    const port = parseInt(mixedPort, 10)
    if (!Number.isFinite(port) || port < 1 || port > 65535) {
      notify('端口需在 1–65535 之间', 'error')
      setMixedPort(String(s.mixedPort))
      return
    }
    const ok = await patch({ mixedPort: port }, 'port', `端口已改为 ${port}`)
    if (!ok) setMixedPort(String(s.mixedPort))
  }

  const commitStagger = async () => {
    if (staggerGuard.current || staggerMs === s.staggerMs || busy) return
    staggerGuard.current = true
    try {
      const ok = await patch({ staggerMs }, 'stagger', `直连等待上限已设为 ${staggerMs} ms`)
      if (!ok) setStaggerMs(s.staggerMs)
    } finally {
      staggerGuard.current = false
    }
  }

  const commitMihomoPath = async () => {
    const next = mihomoPath.trim()
    if (next === (s.mihomoPath || '') || busy) return
    const ok = await patch({ mihomoPath: next }, 'mihomoPath', '内核路径已更新')
    if (!ok) setMihomoPath(s.mihomoPath || '')
  }

  const grantTun = async () => {
    if (granting) return
    setGranting(true)
    try {
      if (status.platform === 'linux') {
        await api('/api/tun/grant', { method: 'POST' })
        notify('已授予虚拟网卡权限', 'success')
      } else {
        await api('/api/elevate', { method: 'POST' })
        notify('正在以管理员身份重新启动…', 'info')
      }
      await refresh()
    } catch (e: any) {
      notify(e?.message || '操作失败', 'error')
    } finally {
      setGranting(false)
    }
  }

  // Load the cached update-check result (a background check runs shortly after
  // startup). If it has not finished yet, poll the local cache briefly.
  useEffect(() => {
    let cancelled = false
    let timer = 0
    let attempts = 0
    const load = () => {
      api<UpdateInfo>('/api/update')
        .then((info) => {
          if (cancelled) return
          if (info && info.checked) {
            setUpdateInfo(info)
            const rec = info.recommendedAsset || (info.assets && info.assets[0]?.name) || ''
            setSelectedAsset(rec)
            return
          }
          if (attempts++ < 12) timer = window.setTimeout(load, 2500)
        })
        .catch(() => {
          if (!cancelled && attempts++ < 12) timer = window.setTimeout(load, 2500)
        })
    }
    load()
    return () => {
      cancelled = true
      if (timer) window.clearTimeout(timer)
    }
  }, [status.updateAvailable])

  const checkUpdate = async () => {
    if (checkingUpdate) return
    setCheckingUpdate(true)
    setUpdateError('')
    setDownloadedPath('')
    try {
      const info = await api<UpdateInfo>('/api/update/check', { method: 'POST' })
      setUpdateInfo(info)
      const rec = info.recommendedAsset || (info.assets && info.assets[0]?.name) || ''
      setSelectedAsset(rec)
      if (info.hasUpdate) {
        notify(`发现新版本 ${info.latestVersion}`, 'success')
      } else {
        notify(`已是最新版本 v${info.currentVersion.replace(/^v/i, '')}`, 'info')
      }
      await refresh()
    } catch (e: any) {
      const msg = e?.message || '检查更新失败'
      setUpdateError(msg)
      notify(msg, 'error')
    } finally {
      setCheckingUpdate(false)
    }
  }

  const downloadUpdate = async () => {
    if (!selectedAsset || downloadingUpdate) return
    setDownloadingUpdate(true)
    setUpdateError('')
    try {
      const res = await api<{ path: string; asset: string }>('/api/update/download', {
        method: 'POST',
        body: { asset: selectedAsset },
      })
      setDownloadedPath(res.path)
      notify(`更新包已下载：${selectedAsset}`, 'success')
    } catch (e: any) {
      const msg = e?.message || '下载更新包失败'
      setUpdateError(msg)
      notify(msg, 'error')
    } finally {
      setDownloadingUpdate(false)
    }
  }

  const openReleasePage = async () => {
    const url = updateInfo?.htmlUrl
    if (!url) return
    try {
      await api('/api/update/open', { method: 'POST', body: { url } })
    } catch {
      window.open(url, '_blank', 'noopener,noreferrer')
    }
  }

  const revealDownloaded = async () => {
    if (!downloadedPath) return
    try {
      await api('/api/update/reveal', { method: 'POST', body: { path: downloadedPath } })
    } catch (e: any) {
      notify(e?.message || '打开文件夹失败', 'error')
    }
  }

  const assetInstallHint = (() => {
    const n = selectedAsset.toLowerCase()
    if (n.endsWith('.deb')) return '安装方式：sudo apt install ./文件名'
    if (n.endsWith('.appimage')) return '使用方式：chmod +x 后直接运行，或运行 scripts/install-appimage.sh 集成应用菜单与图标'
    if (n.endsWith('.zip')) return '解压得到 Vane 目录，运行其中的 Vane.exe'
    if (n.endsWith('.tar.gz')) return '解压得到 Vane 目录，运行其中的 Vane'
    return '下载完成后按发布说明安装并重新启动 Vane'
  })()

  // Logs are only polled while the diagnostics panel is expanded.
  useEffect(() => {
    if (!advancedOpen) return
    let stop = false
    const load = async () => {
      try {
        const list = await api<LogEntry[]>('/api/logs?limit=300')
        if (!stop) setLogs(Array.isArray(list) ? list : [])
      } catch {
        /* ignore transient errors */
      }
    }
    load()
    const id = window.setInterval(load, 1500)
    return () => {
      stop = true
      window.clearInterval(id)
    }
  }, [advancedOpen])

  const filteredLogs = useMemo(() => {
    const q = logQuery.trim().toLowerCase()
    return logs.filter((l) => {
      if (logFilter === 'kernel' && l.source !== 'kernel') return false
      if (logFilter === 'error' && l.level !== 'error') return false
      if (logFilter === 'warn' && l.level !== 'warn') return false
      if (q && !`${l.source || ''} ${l.message}`.toLowerCase().includes(q)) return false
      return true
    })
  }, [logs, logFilter, logQuery])

  useEffect(() => {
    if (advancedOpen && logsAuto && logBox.current) {
      logBox.current.scrollTop = logBox.current.scrollHeight
    }
  }, [filteredLogs, logsAuto, advancedOpen])

  const exportLogs = async () => {
    try {
      const stamp = new Date().toISOString().replace(/[-:T]/g, '').slice(0, 14)
      await apiDownload('/api/logs/export', `vane-logs-${stamp}.txt`)
    } catch (e: any) {
      notify(e?.message || '导出失败', 'error')
    }
  }

  return (
    <div className="space-y-4">
      <h1 className="mb-5 text-[28px] font-normal tracking-tight text-g-text md:text-[32px]">设置</h1>

      {/* General */}
      <section className="overflow-hidden rounded-[24px] bg-g-surface">
        <div className="divide-y divide-white/[0.045]">
          <div className="flex items-center justify-between gap-4 px-5 py-4">
            <div className="min-w-0">
              <div className="text-sm text-g-text">代理端口</div>
              <div className="mt-0.5 text-xs text-g-muted">本机 HTTP / SOCKS5 混合端口</div>
            </div>
            <div className="flex shrink-0 items-center gap-2">
              <input
                value={mixedPort}
                onChange={(e) => setMixedPort(e.target.value.replace(/[^\d]/g, ''))}
                onBlur={commitPort}
                onKeyDown={(e) => e.key === 'Enter' && (e.target as HTMLInputElement).blur()}
                inputMode="numeric"
                className="w-24 rounded-full bg-g-bg px-3.5 py-1.5 text-right font-mono text-sm text-g-text focus:outline-none focus:ring-1 focus:ring-g-accent/60"
              />
              {busy === 'port' && <Spinner className="h-4 w-4 text-g-accent" />}
            </div>
          </div>

          <div className="flex items-center justify-between gap-4 px-5 py-4">
            <div className="min-w-0">
              <div className="text-sm text-g-text">允许局域网连接</div>
              <div className="mt-0.5 text-xs text-g-muted">让同一网络下的其他设备使用此代理</div>
            </div>
            <Toggle
              checked={s.allowLan}
              disabled={!!busy}
              onChange={(v) => patch({ allowLan: v }, 'allowLan', v ? '已允许局域网连接' : '已关闭局域网连接')}
            />
          </div>

          <div className="flex items-center justify-between gap-4 px-5 py-4">
            <div className="min-w-0">
              <div className="text-sm text-g-text">开机自启</div>
              <div className="mt-0.5 text-xs text-g-muted">登录系统后自动启动 Vane</div>
            </div>
            <Toggle
              checked={status.autoStart}
              disabled={!!busy}
              onChange={(v) => patch({ autoStart: v }, 'autoStart', v ? '已开启开机自启' : '已关闭开机自启')}
            />
          </div>

          <div className="flex items-center justify-between gap-4 px-5 py-4">
            <div className="min-w-0">
              <div className="text-sm text-g-text">日志级别</div>
              <div className="mt-0.5 text-xs text-g-muted">日常使用建议保持 info</div>
            </div>
            <select
              value={logLevel}
              disabled={!!busy}
              onChange={(e) => {
                const v = e.target.value
                setLogLevel(v)
                patch({ logLevel: v }, 'logLevel', '日志级别已更新')
              }}
              className="rounded-full bg-g-bg px-3.5 py-1.5 text-xs text-g-text focus:outline-none focus:ring-1 focus:ring-g-accent/60"
            >
              <option value="silent" className="bg-g-surface">silent</option>
              <option value="error" className="bg-g-surface">error</option>
              <option value="warning" className="bg-g-surface">warning</option>
              <option value="info" className="bg-g-surface">info</option>
              <option value="debug" className="bg-g-surface">debug</option>
            </select>
          </div>
        </div>
      </section>

      {/* Smart fallback */}
      <section className="rounded-[24px] bg-g-surface px-5 py-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="min-w-0">
            <div className="text-sm text-g-text">未知网站默认行为</div>
            <div className="mt-0.5 text-xs text-g-muted">不在名单里的网站走哪条路</div>
          </div>
          <Segmented
            value={s.smartFallbackProxy ? 'proxy' : 'auto'}
            onChange={(v) => {
              const next = v === 'proxy'
              if (next !== s.smartFallbackProxy) {
                patch({ smartFallbackProxy: next }, 'fallback', next ? '未知网站将直接走代理' : '未知网站将先试直连')
              }
            }}
            items={[
              { key: 'auto', label: '先试直连' },
              { key: 'proxy', label: '直接走代理' },
            ]}
          />
        </div>

        <div className="mt-5 border-t border-white/[0.045] pt-4">
          <div className="mb-2 flex items-center justify-between gap-3">
            <div className="text-sm text-g-text">直连等待上限（{staggerMs} ms）</div>
            {busy === 'stagger' && <Spinner className="h-3.5 w-3.5 text-g-accent" />}
          </div>
          <input
            type="range"
            min={150}
            max={600}
            step={10}
            value={staggerMs}
            disabled={!!busy}
            onChange={(e) => setStaggerMs(parseInt(e.target.value, 10))}
            onPointerUp={commitStagger}
            onTouchEnd={commitStagger}
            onKeyUp={commitStagger}
            onBlur={commitStagger}
            className="w-full accent-white"
          />
          <div className="mt-1.5 flex justify-between text-[10px] text-g-dim">
            <span>150 ms</span>
            <span className="text-g-muted">直连超过这个时间，就同时尝试代理</span>
            <span>600 ms</span>
          </div>
        </div>
      </section>

      {/* TUN permission */}
      {status.tun.ready ? (
        <div className="flex items-center gap-2 px-5 text-xs text-g-green">
          <Icon name="check" className="h-3.5 w-3.5" />
          全局网卡权限已就绪
        </div>
      ) : (
        <section className="flex flex-wrap items-center justify-between gap-4 rounded-[24px] bg-g-surface px-5 py-4">
          <div className="min-w-0">
            <div className="text-sm text-g-text">开启全局网卡还需要权限</div>
            <div className="mt-1 break-all text-xs leading-relaxed text-g-muted">{status.tun.detail || '请提升 Vane 的运行权限'}</div>
          </div>
          <button className="btn-primary shrink-0" disabled={granting} onClick={grantTun}>
            {granting ? <Spinner className="h-4 w-4" /> : null}
            {status.platform === 'linux' ? '一键授权' : '以管理员身份重启'}
          </button>
        </section>
      )}

      {/* Version & updates */}
      <section className="rounded-[24px] bg-g-surface px-5 py-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <span className="text-sm text-g-text">版本更新</span>
              <span className="rounded-full bg-g-bg px-2 py-0.5 font-mono text-[10px] text-g-muted">v{status.version}</span>
            </div>
            {updateInfo?.checked ? (
              updateInfo.hasUpdate ? (
                <div className="mt-1 text-xs text-g-accent">发现新版本 {updateInfo.latestVersion}</div>
              ) : (
                <div className="mt-1 text-xs text-g-muted">已是最新版本</div>
              )
            ) : (
              <div className="mt-1 text-xs text-g-muted">从 GitHub Releases 检查新版本</div>
            )}
          </div>
          <button className="btn-ghost btn-sm" disabled={checkingUpdate} onClick={checkUpdate}>
            {checkingUpdate ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="refresh" className="h-3.5 w-3.5" />}
            检查更新
          </button>
        </div>

        {updateInfo?.checked && updateInfo.hasUpdate && (
          <div className="mt-4 space-y-3 border-t border-white/[0.045] pt-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="text-sm text-g-text">{updateInfo.releaseName || updateInfo.latestVersion}</div>
              {updateInfo.publishedAt && (
                <span className="text-[11px] text-g-dim">{new Date(updateInfo.publishedAt).toLocaleDateString('zh-CN')}</span>
              )}
            </div>
            {updateInfo.notes && (
              <div className="max-h-36 overflow-y-auto whitespace-pre-line rounded-2xl bg-g-bg p-3 text-[11px] leading-relaxed text-g-muted">
                {updateInfo.notes}
              </div>
            )}
            {updateInfo.assets.length > 0 ? (
              <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
                <select
                  className="input min-w-0 flex-1 px-3 py-2 text-xs"
                  value={selectedAsset}
                  onChange={(e) => setSelectedAsset(e.target.value)}
                >
                  {updateInfo.assets.map((a) => (
                    <option key={a.name} value={a.name} className="bg-g-surface">
                      {a.name}（{formatBytes(a.size)}）
                    </option>
                  ))}
                </select>
                <div className="flex shrink-0 gap-2">
                  <button className="btn-primary btn-sm" disabled={downloadingUpdate || !selectedAsset} onClick={downloadUpdate}>
                    {downloadingUpdate ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="download" className="h-3.5 w-3.5" />}
                    {downloadingUpdate ? '下载中…' : '下载更新包'}
                  </button>
                  <button className="btn-ghost btn-sm" onClick={openReleasePage}>
                    打开发布页
                  </button>
                </div>
              </div>
            ) : (
              <button className="btn-primary btn-sm" onClick={openReleasePage}>
                打开发布页
              </button>
            )}
            {selectedAsset && <p className="text-[11px] leading-relaxed text-g-dim">{assetInstallHint}</p>}
            {downloadedPath && (
              <div className="rounded-2xl bg-g-bg p-3">
                <div className="text-[11px] text-g-green">更新包已下载</div>
                <div className="mt-1 break-all font-mono text-[10px] text-g-muted">{downloadedPath}</div>
                <button className="btn-ghost btn-sm mt-2" onClick={revealDownloaded}>
                  打开所在文件夹
                </button>
              </div>
            )}
          </div>
        )}
        {updateError && <div className="mt-3 text-[11px] leading-relaxed text-g-red">{updateError}</div>}
      </section>

      {/* Advanced & diagnostics (collapsed by default) */}
      <section className="overflow-hidden rounded-[24px] bg-g-surface">
        <button
          onClick={() => setAdvancedOpen((v) => !v)}
          className="flex w-full items-center justify-between px-5 py-4 text-left transition-colors hover:bg-white/[0.08]"
        >
          <span className="text-sm text-g-text">高级与诊断</span>
          <Icon name="chevronDown" className={`h-4 w-4 text-g-muted transition-transform ${advancedOpen ? 'rotate-180' : ''}`} />
        </button>

        {advancedOpen && (
          <div className="border-t border-white/[0.045] px-5 pb-5 pt-4">
            <div>
              <label className="label">内核路径（留空自动查找）</label>
              <div className="flex items-center gap-2">
                <input
                  className="input flex-1 font-mono text-xs"
                  placeholder="自动搜索程序目录、bin、PATH 与数据目录"
                  value={mihomoPath}
                  onChange={(e) => setMihomoPath(e.target.value)}
                  onBlur={commitMihomoPath}
                  onKeyDown={(e) => e.key === 'Enter' && (e.target as HTMLInputElement).blur()}
                />
                {busy === 'mihomoPath' && <Spinner className="h-4 w-4 text-g-accent" />}
              </div>
            </div>

            <div className="mt-5 grid gap-x-8 gap-y-2 text-xs sm:grid-cols-2">
              <InfoRow label="版本" value={`v${status.version}`} />
              <InfoRow label="平台" value={status.platform} />
              <InfoRow label="当前模式" value={MODE_LABEL[status.mode] || status.mode} />
              <InfoRow label="接管范围" value={TAKEOVER_LABEL[status.takeover] || status.takeover} />
              <InfoRow label="内核版本" value={status.kernel.version || '—'} mono />
              <InfoRow label="内核 PID" value={status.kernel.pid ? String(status.kernel.pid) : '—'} mono />
              <InfoRow label="内核路径" value={status.kernel.binPath || '未找到'} mono />
              <InfoRow label="Smart Router" value={status.smartRouter.addr || '—'} mono />
              <InfoRow label="中继端口" value={String(status.relayPort)} mono />
              <InfoRow label="数据目录" value={status.dataDir} mono />
            </div>
            {status.kernel.lastError && (
              <div className="mt-3 rounded-2xl bg-g-red/10 px-4 py-2.5 text-xs leading-relaxed text-g-red">{status.kernel.lastError}</div>
            )}

            <div className="mt-5 border-t border-white/[0.045] pt-4">
              <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                <span className="text-sm text-g-text">运行日志</span>
                <div className="flex items-center gap-1">
                  <label className="mr-1 flex cursor-pointer items-center gap-1.5 text-[11px] text-g-muted">
                    <input type="checkbox" checked={logsAuto} onChange={(e) => setLogsAuto(e.target.checked)} className="h-3.5 w-3.5 accent-white" />
                    自动滚动
                  </label>
                  <button className="btn-ghost btn-sm" onClick={exportLogs}>
                    <Icon name="download" className="h-3.5 w-3.5" /> 导出
                  </button>
                </div>
              </div>
              <div className="mb-3 flex flex-wrap items-center gap-2">
                <Segmented
                  value={logFilter}
                  onChange={setLogFilter}
                  items={[
                    { key: 'all', label: '全部' },
                    { key: 'error', label: '错误' },
                    { key: 'warn', label: '警告' },
                    { key: 'kernel', label: '内核' },
                  ]}
                />
                <input
                  value={logQuery}
                  onChange={(e) => setLogQuery(e.target.value)}
                  placeholder="搜索日志"
                  className="input h-8 w-40 rounded-full py-1 text-xs"
                />
              </div>
              <div ref={logBox} className="h-72 overflow-y-auto rounded-2xl border border-white/[0.06] bg-black/60 p-3 font-mono text-[11px] leading-relaxed">
                {filteredLogs.length === 0 ? (
                  <div className="py-12 text-center text-g-dim">暂无日志</div>
                ) : (
                  filteredLogs.map((l, i) => (
                    <div key={i} className="flex gap-2 whitespace-pre-wrap break-all py-[1px]">
                      <span className="shrink-0 text-g-dim">{formatClock(l.time)}</span>
                      {l.source && l.source !== 'app' && <span className="shrink-0 text-g-dim">[{l.source}]</span>}
                      <span className={`shrink-0 ${LEVEL_STYLE[l.level] || 'text-g-muted'}`}>{LEVEL_LABEL[l.level] || l.level}</span>
                      <span className={LEVEL_STYLE[l.level] || 'text-g-muted'}>{l.message}</span>
                    </div>
                  ))
                )}
              </div>
            </div>
          </div>
        )}
      </section>
    </div>
  )
}

function InfoRow({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="flex items-start justify-between gap-4">
      <span className="shrink-0 text-g-muted">{label}</span>
      <span className={`break-all text-right text-g-text ${mono ? 'font-mono text-[11px]' : ''}`}>{value}</span>
    </div>
  )
}
