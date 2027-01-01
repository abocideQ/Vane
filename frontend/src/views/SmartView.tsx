import React, { useEffect, useMemo, useState } from 'react'
import { api, formatClock, LearningEntry, Override, ScriptResult, Status } from '../api'
import { Icon, Modal, Segmented, Spinner } from '../components/ui'
import type { Notify } from '../App'

type SplitTab = 'stream' | 'rules' | 'script'

const DECISION_TEXT: Record<string, string> = {
  DIRECT: '直连',
  PROXY: '代理',
  REJECT: '阻断',
  FAILED: '失败',
  AUTO: '自动',
}

const DECISION_COLOR: Record<string, string> = {
  DIRECT: 'text-g-green',
  PROXY: 'text-g-accent',
  REJECT: 'text-g-red',
  FAILED: 'text-g-amber',
  AUTO: 'text-g-muted',
}

const BASE_TARGETS: { value: string; label: string }[] = [
  { value: 'DIRECT', label: '直连' },
  { value: 'PROXY', label: '代理' },
  { value: 'REJECT', label: '阻断' },
]

const REGION_LABELS: Record<string, string> = {
  US: '美国',
  JP: '日本',
  HK: '香港',
  SG: '新加坡',
  TW: '台湾',
  UK: '英国',
  KR: '韩国',
  DE: '德国',
  FR: '法国',
  CA: '加拿大',
  AU: '澳大利亚',
  IN: '印度',
  RU: '俄罗斯',
}

const SCRIPT_DRAFT_KEY = 'vane.script.draft'
let memoryScriptDraft = ''

function readScriptDraft(): string {
  try {
    return localStorage.getItem(SCRIPT_DRAFT_KEY) ?? memoryScriptDraft
  } catch {
    return memoryScriptDraft
  }
}

function writeScriptDraft(value: string) {
  memoryScriptDraft = value
  try {
    if (value) localStorage.setItem(SCRIPT_DRAFT_KEY, value)
    else localStorage.removeItem(SCRIPT_DRAFT_KEY)
  } catch {
    /* ignore storage errors */
  }
}

function decisionLabel(d: string): string {
  if (d.startsWith('PROXY:')) return `代理 · ${REGION_LABELS[d.slice(6).toUpperCase()] || d.slice(6)}`
  return DECISION_TEXT[d] || d
}

function targetLabel(t: string): string {
  const found = BASE_TARGETS.find((x) => x.value.toUpperCase() === t.toUpperCase())
  if (found) return found.label
  if (t.toUpperCase().startsWith('PROXY:')) {
    const code = t.slice(6).toUpperCase()
    return `代理 · ${REGION_LABELS[code] || code}`
  }
  return t
}

