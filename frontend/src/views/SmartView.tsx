import React, { useEffect, useMemo, useState } from 'react'
import {
  api,
  formatClock,
  formatTTL,
  LearningEntry,
  Override,
  ScriptResult,
  Status,
} from '../api'
import { Badge, Card, EmptyState, Icon, Spinner } from '../components/ui'
import type { Notify } from '../App'

const DECISION_LABEL: Record<string, string> = {
  DIRECT: '直连',
  PROXY: '代理',
  REJECT: '阻断',
  FAILED: '失败',
  AUTO: '自动',
}

const DECISION_TONE: Record<string, string> = {
  DIRECT: 'green',
  PROXY: 'sky',
  REJECT: 'rose',
  FAILED: 'amber',
  AUTO: 'slate',
}

const SOURCE_LABEL: Record<string, string> = {
  override: '永久锁定',
  script: 'JS 脚本',
  cache: '学习缓存',
  'dns-pollution': 'DNS 防污染',
  race: '错峰竞速',
  udp: 'UDP 快判',
}

const TARGET_OPTIONS = ['DIRECT', 'PROXY', 'PROXY:US', 'PROXY:JP', 'PROXY:HK', 'PROXY:SG', 'PROXY:TW', 'PROXY:UK', 'REJECT']

function decisionLabel(d: string): string {
  if (d.startsWith('PROXY:')) return `${DECISION_LABEL.PROXY} · ${d.slice(6)}`
  return DECISION_LABEL[d] || d
}

function friendlyCache(raw: string): string {
  if (raw.includes('direct-blocked') || raw.includes('dns-pollution')) return '代理缓存 · 7 天'
  if (raw.includes('stagger-timeout') || raw.includes('direct-failed')) return '回退代理 · 30 分钟'
  if (raw.includes('direct-ok') || raw.includes('direct-tcp-ok')) return '直连可用 · 24 小时'
  return raw
}

function friendlyReason(e: LearningEntry): string {
  const r = e.reason || ''
  if (r.startsWith('override:')) {
    const target = e.decision === 'DIRECT' ? '直连' : e.decision === 'REJECT' ? '阻断' : '代理'
    return `命中永久锁定规则，直接${target}`
  }
  if (r.startsWith('script-degraded:')) return '脚本异常，已自动降级为 AUTO'
  if (r.startsWith('script:')) return `脚本 onRoute 返回 ${r.slice(7).trim()}`
  if (r.startsWith('cache:')) return `命中学习缓存：${friendlyCache(r.slice(6).trim())}`
  if (r.startsWith('dns-pollution')) return 'DNS 返回私有或保留地址，按污染处理并走代理'
  if (r.startsWith('direct-blocked')) return '直连被阻断（RST / TLS 异常），已立即切换代理'
  if (r.startsWith('direct-failed')) return '直连未建立有效连接，已自动切换代理'
  if (r.startsWith('stagger-timeout')) return '直连超时，已并发拉起代理并接管连接'
  if (r === 'direct-ok') return '直连握手成功，首包重放无额外延迟'
  if (r === 'direct-tcp-ok') return '直连 TCP 连接成功'
  return r
}

