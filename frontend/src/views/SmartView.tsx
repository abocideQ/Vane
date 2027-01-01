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

const DECISION_TONE: Record<string, string> = {
  DIRECT: 'green',
  PROXY: 'sky',
  REJECT: 'rose',
  FAILED: 'amber',
}

const SOURCE_LABEL: Record<string, string> = {
  override: '永久锁定',
  script: 'JS 脚本',
  cache: '缓存命中',
  'dns-pollution': 'DNS 防污染',
  race: '错峰竞速',
  udp: 'UDP 快判',
}

const TARGET_OPTIONS = ['DIRECT', 'PROXY', 'PROXY:US', 'PROXY:JP', 'PROXY:HK', 'PROXY:SG', 'PROXY:TW', 'PROXY:UK', 'REJECT']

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
      notify(`已永久锁定 ${host} → ${target}，旧连接已踢断`, 'success')
      await Promise.all([loadOverrides(), refresh()])
    } catch (e: any) {
      notify(e?.message || '锁定失败', 'error')
    } finally {
      setLockBusy(null)
    }
  }

  const addOverride = async () => {
    const host = ovHost.trim()
    if (!host) {
      notify('请输入要锁定的域名或 IP', 'error')
      return
    }
    if (ovBusy) return
    setOvBusy(true)
    try {
      await api('/api/overrides', { method: 'POST', body: { host, target: ovTarget } })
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
          className="xl:col-span-2"
          title="实时学习流"
          subtitle="Smart Router 对未命中规则的兜底流量判定：域名、结果、耗时与原因；可一键锁定为永久直连 / 代理并踢断旧连接"
          right={
            <div className="flex gap-1.5">
              <Badge tone="green">直连 {decisionCounts.DIRECT}</Badge>
              <Badge tone="sky">代理 {decisionCounts.PROXY}</Badge>
              <Badge tone="rose">阻断 {decisionCounts.REJECT}</Badge>
            </div>
          }
          pad={false}
        >
          {learning.length === 0 ? (
            <div className="px-5 pb-5">
              <EmptyState icon="sparkles" title="还没有学习记录" hint="智能模式下，未命中国内/海外规则且不在永久锁定表中的域名会进入 Smart Router，并实时显示在这里" />
            </div>
          ) : (
            <div className="max-h-[520px] overflow-auto">
              <table className="w-full min-w-[820px]">
                <thead className="sticky top-0 z-10 bg-ink-900/95 backdrop-blur">
                  <tr className="border-b border-white/[0.06]">
                    <th className="th">时间</th>
                    <th className="th">域名</th>
                    <th className="th">判定</th>
                    <th className="th">原因 / 来源</th>
                    <th className="th">耗时</th>
                    <th className="th">缓存</th>
                    <th className="th text-right">一键锁定</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  {learning.map((e) => (
                    <tr key={`${e.id}-${e.time}`} className="hover:bg-white/[0.02]">
                      <td className="td whitespace-nowrap font-mono text-[11px] text-slate-500">{formatClock(e.time)}</td>
                      <td className="td">
                        <div className="font-mono text-xs text-slate-200">{e.host}</div>
                        {e.port ? <div className="text-[10px] text-slate-600">:{e.port}</div> : null}
                      </td>
                      <td className="td">
                        <Badge tone={DECISION_TONE[e.decision] || 'slate'}>{e.decision}</Badge>
                      </td>
                      <td className="td max-w-[260px]">
                        <div className="flex items-center gap-1.5">
                          <Badge tone="violet">{SOURCE_LABEL[e.source] || e.source}</Badge>
                          {e.group ? <Badge tone="sky">{e.group}</Badge> : null}
                        </div>
                        <div className="mt-1 truncate text-[11px] text-slate-500" title={e.reason}>
                          {e.reason}
                        </div>
                      </td>
                      <td className="td whitespace-nowrap font-mono text-xs text-slate-300">{e.elapsedMs.toFixed(0)} ms</td>
                      <td className="td">
                        {e.cacheTtlSec > 0 ? <Badge tone="slate">{formatTTL(e.cacheTtlSec)}</Badge> : <span className="text-xs text-slate-600">—</span>}
                      </td>
                      <td className="td">
                        <div className="flex justify-end gap-1.5">
                          <button
                            className="btn-ghost btn-sm text-emerald-300"
                            disabled={!!lockBusy}
                            onClick={() => lock(e.host, 'DIRECT')}
                          >
                            {lockBusy === `${e.host}:DIRECT` ? <Spinner className="h-3 w-3" /> : <Icon name="lock" className="h-3 w-3" />}
                            直连
                          </button>
                          <button
                            className="btn-ghost btn-sm text-sky-300"
                            disabled={!!lockBusy}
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
          )}
        </Card>

        {/* Permanent overrides */}
        <Card
          title={`永久锁定表（${overrides.length}）`}
          subtitle="第 2 层规则，优先级高于三档模式、脚本、缓存与竞速"
        >
          <div className="space-y-2">
            <div className="flex gap-2">
              <input
                className="input flex-1"
                placeholder="amazon.com / 1.2.3.4 / 10.0.0.0/8"
                value={ovHost}
                onChange={(e) => setOvHost(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') addOverride()
                }}
              />
              <select className="input w-28 shrink-0 px-2" value={ovTarget} onChange={(e) => setOvTarget(e.target.value)}>
                {TARGET_OPTIONS.map((t) => (
                  <option key={t} value={t}>
                    {t}
                  </option>
                ))}
              </select>
              <button className="btn-primary shrink-0 px-3" disabled={ovBusy} onClick={addOverride} title="添加永久锁定">
                {ovBusy ? <Spinner className="h-4 w-4" /> : <Icon name="plus" className="h-4 w-4" />}
              </button>
            </div>
          </div>
          <div className="mt-4 space-y-2">
            {overrides.length === 0 ? (
              <EmptyState icon="lock" title="暂无永久锁定" hint="在上方手动添加，或在左侧学习流中一键锁定域名" />
            ) : (
              overrides.map((o) => (
                <div key={o.host} className="flex items-center justify-between gap-2 rounded-xl border border-white/[0.06] bg-white/[0.02] px-3 py-2">
                  <div className="min-w-0">
                    <div className="truncate font-mono text-xs text-slate-200">{o.host}</div>
                    <div className="mt-0.5 flex gap-1">
                      <Badge tone={o.target.includes('DIRECT') ? 'green' : o.target.includes('REJECT') ? 'rose' : 'sky'}>{o.target}</Badge>
                      {o.type === 'domain' ? <Badge tone="slate">精确</Badge> : <Badge tone="slate">后缀</Badge>}
                    </div>
                  </div>
                  <button className="btn-ghost btn-sm text-rose-300" disabled={delBusy === o.host} onClick={() => removeOverride(o.host)}>
                    {delBusy === o.host ? <Spinner className="h-3 w-3" /> : <Icon name="trash" className="h-3.5 w-3.5" />}
                  </button>
                </div>
              ))
            )}
          </div>
          <div className="mt-4 rounded-xl border border-white/[0.05] bg-ink-950/40 p-3 text-[11px] leading-relaxed text-slate-500">
            <div className="mb-1 font-medium text-slate-400">决策管线顺序</div>
            1. 永久锁定表 → 2. JS 脚本 onRoute(ctx)（50ms 熔断）→ 3. 分级学习缓存 → 4. DNS 防污染快判 + 300ms 错峰竞速
            <div className="mt-2 grid grid-cols-3 gap-1 text-center">
              <div className="rounded-lg bg-emerald-500/[0.08] px-1 py-1 text-emerald-300/80">直连胜出 24h</div>
              <div className="rounded-lg bg-rose-500/[0.08] px-1 py-1 text-rose-300/80">明确阻断 7d</div>
              <div className="rounded-lg bg-amber-500/[0.08] px-1 py-1 text-amber-300/80">仅超时 30m</div>
            </div>
          </div>
        </Card>
      </div>

      {/* JS Script editor */}
      <Card
        title="JS 脚本钩子 · onRoute(ctx)"
        subtitle="goja 纯 Go 沙箱：无文件系统、无网络、无环境变量、无命令执行；每次调用独立计时器，超过 50ms 触发 vm.Interrupt 硬熔断并自动降级为 AUTO"
        right={
          <div className="flex gap-2">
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
            <div className="lg:col-span-3">
              <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                <div className="text-xs text-slate-500">
                  合法返回值：<span className="font-mono text-slate-300">"DIRECT" | "PROXY" | "PROXY:&lt;分组&gt;" | "REJECT" | "AUTO"</span>
                </div>
                <div className="flex gap-2">
                  <button className="btn-ghost btn-sm" onClick={() => setSource(template)} title="恢复默认注释模板">
                    恢复模板
                  </button>
                  <button className="btn-primary btn-sm" disabled={saving} onClick={saveScript}>
                    {saving ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="save" className="h-3.5 w-3.5" />}
                    保存脚本
                  </button>
                </div>
              </div>
              <textarea
                spellCheck={false}
                value={source}
                onChange={(e) => setSource(e.target.value)}
                className="input h-[340px] resize-y font-mono text-xs leading-relaxed"
              />
              {compileError && (
                <div className="mt-2 rounded-xl border border-rose-500/25 bg-rose-500/[0.07] px-3 py-2 font-mono text-[11px] leading-relaxed text-rose-300">
                  {compileError}
                </div>
              )}
              <div className="mt-3 grid grid-cols-2 gap-2 text-[11px] text-slate-500 sm:grid-cols-4">
                <div className="rounded-lg bg-white/[0.03] px-2 py-1.5"><span className="text-slate-300">ctx.host</span> 目标域名/IP</div>
                <div className="rounded-lg bg-white/[0.03] px-2 py-1.5"><span className="text-slate-300">ctx.port</span> 端口</div>
                <div className="rounded-lg bg-white/[0.03] px-2 py-1.5"><span className="text-slate-300">ctx.protocol</span> tcp/udp</div>
                <div className="rounded-lg bg-white/[0.03] px-2 py-1.5"><span className="text-slate-300">ctx.geoip</span> 国家代码</div>
                <div className="rounded-lg bg-white/[0.03] px-2 py-1.5"><span className="text-slate-300">ctx.process</span> 来源进程</div>
                <div className="rounded-lg bg-white/[0.03] px-2 py-1.5"><span className="text-slate-300">ctx.ip</span> 解析后 IP</div>
                <div className="rounded-lg bg-white/[0.03] px-2 py-1.5 sm:col-span-2"><span className="text-slate-300">utils.matchDomain / isPrivateIP</span> 只读工具</div>
              </div>
            </div>

            <div className="lg:col-span-2">
              <div className="rounded-2xl border border-white/[0.06] bg-ink-950/50 p-4">
                <div className="text-sm font-semibold text-slate-100">试运行</div>
                <p className="mt-1 text-[11px] leading-relaxed text-slate-500">使用当前编辑器中的脚本立即执行一次，不会保存，也不会影响正在运行的连接。</p>
                <div className="mt-3 space-y-3">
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
                      <label className="label">ctx.ip（可选）</label>
                      <input className="input font-mono text-xs" value={testIP} onChange={(e) => setTestIP(e.target.value)} placeholder="1.2.3.4" />
                    </div>
                  </div>
                  <button className="btn-primary w-full" disabled={testing} onClick={runTest}>
                    {testing ? <Spinner className="h-4 w-4" /> : <Icon name="play" className="h-4 w-4" />}
                    立即试运行
                  </button>
                </div>

                {testResult && (
                  <div className="mt-4 space-y-2 rounded-xl border border-white/[0.07] bg-white/[0.02] p-3">
                    <div className="flex items-center justify-between">
                      <span className="text-xs text-slate-500">返回结果</span>
                      <Badge tone={testResult.decision === 'DIRECT' ? 'green' : testResult.decision === 'PROXY' || testResult.decision.startsWith('PROXY:') ? 'sky' : testResult.decision === 'REJECT' ? 'rose' : 'amber'}>
                        {testResult.decision}
                      </Badge>
                    </div>
                    <div className="flex items-center justify-between text-xs">
                      <span className="text-slate-500">耗时</span>
                      <span className={`font-mono ${testResult.elapsedMs > 50 ? 'text-amber-300' : 'text-slate-300'}`}>{testResult.elapsedMs.toFixed(2)} ms</span>
                    </div>
                    {testResult.raw && testResult.raw !== testResult.decision && (
                      <div className="text-[11px] text-slate-500">原始返回：<span className="font-mono">{testResult.raw}</span></div>
                    )}
                    {testResult.degraded && (
                      <div className={`rounded-lg px-2.5 py-2 text-[11px] leading-relaxed ${testResult.timedOut ? 'bg-amber-500/10 text-amber-200' : 'bg-rose-500/10 text-rose-200'}`}>
                        {testResult.timedOut ? '⏱ 超过 50ms 硬熔断，已自动降级为 AUTO' : '⚠ 已自动降级为 AUTO'}
                        {testResult.error ? <div className="mt-1 font-mono text-[10px] opacity-80">{testResult.error}</div> : null}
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