function friendlyReason(e: LearningEntry): string {
  const r = e.reason || ''
  if (r.startsWith('override:')) {
    const target = e.decision === 'DIRECT' ? '直连' : e.decision === 'REJECT' ? '阻断' : '代理'
    return `已按指定规则${target}`
  }
  if (r.startsWith('script-degraded:')) return '脚本异常，已交给自动选择'
  if (r.startsWith('script:')) return '脚本指定了这条规则'
  if (r.startsWith('cache:')) {
    const inner = r.slice(6)
    if (inner.includes('direct')) return '沿用之前的学习结果：直连'
    if (inner.includes('dns-pollution')) return '沿用之前的学习结果：代理'
    return '沿用之前的学习结果：代理'
  }
  if (r.startsWith('dns-pollution')) return 'DNS 被污染，已走代理'
  if (r.startsWith('direct-blocked')) return '直连被阻断，已切到代理'
  if (r.startsWith('direct-failed') || r.startsWith('stagger-timeout')) return '直连超时，已切到代理'
  if (r === 'direct-ok' || r === 'direct-tcp-ok') return '直连可用'
  return r || '自动选择'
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
  const [tab, setTab] = useState<SplitTab>('stream')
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
  const [scriptLoaded, setScriptLoaded] = useState(false)
  const [saving, setSaving] = useState(false)
  const [compileError, setCompileError] = useState('')
  const [refOpen, setRefOpen] = useState(false)
  const [testHost, setTestHost] = useState('www.amazon.com')
  const [testPort, setTestPort] = useState('443')
  const [testProtocol, setTestProtocol] = useState('tcp')
  const [testIP, setTestIP] = useState('')
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<ScriptResult | null>(null)

  const targetOptions = useMemo(() => {
    const opts = [...BASE_TARGETS]
    const regions = status.regionGroups ?? []
    for (const raw of regions) {
      const code = raw.toUpperCase()
      const value = `PROXY:${code}`
      if (!opts.some((x) => x.value === value)) {
        opts.push({ value, label: `代理 · ${REGION_LABELS[code] || code}` })
      }
    }
    return opts
  }, [status.regionGroups])

  useEffect(() => {
    if (ovTarget.startsWith('PROXY:') && !targetOptions.some((x) => x.value === ovTarget)) {
      setOvTarget('DIRECT')
    }
  }, [targetOptions, ovTarget])

  const loadOverrides = async () => {
    try {
      const list = await api<Override[]>('/api/overrides')
      setOverrides(Array.isArray(list) ? list : [])
    } catch (e: any) {
      notify(e?.message || '加载失败', 'error')
    }
  }

  useEffect(() => {
    loadOverrides()
    api<LearningEntry[]>('/api/learning?limit=120')
      .then((list) => setLearning(Array.isArray(list) ? list : []))
      .catch(() => {})
    api<{ source: string; compileError?: string; defaultTemplate?: string }>('/api/script')
      .then((res) => {
        const saved = res.source || ''
        setSavedSource(saved)
        setCompileError(res.compileError || '')
        setTemplate(res.defaultTemplate || '')
        const draft = readScriptDraft()
        if (draft && draft !== saved) setSource(draft)
        else {
          setSource(saved)
          if (draft) writeScriptDraft('')
        }
        setScriptLoaded(true)
      })
      .catch((e: any) => notify(e?.message || '加载脚本失败', 'error'))
      .finally(() => setScriptLoading(false))
  }, [])

  const dirty = source !== savedSource

  useEffect(() => {
    if (!scriptLoaded) return
    if (source !== savedSource) writeScriptDraft(source)
    else writeScriptDraft('')
  }, [source, savedSource, scriptLoaded])

  useEffect(() => {
    if (!dirty) return
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = '当前脚本有未保存修改'
    }
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [dirty])

  const lock = async (host: string, target: 'DIRECT' | 'PROXY') => {
    const key = `${host}:${target}`
    if (lockBusy) return
    setLockBusy(key)
    try {
      await api('/api/overrides', { method: 'POST', body: { host, target } })
      notify(`已将 ${host} 设为始终${target === 'DIRECT' ? '直连' : '代理'}`, 'success')
      await Promise.all([loadOverrides(), refresh()])
    } catch (e: any) {
      notify(e?.message || '操作失败', 'error')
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
      notify('请输入域名', 'error')
      return
    }
    if (/^[a-z][a-z0-9+.-]*:\/\//i.test(host) || /[/?#@\s]/.test(host)) {
      notify('请输入纯域名（如 example.com），不要包含协议、路径或空格', 'error')
      return
    }
    const isIP = /^[0-9a-fA-F:.]+$/.test(host) && (host.includes(':') || /^\d{1,3}(\.\d{1,3}){3}$/.test(host))
    const isCIDR = /^[0-9a-fA-F:.]+(\/\d{1,3})$/.test(host)
    const isDomain = /^[a-zA-Z0-9_](?:[a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?(?:\.[a-zA-Z0-9_](?:[a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?)+$/.test(host)
    if (!isIP && !isCIDR && !isDomain) {
      notify('请输入有效域名（如 example.com），不要包含协议或路径', 'error')
      return
    }
    if (ovBusy) return
    setOvBusy(true)
    try {
      const body: any = { host, target: ovTarget }
      if (type) body.type = type
      await api('/api/overrides', { method: 'POST', body })
      notify(`已添加指定网站 ${host}`, 'success')
      setOvHost('')
      await Promise.all([loadOverrides(), refresh()])
    } catch (e: any) {
      notify(e?.message || '添加失败', 'error')
    } finally {
      setOvBusy(false)
    }
  }

  const removeOverride = async (host: string) => {
    if (delBusy) return
    setDelBusy(host)
    try {
      await api(`/api/overrides?host=${encodeURIComponent(host)}`, { method: 'DELETE' })
      notify(`已移除 ${host}`, 'success')
      await Promise.all([loadOverrides(), refresh()])
    } catch (e: any) {
      notify(e?.message || '移除失败', 'error')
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
      if (res.compileError) notify('已保存，但脚本有语法错误（运行时将自动降级）', 'error')
      else notify('脚本已保存', 'success')
    } catch (e: any) {
      notify(e?.message || '保存失败', 'error')
    } finally {
      setSaving(false)
    }
  }

  const runTest = async () => {
    if (testing) return
    if (!testHost.trim()) {
      notify('请输入域名', 'error')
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

  const lines = useMemo(() => Math.max(1, source.split('\n').length), [source])

  return (
    <div>
      <h1 className="mb-5 text-[28px] font-normal tracking-tight text-g-text md:text-[32px]">分流</h1>

      <div className="mb-6">
        <Segmented
          value={tab}
          onChange={setTab}
          items={[
            { key: 'stream', label: '最近记录' },
            { key: 'rules', label: '指定网站' },
            { key: 'script', label: '脚本' },
          ]}
        />
      </div>

      {/* ---------- Tab 1: recent stream ---------- */}
      {tab === 'stream' && (
        <section>
          {learning.length === 0 ? (
            <div className="rounded-[24px] bg-g-surface px-6 py-14 text-center">
              <p className="text-sm text-g-text">还没有记录</p>
              <p className="mt-1.5 text-xs text-g-muted">智能分流处理未知网站后，会在这里显示结果</p>
            </div>
          ) : (
            <div className="overflow-hidden rounded-[24px] bg-g-surface">
              <div className="divide-y divide-white/[0.045]">
                {learning.map((e) => (
                  <div key={`${e.id}-${e.time}`} className="flex flex-col gap-2.5 px-5 py-4 md:flex-row md:items-center md:gap-4">
                    <div className="min-w-0 md:w-[30%]">
                      <div className="truncate font-mono text-[13px] text-g-text" title={e.host}>
                        {e.host}
                        {e.port ? <span className="text-g-dim">:{e.port}</span> : null}
                      </div>
                      <div className="mt-0.5 font-mono text-[10px] text-g-dim">{formatClock(e.time)}</div>
                    </div>
                    <div className={`w-16 shrink-0 text-[13px] font-medium ${DECISION_COLOR[e.decision] || 'text-g-muted'}`}>
                      {DECISION_TEXT[e.decision] || e.decision}
                    </div>
                    <div className="min-w-0 flex-1 truncate text-[13px] text-g-muted" title={e.reason}>
                      {friendlyReason(e)}
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <button
                        className="rounded-full px-3 py-1.5 text-xs text-g-green transition-colors hover:bg-g-green/10 disabled:opacity-40"
                        disabled={!!lockBusy}
                        onClick={() => lock(e.host, 'DIRECT')}
                        title="始终直连"
                      >
                        {lockBusy === `${e.host}:DIRECT` ? <Spinner className="h-3 w-3" /> : '始终直连'}
                      </button>
                      <button
                        className="rounded-full px-3 py-1.5 text-xs text-g-accent transition-colors hover:bg-g-accent/10 disabled:opacity-40"
                        disabled={!!lockBusy}
                        onClick={() => lock(e.host, 'PROXY')}
                        title="始终代理"
                      >
                        {lockBusy === `${e.host}:PROXY` ? <Spinner className="h-3 w-3" /> : '始终代理'}
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}
        </section>
      )}

      {/* ---------- Tab 2: permanent site rules ---------- */}
      {tab === 'rules' && (
        <section>
          <p className="mb-4 text-sm text-g-muted">以下网站始终按你的指定方式访问。</p>
          <div className="mb-4 flex flex-col gap-2 sm:flex-row">
            <input
              className="input flex-1"
              placeholder="输入域名，如 amazon.com"
              value={ovHost}
              onChange={(e) => setOvHost(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && addOverride()}
            />
            <select className="input w-full px-3 sm:w-36" value={ovTarget} onChange={(e) => setOvTarget(e.target.value)}>
              {targetOptions.map((t) => (
                <option key={t.value} value={t.value} className="bg-g-surface">
                  {t.label}
                </option>
              ))}
            </select>
            <button className="btn-primary shrink-0" disabled={ovBusy} onClick={addOverride}>
              {ovBusy ? <Spinner className="h-4 w-4" /> : '添加'}
            </button>
          </div>
          <p className="mb-5 text-[11px] text-g-dim">默认匹配该域名及子域名；以 = 开头表示精确匹配。</p>

          {overrides.length === 0 ? (
            <div className="rounded-[24px] bg-g-surface px-6 py-12 text-center text-sm text-g-muted">还没有指定网站</div>
          ) : (
            <div className="overflow-hidden rounded-[24px] bg-g-surface">
              <div className="divide-y divide-white/[0.045]">
                {overrides.map((o) => (
                  <div key={o.host} data-testid="override-row" className="flex items-center gap-3 px-5 py-3.5">
                    <div className="min-w-0 flex-1">
                      <div className="truncate font-mono text-sm text-g-text" title={o.host}>
                        {o.host}
                      </div>
                      {o.type === 'domain' && <div className="mt-0.5 text-[11px] text-g-dim">精确匹配</div>}
                    </div>
                    <span
                      className={`shrink-0 text-xs ${
                        o.target.includes('DIRECT') ? 'text-g-green' : o.target.includes('REJECT') ? 'text-g-red' : 'text-g-accent'
                      }`}
                    >
                      {targetLabel(o.target)}
                    </span>
                    <button
                      className="shrink-0 rounded-full p-2 text-g-muted transition-colors hover:bg-g-surface2 hover:text-g-red disabled:opacity-40"
                      disabled={delBusy === o.host}
                      onClick={() => removeOverride(o.host)}
                      title="移除"
                    >
                      {delBusy === o.host ? <Spinner className="h-4 w-4" /> : <Icon name="trash" className="h-4 w-4" />}
                    </button>
                  </div>
                ))}
              </div>
            </div>
          )}
        </section>
      )}

      {/* ---------- Tab 3: script ---------- */}
      {tab === 'script' && (
        <section>
          {scriptLoading ? (
            <div className="flex justify-center py-16">
              <Spinner className="h-5 w-5 text-g-accent" />
            </div>
          ) : (
            <div className="grid gap-4 lg:grid-cols-5">
              <div className="min-w-0 lg:col-span-3">
                <div className="rounded-[24px] bg-g-surface p-4">
                  <div className="mb-3 flex flex-wrap items-center justify-between gap-2 px-1">
                    <div className="flex items-center gap-2 text-xs">
                      <span className="text-g-muted">onRoute(ctx)</span>
                      {dirty && <span className="text-g-amber">未保存</span>}
                      {compileError && <span className="text-g-red">语法错误</span>}
                    </div>
                    <div className="flex items-center gap-1.5">
                      <button className="btn-ghost btn-sm" onClick={() => setRefOpen(true)}>
                        ? 语法参考
                      </button>
                      <button
                        className="btn-ghost btn-sm"
                        onClick={() => {
                          if (dirty && !window.confirm('当前脚本有未保存修改，确定要恢复默认模板吗？')) return
                          setSource(template)
                        }}
                        title="恢复默认模板"
                      >
                        恢复模板
                      </button>
                      <button className="btn-primary btn-sm" disabled={saving || !dirty} onClick={saveScript}>
                        {saving ? <Spinner className="h-3.5 w-3.5" /> : null}
                        保存
                      </button>
                    </div>
                  </div>
                  <textarea
                    spellCheck={false}
                    value={source}
                    onChange={(e) => setSource(e.target.value)}
                    style={{ minHeight: `${Math.min(Math.max(lines * 22 + 56, 320), 620)}px` }}
                    className="w-full resize-y rounded-2xl border border-transparent bg-g-bg p-4 font-mono text-[12.5px] leading-[22px] text-g-text focus:border-g-accent/50 focus:outline-none"
                  />
                  {compileError && (
                    <div className="mt-2.5 rounded-2xl bg-g-red/10 px-4 py-2.5 font-mono text-[11px] leading-relaxed text-g-red">
                      {compileError}
                    </div>
                  )}
                </div>
              </div>

              <div className="lg:col-span-2">
                <div className="rounded-[24px] bg-g-surface p-5">
                  <div className="text-sm font-medium text-g-text">试运行</div>
                  <p className="mt-1.5 text-xs leading-relaxed text-g-muted">用当前脚本试算一次，不会保存，也不影响正在运行的连接。</p>
                  <div className="mt-4 space-y-3">
                    <div>
                      <label className="label">目标域名</label>
                      <input className="input font-mono text-xs" value={testHost} onChange={(e) => setTestHost(e.target.value)} />
                    </div>
                    <div className="grid grid-cols-2 gap-2">
                      <div>
                        <label className="label">端口</label>
                        <input className="input font-mono text-xs" value={testPort} onChange={(e) => setTestPort(e.target.value)} />
                      </div>
                      <div>
                        <label className="label">协议</label>
                        <select className="input px-3" value={testProtocol} onChange={(e) => setTestProtocol(e.target.value)}>
                          <option value="tcp" className="bg-g-surface">tcp</option>
                          <option value="udp" className="bg-g-surface">udp</option>
                        </select>
                      </div>
                    </div>
                    <div>
                      <label className="label">解析 IP（可选，用于 geoip）</label>
                      <input className="input font-mono text-xs" value={testIP} onChange={(e) => setTestIP(e.target.value)} placeholder="例如 8.8.8.8" />
                    </div>
                    <button className="btn-primary w-full" disabled={testing} onClick={runTest}>
                      {testing ? <Spinner className="h-4 w-4" /> : null}
                      试运行
                    </button>
                  </div>

                  {testResult && (
                    <div className="mt-4 rounded-2xl bg-g-bg p-4">
                      <div className="flex items-center justify-between">
                        <span className="text-xs text-g-muted">返回</span>
                        <span className={`text-sm font-medium ${DECISION_COLOR[testResult.decision.split(':')[0]] || 'text-g-muted'}`}>
                          {decisionLabel(testResult.decision)}
                        </span>
                      </div>
                      <div className="mt-1.5 flex items-center justify-between text-xs">
                        <span className="text-g-muted">耗时</span>
                        <span className={`font-mono ${testResult.elapsedMs > 50 ? 'text-g-amber' : 'text-g-muted'}`}>
                          {testResult.elapsedMs.toFixed(2)} ms
                        </span>
                      </div>
                      {testResult.degraded && (
                        <div className={`mt-3 text-[11px] leading-relaxed ${testResult.timedOut ? 'text-g-amber' : 'text-g-red'}`}>
                          {testResult.timedOut ? '超过 50ms 已自动中断，按自动模式处理' : '执行出错，已按自动模式处理'}
                          {testResult.error ? <div className="mt-1 break-all font-mono text-[10px] opacity-75">{testResult.error}</div> : null}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              </div>
            </div>
          )}
        </section>
      )}

      <Modal open={refOpen} title="语法参考" onClose={() => setRefOpen(false)}>
        <div className="space-y-4 text-sm">
          <div>
            <div className="mb-1.5 text-xs font-medium text-g-muted">返回值</div>
            <div className="space-y-1 rounded-2xl bg-g-bg p-4 font-mono text-xs leading-relaxed text-g-text">
              <div>"DIRECT" · 直连</div>
              <div>"PROXY" · 走当前代理节点</div>
              <div>"PROXY:US" · 走指定地区节点</div>
              <div>"REJECT" · 阻断</div>
              <div>"AUTO" · 交给自动选择</div>
            </div>
          </div>
          <div>
            <div className="mb-1.5 text-xs font-medium text-g-muted">ctx 参数</div>
            <div className="grid grid-cols-2 gap-2 rounded-2xl bg-g-bg p-4 text-xs">
              <div><span className="font-mono text-g-text">ctx.host</span><div className="mt-0.5 text-g-muted">目标域名或 IP</div></div>
              <div><span className="font-mono text-g-text">ctx.port</span><div className="mt-0.5 text-g-muted">目标端口</div></div>
              <div><span className="font-mono text-g-text">ctx.protocol</span><div className="mt-0.5 text-g-muted">tcp 或 udp</div></div>
              <div><span className="font-mono text-g-text">ctx.ip</span><div className="mt-0.5 text-g-muted">解析后的 IP</div></div>
              <div className="col-span-2"><span className="font-mono text-g-text">ctx.geoip</span><div className="mt-0.5 text-g-muted">IP 所属国家/地区代码，如 CN、US</div></div>
            </div>
          </div>
          <div>
            <div className="mb-1.5 text-xs font-medium text-g-muted">工具函数</div>
            <div className="space-y-1.5 rounded-2xl bg-g-bg p-4 text-xs">
              <div><span className="font-mono text-g-text">utils.matchDomain(host, suffix)</span><div className="mt-0.5 text-g-muted">域名匹配，支持 +.example.com 写法</div></div>
              <div><span className="font-mono text-g-text">utils.isPrivateIP(ip)</span><div className="mt-0.5 text-g-muted">是否为内网或保留地址</div></div>
            </div>
          </div>
          <p className="text-xs leading-relaxed text-g-muted">每次调用超过 50ms 会被强制中断并自动按 "AUTO" 处理。</p>
        </div>
      </Modal>
    </div>
  )
}