export default function SmartView({
  status,
  learning,
  setLearning,
  notify,
  refresh,
}: {
  status: Status
  learning: LearningEntry[]
  setLearning: React.Dispatch<React.SetStateAction<LearningEntry[]>>
  notify: Notify
  refresh: () => Promise<void>
}) {
  const [overrides, setOverrides] = useState<Override[]>([])
  const [ovHost, setOvHost] = useState('')
  const [ovTarget, setOvTarget] = useState('DIRECT')
  const [ovBusy, setOvBusy] = useState(false)
  const [lockBusy, setLockBusy] = useState<string | null>(null)
  const [delBusy, setDelBusy] = useState<string | null>(null)

  const [source, setSource] = useState('')
  const [savedSource, setSavedSource] = useState('')
  const [template, setTemplate] = useState('')
  const [scriptLoading, setScriptLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [compileError, setCompileError] = useState('')
  const [testHost, setTestHost] = useState('www.amazon.com')
  const [testPort, setTestPort] = useState('443')
  const [testProtocol, setTestProtocol] = useState('tcp')
  const [testIP, setTestIP] = useState('')
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<ScriptResult | null>(null)

  const loadOverrides = async () => {
    try {
      const list = await api<Override[]>('/api/overrides')
      setOverrides(Array.isArray(list) ? list : [])
    } catch (e: any) {
      notify(e?.message || '加载永久锁定表失败', 'error')
    }
  }

  useEffect(() => {
    loadOverrides()
    api<LearningEntry[]>('/api/learning?limit=120')
      .then((list) => setLearning(Array.isArray(list) ? list : []))
      .catch(() => {})
    api<{ source: string; compileError?: string; defaultTemplate?: string }>('/api/script')
      .then((res) => {
        setSource(res.source || '')
        setSavedSource(res.source || '')
        setCompileError(res.compileError || '')
        setTemplate(res.defaultTemplate || '')
      })
      .catch((e: any) => notify(e?.message || '加载脚本失败', 'error'))
      .finally(() => setScriptLoading(false))
  }, [])

  const dirty = source !== savedSource

  const lock = async (host: string, target: string) => {
    const key = `${host}:${target}`
    if (lockBusy) return
    setLockBusy(key)
    try {
      await api('/api/overrides', { method: 'POST', body: { host, target } })
      notify(`已永久锁定 ${host} → ${target}，旧连接同步清理`, 'success')
      await Promise.all([loadOverrides(), refresh()])
    } catch (e: any) {
      notify(e?.message || '锁定失败', 'error')
    } finally {
      setLockBusy(null)
    }
  }

  const addOverride = async () => {
    let host = ovHost.trim()
    let type: string | undefined
    if (host.startsWith('=')) {
      host = host.slice(1).trim()
      type = 'domain'
    }
    if (!host) {
      notify('请输入要锁定的域名、IP 或 CIDR', 'error')
      return
    }
    if (ovBusy) return
    setOvBusy(true)
    try {
      const body: any = { host, target: ovTarget }
      if (type) body.type = type
      await api('/api/overrides', { method: 'POST', body })
      notify(`已永久锁定 ${host} → ${ovTarget}`, 'success')
      setOvHost('')
      await Promise.all([loadOverrides(), refresh()])
    } catch (e: any) {
      notify(e?.message || '添加锁定失败', 'error')
    } finally {
      setOvBusy(false)
    }
  }

  const removeOverride = async (host: string) => {
    if (delBusy) return
    setDelBusy(host)
    try {
      await api(`/api/overrides?host=${encodeURIComponent(host)}`, { method: 'DELETE' })
      notify(`已移除锁定 ${host}`, 'success')
      await Promise.all([loadOverrides(), refresh()])
    } catch (e: any) {
      notify(e?.message || '移除锁定失败', 'error')
    } finally {
      setDelBusy(null)
    }
  }

  const saveScript = async () => {
    if (saving) return
    setSaving(true)
    try {
      const res = await api<{ saved: boolean; compileError: string }>('/api/script', { method: 'PUT', body: { source } })
      setCompileError(res.compileError || '')
      setSavedSource(source)
      if (res.compileError) {
        notify('脚本已保存，但存在语法错误（运行时将自动降级为 AUTO）', 'error')
      } else {
        notify('脚本已保存并立即生效', 'success')
      }
    } catch (e: any) {
      notify(e?.message || '保存脚本失败', 'error')
    } finally {
      setSaving(false)
    }
  }

  const runTest = async () => {
    if (testing) return
    if (!testHost.trim()) {
      notify('请输入试运行的域名', 'error')
      return
    }
    setTesting(true)
    setTestResult(null)
    try {
      const res = await api<ScriptResult>('/api/script/test', {
        method: 'POST',
        body: {
          source,
          host: testHost.trim(),
          port: parseInt(testPort, 10) || 443,
          protocol: testProtocol,
          ip: testIP.trim(),
        },
      })
      setTestResult(res)
    } catch (e: any) {
      notify(e?.message || '试运行失败', 'error')
    } finally {
      setTesting(false)
    }
  }

  const decisionCounts = useMemo(() => {
    const c: Record<string, number> = { DIRECT: 0, PROXY: 0, REJECT: 0 }
    for (const e of learning) if (c[e.decision] !== undefined) c[e.decision]++
    return c
  }, [learning])

  return (
    <div className="space-y-6">
      <div className="grid gap-6 xl:grid-cols-3">
        {/* Learning stream */}
        <Card
          className="min-w-0 xl:col-span-2"
          eyebrow="Learning Stream"
          title="实时学习流"
          subtitle="Smart Router 对未命中规则的流量所做的每一次判定。点击右侧按钮可将域名永久锁定为直连或代理，并立即清理旧连接。"
          right={
            <div className="hidden flex-wrap justify-end gap-1.5 sm:flex">
              <Badge tone="green">直连 {decisionCounts.DIRECT}</Badge>
              <Badge tone="sky">代理 {decisionCounts.PROXY}</Badge>
              <Badge tone="rose">阻断 {decisionCounts.REJECT}</Badge>
            </div>
          }
        >
          {learning.length === 0 ? (
            <EmptyState
              icon="sparkles"
              title="还没有学习记录"
              hint="在智能模式下，未命中国内 / 海外规则且不在永久锁定表中的域名会进入 Smart Router，并实时显示在这里。"
            />
          ) : (
            <>
            {/* Mobile: card list so the lock actions are always visible */}
            <div className="space-y-2.5 md:hidden">
              {learning.map((e) => (
                <div key={`${e.id}-${e.time}`} className="rounded-xl border border-white/[0.06] bg-ink-950/40 p-3.5">
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="truncate font-mono text-xs font-medium text-slate-100" title={e.host}>
                        {e.host}
                        {e.port ? `:${e.port}` : ''}
                      </div>
                      <div className="mt-0.5 font-mono text-[10px] text-slate-600">
                        {formatClock(e.time)} · {e.elapsedMs.toFixed(0)} ms
                        {e.cacheTtlSec > 0 ? ` · 缓存 ${formatTTL(e.cacheTtlSec)}` : ''}
                      </div>
                    </div>
                    <Badge tone={DECISION_TONE[e.decision] || 'slate'}>{DECISION_LABEL[e.decision] || e.decision}</Badge>
                  </div>
                  <div className="mt-2 flex flex-wrap items-center gap-1.5">
                    <Badge tone="violet">{SOURCE_LABEL[e.source] || e.source}</Badge>
                    {e.group ? <Badge tone="sky">{e.group}</Badge> : null}
                  </div>
                  <div className="mt-1.5 text-[11px] leading-relaxed text-slate-500" title={e.reason}>
                    {friendlyReason(e)}
                  </div>
                  <div className="mt-3 flex gap-2">
                    <button
                      className="inline-flex flex-1 items-center justify-center gap-1 rounded-lg border border-emerald-400/20 bg-emerald-400/[0.07] px-2 py-1.5 text-[11px] font-medium text-emerald-200 disabled:opacity-50"
                      disabled={!!lockBusy}
                      onClick={() => lock(e.host, 'DIRECT')}
                    >
                      {lockBusy === `${e.host}:DIRECT` ? <Spinner className="h-3 w-3" /> : <Icon name="lock" className="h-3 w-3" />}
                      锁定直连
                    </button>
                    <button
                      className="inline-flex flex-1 items-center justify-center gap-1 rounded-lg border border-sky-400/20 bg-sky-400/[0.07] px-2 py-1.5 text-[11px] font-medium text-sky-200 disabled:opacity-50"
                      disabled={!!lockBusy}
                      onClick={() => lock(e.host, 'PROXY')}
                    >
                      {lockBusy === `${e.host}:PROXY` ? <Spinner className="h-3 w-3" /> : <Icon name="lock" className="h-3 w-3" />}
                      锁定代理
                    </button>
                  </div>
                </div>
              ))}
            </div>
            <div className="hidden max-h-[520px] overflow-auto rounded-xl border border-white/[0.06] bg-ink-950/35 md:block">
              <table className="w-full min-w-[620px] table-fixed">
                <colgroup>
                  <col className="w-[21%]" />
                  <col className="w-[11%]" />
                  <col />
                  <col className="w-[14%]" />
                  <col className="w-[20%]" />
                </colgroup>
                <thead className="sticky top-0 z-10 bg-ink-900/95 backdrop-blur">
                  <tr className="border-b border-white/[0.06]">
                    <th className="th">域名</th>
                    <th className="th">判定</th>
                    <th className="th">来源与原因</th>
                    <th className="th">耗时 · 缓存</th>
                    <th className="th text-right">一键锁定</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.035]">
                  {learning.map((e) => (
                    <tr key={`${e.id}-${e.time}`} className="transition hover:bg-white/[0.025]">
                      <td className="td py-3">
                        <div className="truncate font-mono text-xs font-medium text-slate-100" title={e.host}>
                          {e.host}
                        </div>
                        <div className="mt-0.5 whitespace-nowrap font-mono text-[10px] text-slate-600">
                          {formatClock(e.time)}
                          {e.port ? ` · :${e.port}` : ''}
                        </div>
                      </td>
                      <td className="td">
                        <Badge tone={DECISION_TONE[e.decision] || 'slate'}>{DECISION_LABEL[e.decision] || e.decision}</Badge>
                      </td>
                      <td className="td">
                        <div className="flex flex-wrap items-center gap-1">
                          <Badge tone="violet">{SOURCE_LABEL[e.source] || e.source}</Badge>
                          {e.group ? <Badge tone="sky">{e.group}</Badge> : null}
                        </div>
                        <div className="mt-1 truncate text-[11px] text-slate-500" title={e.reason}>
                          {friendlyReason(e)}
                        </div>
                      </td>
                      <td className="td">
                        <div className="whitespace-nowrap font-mono text-xs text-slate-300">{e.elapsedMs.toFixed(0)} ms</div>
                        {e.cacheTtlSec > 0 ? (
                          <div className="mt-1 text-[10px] text-slate-500">缓存 {formatTTL(e.cacheTtlSec)}</div>
                        ) : (
                          <div className="mt-1 text-[10px] text-slate-600">不缓存</div>
                        )}
                      </td>
                      <td className="td">
                        <div className="flex justify-end gap-1 whitespace-nowrap">
                          <button
                            className="inline-flex items-center gap-1 rounded-lg border border-emerald-400/20 bg-emerald-400/[0.07] px-2 py-1 text-[11px] font-medium text-emerald-200 transition hover:border-emerald-400/40 hover:bg-emerald-400/[0.14] disabled:opacity-50"
                            disabled={!!lockBusy}
                            title="永久锁定为直连，并清理该域名的旧连接"
                            onClick={() => lock(e.host, 'DIRECT')}
                          >
                            {lockBusy === `${e.host}:DIRECT` ? <Spinner className="h-3 w-3" /> : <Icon name="lock" className="h-3 w-3" />}
                            直连
                          </button>
                          <button
                            className="inline-flex items-center gap-1 rounded-lg border border-sky-400/20 bg-sky-400/[0.07] px-2 py-1 text-[11px] font-medium text-sky-200 transition hover:border-sky-400/40 hover:bg-sky-400/[0.14] disabled:opacity-50"
                            disabled={!!lockBusy}
                            title="永久锁定为代理，并清理该域名的旧连接"
                            onClick={() => lock(e.host, 'PROXY')}
                          >
                            {lockBusy === `${e.host}:PROXY` ? <Spinner className="h-3 w-3" /> : <Icon name="lock" className="h-3 w-3" />}
                            代理
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            </>
          )}
        </Card>

        {/* Permanent overrides */}
        <Card
          className="min-w-0"
          eyebrow="Overrides"
          title={
            <span className="flex items-center gap-2">
              永久锁定表
              <span className="rounded-md bg-white/[0.06] px-1.5 py-0.5 font-mono text-[11px] text-slate-400">{overrides.length}</span>
            </span>
          }
          subtitle="第二层规则，优先级高于三档模式、脚本、缓存与竞速。"
        >
          <div className="space-y-2">
            <input
              className="input"
              placeholder="域名 / IP / CIDR（以 = 开头为精确匹配）"
              value={ovHost}
              onChange={(e) => setOvHost(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') addOverride()
              }}
            />
            <div className="flex gap-2">
              <select className="input min-w-0 flex-1 px-2" value={ovTarget} onChange={(e) => setOvTarget(e.target.value)}>
                {TARGET_OPTIONS.map((t) => (
                  <option key={t} value={t}>
                    {t}
                  </option>
                ))}
              </select>
              <button className="btn-primary shrink-0 px-4" disabled={ovBusy} onClick={addOverride} title="添加永久锁定">
                {ovBusy ? <Spinner className="h-4 w-4" /> : <Icon name="plus" className="h-4 w-4" />}
                添加
              </button>
            </div>
            <p className="text-[11px] leading-relaxed text-slate-500">
              域名默认按后缀匹配（同时覆盖子域名）；以 <span className="font-mono text-slate-400">=</span> 开头表示精确匹配。
            </p>
          </div>

          <div className="mt-4 space-y-2">
            {overrides.length === 0 ? (
              <div className="rounded-xl border border-dashed border-white/10 px-4 py-6 text-center text-xs leading-relaxed text-slate-500">
                暂无永久锁定
                <br />
                在上方手动添加，或在左侧学习流中一键锁定域名
              </div>
            ) : (
              overrides.map((o) => (
                <div key={o.host} className="flex items-center justify-between gap-2 rounded-xl border border-white/[0.06] bg-white/[0.02] px-3 py-2.5 transition hover:border-white/[0.12]">
                  <div className="min-w-0">
                    <div className="truncate font-mono text-xs text-slate-100" title={o.host}>
                      {o.host}
                    </div>
                    <div className="mt-1 flex flex-wrap gap-1">
                      <Badge tone={o.target.includes('DIRECT') ? 'green' : o.target.includes('REJECT') ? 'rose' : 'sky'}>{o.target}</Badge>
                      <Badge tone="slate">{o.type === 'domain' ? '精确' : '后缀'}</Badge>
                    </div>
                  </div>
                  <button
                    className="btn-ghost btn-sm px-2 text-slate-400 hover:text-rose-300"
                    disabled={delBusy === o.host}
                    onClick={() => removeOverride(o.host)}
                    title="移除锁定"
                  >
                    {delBusy === o.host ? <Spinner className="h-3 w-3" /> : <Icon name="trash" className="h-3.5 w-3.5" />}
                  </button>
                </div>
              ))
            )}
          </div>

          <div className="mt-4 rounded-xl border border-white/[0.05] bg-ink-950/45 p-3.5">
            <div className="eyebrow mb-2">决策管线</div>
            <ol className="space-y-1.5 text-[11px] leading-relaxed text-slate-400">
              <li className="flex gap-2"><span className="text-sky-300/80">①</span> 永久锁定表</li>
              <li className="flex gap-2"><span className="text-sky-300/80">②</span> JS 脚本 onRoute(ctx)，50ms 硬熔断</li>
              <li className="flex gap-2"><span className="text-sky-300/80">③</span> 分级学习缓存</li>
              <li className="flex gap-2"><span className="text-sky-300/80">④</span> DNS 防污染快判 + 错峰竞速</li>
            </ol>
            <div className="mt-3 grid grid-cols-3 gap-1.5 text-center text-[10px]">
              <div className="rounded-lg border border-emerald-400/10 bg-emerald-400/[0.06] px-1 py-1.5 text-emerald-200/85">直连胜出 24h</div>
              <div className="rounded-lg border border-rose-400/10 bg-rose-400/[0.06] px-1 py-1.5 text-rose-200/85">明确阻断 7d</div>
              <div className="rounded-lg border border-amber-400/10 bg-amber-400/[0.06] px-1 py-1.5 text-amber-200/85">仅超时 30m</div>
            </div>
          </div>
        </Card>
      </div>

      {/* JS Script editor */}
      <Card
        eyebrow="Script Hook"
        title="JS 路由钩子 · onRoute(ctx)"
        subtitle="基于 goja 的纯 Go 沙箱，不暴露文件、网络与环境变量。每次调用独立计时，超过 50ms 立即中断并自动降级为 AUTO。"
        right={
          <div className="flex flex-wrap justify-end gap-1.5">
            {dirty && <Badge tone="amber">未保存</Badge>}
            {compileError ? <Badge tone="rose">语法错误</Badge> : <Badge tone="green">已编译</Badge>}
          </div>
        }
      >
        {scriptLoading ? (
          <div className="flex justify-center py-10">
            <Spinner className="h-5 w-5 text-sky-400" />
          </div>
        ) : (
          <div className="grid gap-5 lg:grid-cols-5">
            <div className="min-w-0 lg:col-span-3">
              <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
                <div className="text-[11px] text-slate-500">
                  合法返回值：<span className="font-mono text-slate-300">"DIRECT"</span> ·{' '}
                  <span className="font-mono text-slate-300">"PROXY"</span> ·{' '}
                  <span className="font-mono text-slate-300">"PROXY:US"</span> ·{' '}
                  <span className="font-mono text-slate-300">"REJECT"</span> ·{' '}
                  <span className="font-mono text-slate-300">"AUTO"</span>
                </div>
                <div className="flex items-center gap-2">
                  <button className="btn-ghost btn-sm" onClick={() => setSource(template)} title="恢复默认注释模板">
                    <Icon name="refresh" className="h-3.5 w-3.5" /> 恢复模板
                  </button>
                  <button className="btn-primary btn-sm" disabled={saving || !dirty} onClick={saveScript}>
                    {saving ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="save" className="h-3.5 w-3.5" />}
                    保存脚本
                  </button>
                </div>
              </div>
              <textarea
                spellCheck={false}
                value={source}
                onChange={(e) => setSource(e.target.value)}
                className="input h-[350px] resize-y rounded-xl border-white/[0.08] bg-[#05080f]/80 p-4 font-mono text-[12.5px] leading-6 shadow-inner focus:border-sky-400/60"
              />
              {compileError && (
                <div className="mt-2.5 rounded-xl border border-rose-500/25 bg-rose-500/[0.07] px-3.5 py-2.5 font-mono text-[11px] leading-relaxed text-rose-200/90">
                  {compileError}
                </div>
              )}
              <div className="mt-3 grid grid-cols-2 gap-2 text-[11px] text-slate-500 sm:grid-cols-4">
                <div className="rounded-lg border border-white/[0.05] bg-white/[0.02] px-2.5 py-2">
                  <span className="font-mono text-slate-300">ctx.host</span>
                  <div className="mt-0.5 text-[10px] text-slate-500">目标域名 / IP</div>
                </div>
                <div className="rounded-lg border border-white/[0.05] bg-white/[0.02] px-2.5 py-2">
                  <span className="font-mono text-slate-300">ctx.port</span>
                  <div className="mt-0.5 text-[10px] text-slate-500">目标端口</div>
                </div>
                <div className="rounded-lg border border-white/[0.05] bg-white/[0.02] px-2.5 py-2">
                  <span className="font-mono text-slate-300">ctx.protocol</span>
                  <div className="mt-0.5 text-[10px] text-slate-500">tcp / udp</div>
                </div>
                <div className="rounded-lg border border-white/[0.05] bg-white/[0.02] px-2.5 py-2">
                  <span className="font-mono text-slate-300">ctx.geoip</span>
                  <div className="mt-0.5 text-[10px] text-slate-500">国家 / 地区代码</div>
                </div>
                <div className="rounded-lg border border-white/[0.05] bg-white/[0.02] px-2.5 py-2">
                  <span className="font-mono text-slate-300">ctx.process</span>
                  <div className="mt-0.5 text-[10px] text-slate-500">来源进程（若可用）</div>
                </div>
                <div className="rounded-lg border border-white/[0.05] bg-white/[0.02] px-2.5 py-2">
                  <span className="font-mono text-slate-300">ctx.ip</span>
                  <div className="mt-0.5 text-[10px] text-slate-500">解析后的 IP</div>
                </div>
                <div className="rounded-lg border border-white/[0.05] bg-white/[0.02] px-2.5 py-2 sm:col-span-2">
                  <span className="font-mono text-slate-300">utils.matchDomain / isPrivateIP</span>
                  <div className="mt-0.5 text-[10px] text-slate-500">只读辅助函数</div>
                </div>
              </div>
            </div>

            <div className="lg:col-span-2">
              <div className="rounded-2xl border border-white/[0.06] bg-ink-950/50 p-4 md:p-5">
                <div className="flex items-center gap-2">
                  <span className="flex h-7 w-7 items-center justify-center rounded-lg bg-sky-400/10 text-sky-300">
                    <Icon name="play" className="h-3.5 w-3.5" />
                  </span>
                  <div>
                    <div className="text-sm font-semibold text-slate-100">试运行</div>
                  </div>
                </div>
                <p className="mt-2 text-[11px] leading-relaxed text-slate-500">
                  使用当前编辑器中的脚本立即执行一次判定，不会保存，也不会影响正在运行的连接。
                </p>
                <div className="mt-4 space-y-3">
                  <div>
                    <label className="label">目标域名 / IP</label>
                    <input className="input font-mono text-xs" value={testHost} onChange={(e) => setTestHost(e.target.value)} placeholder="www.amazon.com" />
                  </div>
                  <div className="grid grid-cols-3 gap-2">
                    <div>
                      <label className="label">端口</label>
                      <input className="input font-mono text-xs" value={testPort} onChange={(e) => setTestPort(e.target.value)} />
                    </div>
                    <div>
                      <label className="label">协议</label>
                      <select className="input px-2" value={testProtocol} onChange={(e) => setTestProtocol(e.target.value)}>
                        <option value="tcp">tcp</option>
                        <option value="udp">udp</option>
                      </select>
                    </div>
                    <div>
                      <label className="label">解析 IP</label>
                      <input className="input font-mono text-xs" value={testIP} onChange={(e) => setTestIP(e.target.value)} placeholder="可选" />
                    </div>
                  </div>
                  <button className="btn-primary w-full" disabled={testing} onClick={runTest}>
                    {testing ? <Spinner className="h-4 w-4" /> : <Icon name="play" className="h-4 w-4" />}
                    立即试运行
                  </button>
                </div>

                {testResult && (
                  <div className="mt-4 space-y-2.5 rounded-xl border border-white/[0.07] bg-white/[0.025] p-3.5">
                    <div className="flex items-center justify-between">
                      <span className="text-xs text-slate-500">返回结果</span>
                      <Badge tone={DECISION_TONE[testResult.decision.split(':')[0]] || 'amber'}>{decisionLabel(testResult.decision)}</Badge>
                    </div>
                    <div className="flex items-center justify-between text-xs">
                      <span className="text-slate-500">耗时</span>
                      <span className={`font-mono ${testResult.elapsedMs > 50 ? 'text-amber-300' : 'text-slate-300'}`}>
                        {testResult.elapsedMs.toFixed(2)} ms
                      </span>
                    </div>
                    {testResult.raw && testResult.raw !== testResult.decision && (
                      <div className="text-[11px] text-slate-500">
                        原始返回：<span className="font-mono">{testResult.raw}</span>
                      </div>
                    )}
                    {testResult.degraded && (
                      <div
                        className={`rounded-lg px-2.5 py-2 text-[11px] leading-relaxed ${
                          testResult.timedOut ? 'bg-amber-500/10 text-amber-200' : 'bg-rose-500/10 text-rose-200'
                        }`}
                      >
                        {testResult.timedOut ? '超过 50ms 硬熔断，已自动降级为 AUTO' : '执行异常，已自动降级为 AUTO'}
                        {testResult.error ? <div className="mt-1 break-all font-mono text-[10px] opacity-80">{testResult.error}</div> : null}
                      </div>
                    )}
                  </div>
                )}
              </div>
            </div>
          </div>
        )}
      </Card>
    </div>
  )
}
