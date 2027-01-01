import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  api,
  formatBytes,
  formatExpire,
  formatTime,
  NodeInfo,
  Status,
  Subscription,
} from '../api'
import { Badge, Card, EmptyState, Icon, Spinner } from '../components/ui'
import type { Notify } from '../App'

type DelayState = { state: 'testing' | 'ok' | 'fail'; delay?: number }
type AddTab = 'url' | 'paste' | 'file'

const KIND_LABEL: Record<string, string> = { url: '订阅链接', paste: '粘贴内容', file: '本地文件' }

export default function NodesView({
  status,
  notify,
  refresh,
}: {
  status: Status
  notify: Notify
  refresh: () => Promise<void>
}) {
  const [subs, setSubs] = useState<Subscription[]>([])
  const [nodes, setNodes] = useState<NodeInfo[]>([])
  const [loading, setLoading] = useState(true)
  const [tab, setTab] = useState<AddTab>('url')
  const [url, setUrl] = useState('')
  const [name, setName] = useState('')
  const [content, setContent] = useState('')
  const [adding, setAdding] = useState(false)
  const [busySub, setBusySub] = useState<string | null>(null)
  const [delSub, setDelSub] = useState<string | null>(null)
  const [delays, setDelays] = useState<Record<string, DelayState>>({})
  const [testingAll, setTestingAll] = useState(false)
  const [usingNode, setUsingNode] = useState<string | null>(null)
  const fileRef = useRef<HTMLInputElement | null>(null)

  const load = async () => {
    try {
      const [s, n] = await Promise.all([api<Subscription[]>('/api/subscriptions'), api<NodeInfo[]>('/api/nodes')])
      setSubs(Array.isArray(s) ? s : [])
      setNodes(Array.isArray(n) ? n : [])
    } catch (e: any) {
      notify(e?.message || '加载订阅失败', 'error')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    load()
  }, [])

  const add = async () => {
    if (adding) return
    const payload: any = { name: name.trim(), autoUpdate: false }
    if (tab === 'url') {
      if (!url.trim()) {
        notify('请填写订阅链接', 'error')
        return
      }
      payload.url = url.trim()
    } else {
      if (!content.trim()) {
        notify('请粘贴订阅内容 / 分享链接或选择文件', 'error')
        return
      }
      payload.content = content
      payload.kind = tab
    }
    setAdding(true)
    try {
      const rec = await api<Subscription>('/api/subscriptions', { method: 'POST', body: payload })
      notify(`订阅「${rec.name}」已添加，共 ${rec.nodes?.length || 0} 个节点`, 'success')
      setUrl('')
      setName('')
      setContent('')
      if (fileRef.current) fileRef.current.value = ''
      await load()
      await refresh()
    } catch (e: any) {
      notify(e?.message || '添加订阅失败', 'error')
    } finally {
      setAdding(false)
    }
  }

  const onFile = async (file: File | null) => {
    if (!file) return
    try {
      const text = await file.text()
      setContent(text)
      if (!name.trim()) setName(file.name.replace(/\.[^.]+$/, ''))
      setTab('paste')
      notify(`已读取文件 ${file.name}（${formatBytes(text.length)}）`, 'success')
    } catch (e: any) {
      notify(`读取文件失败: ${e?.message || e}`, 'error')
    }
  }

  const refreshSub = async (sub: Subscription) => {
    if (busySub) return
    setBusySub(sub.id)
    try {
      const rec = await api<Subscription>(`/api/subscriptions/${sub.id}/refresh`, { method: 'POST' })
      notify(`订阅「${rec.name}」已刷新，共 ${rec.nodes?.length || 0} 个节点`, 'success')
      await load()
      await refresh()
    } catch (e: any) {
      notify(e?.message || '刷新订阅失败', 'error')
      await load()
    } finally {
      setBusySub(null)
    }
  }

  const toggleAutoUpdate = async (sub: Subscription) => {
    if (busySub) return
    setBusySub(sub.id)
    try {
      const rec = await api<Subscription>(`/api/subscriptions/${sub.id}/auto-update`, {
        method: 'PUT',
        body: { autoUpdate: !sub.autoUpdate },
      })
      setSubs((list) => list.map((s) => (s.id === rec.id ? rec : s)))
      notify(`订阅「${rec.name}」自动刷新已${rec.autoUpdate ? '开启（每 6 小时）' : '关闭'}`, 'success')
    } catch (e: any) {
      notify(e?.message || '更新自动刷新设置失败', 'error')
    } finally {
      setBusySub(null)
    }
  }

  const removeSub = async (sub: Subscription) => {
    if (delSub) return
    if (!window.confirm(`确定删除订阅「${sub.name}」及其全部节点吗？`)) return
    setDelSub(sub.id)
    try {
      await api(`/api/subscriptions/${sub.id}`, { method: 'DELETE' })
      notify(`订阅「${sub.name}」已删除`, 'success')
      await load()
      await refresh()
    } catch (e: any) {
      notify(e?.message || '删除订阅失败', 'error')
    } finally {
      setDelSub(null)
    }
  }

  const testOne = async (nodeName: string) => {
    setDelays((d) => ({ ...d, [nodeName]: { state: 'testing' } }))
    try {
      const res = await api<{ delay: number }>('/api/nodes/delay', { method: 'POST', body: { name: nodeName } })
      setDelays((d) => ({ ...d, [nodeName]: { state: 'ok', delay: res.delay } }))
      return true
    } catch {
      setDelays((d) => ({ ...d, [nodeName]: { state: 'fail' } }))
      return false
    }
  }

  const testAll = async () => {
    if (testingAll || nodes.length === 0) return
    setTestingAll(true)
    const queue = nodes.map((n) => n.name)
    const workers = Array.from({ length: Math.min(4, queue.length) }, async () => {
      while (queue.length > 0) {
        const name = queue.shift()
        if (name) await testOne(name)
      }
    })
    await Promise.all(workers)
    setTestingAll(false)
    notify('全部测速完成', 'success')
  }

  const useNode = async (nodeName: string) => {
    if (usingNode || nodeName === status.selectedNode) return
    setUsingNode(nodeName)
    try {
      await api('/api/node', { method: 'PUT', body: { name: nodeName } })
      notify(`已切换到节点 ${nodeName}`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '切换节点失败', 'error')
    } finally {
      setUsingNode(null)
    }
  }

  const tabs = useMemo(
    () => [
      { key: 'url' as AddTab, label: '订阅链接', icon: 'globe' as const },
      { key: 'paste' as AddTab, label: '粘贴分享链接', icon: 'terminal' as const },
      { key: 'file' as AddTab, label: '导入文件', icon: 'download' as const },
    ],
    [],
  )

  return (
    <div className="space-y-6">
      {/* Add subscription */}
      <Card
        title="添加订阅 / 节点"
        subtitle="100% 本地解析：Clash/mihomo YAML · Base64 通用订阅 · 分享链接 · sing-box JSON · WireGuard .conf；只提取节点，丢弃机场脏配置"
      >
        <div className="mb-4 inline-flex rounded-xl border border-white/10 bg-ink-950/60 p-1">
          {tabs.map((t) => (
            <button
              key={t.key}
              onClick={() => setTab(t.key)}
              className={`flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition ${
                tab === t.key ? 'bg-sky-500/20 text-sky-200' : 'text-slate-400 hover:text-slate-200'
              }`}
            >
              <Icon name={t.icon} className="h-3.5 w-3.5" />
              {t.label}
            </button>
          ))}
        </div>

        {tab === 'url' && (
          <div className="grid gap-3 md:grid-cols-[1fr_220px_auto] md:items-end">
            <div>
              <label className="label">订阅链接</label>
              <input className="input" placeholder="https://example.com/subscription" value={url} onChange={(e) => setUrl(e.target.value)} />
            </div>
            <div>
              <label className="label">名称（可选）</label>
              <input className="input" placeholder="自动使用域名" value={name} onChange={(e) => setName(e.target.value)} />
            </div>
            <button className="btn-primary h-[38px]" disabled={adding} onClick={add}>
              {adding ? <Spinner className="h-4 w-4" /> : <Icon name="plus" className="h-4 w-4" />}
              添加订阅
            </button>
          </div>
        )}

        {tab === 'paste' && (
          <div className="space-y-3">
            <div>
              <label className="label">节点内容 / 分享链接（每行一条，或 Base64 / Clash YAML / sing-box JSON / WireGuard .conf）</label>
              <textarea
                className="input min-h-[150px] resize-y font-mono text-xs leading-relaxed"
                placeholder={'vless://uuid@host:443?security=reality&sni=...\nhysteria2://password@host:8443?sni=...\ntrojan://...'}
                value={content}
                onChange={(e) => setContent(e.target.value)}
              />
            </div>
            <div className="flex flex-wrap items-end gap-3">
              <div className="min-w-[200px] flex-1">
                <label className="label">名称（可选）</label>
                <input className="input" placeholder="我的分享节点" value={name} onChange={(e) => setName(e.target.value)} />
              </div>
              <button className="btn-primary h-[38px]" disabled={adding} onClick={add}>
                {adding ? <Spinner className="h-4 w-4" /> : <Icon name="plus" className="h-4 w-4" />}
                解析并添加
              </button>
            </div>
          </div>
        )}

        {tab === 'file' && (
          <div
            onDragOver={(e) => e.preventDefault()}
            onDrop={(e) => {
              e.preventDefault()
              onFile(e.dataTransfer.files?.[0] || null)
            }}
            className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-white/15 bg-white/[0.02] px-6 py-8 text-center"
          >
            <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-sky-500/10 text-sky-300">
              <Icon name="download" className="h-6 w-6" />
            </div>
            <p className="mt-3 text-sm text-slate-300">拖拽订阅文件到此处，或点击选择文件</p>
            <p className="mt-1 text-xs text-slate-500">支持 .yaml / .yml / .json / .conf / .txt · 5 种格式 100% 本地解析，不上传任何服务器</p>
            <input
              ref={fileRef}
              type="file"
              accept=".yaml,.yml,.json,.conf,.txt,text/*"
              className="hidden"
              onChange={(e) => onFile(e.target.files?.[0] || null)}
            />
            <button className="btn-ghost mt-4" onClick={() => fileRef.current?.click()}>
              选择文件
            </button>
          </div>
        )}
      </Card>

      {/* Subscription list */}
      <Card
        title={`订阅管理（${subs.length}）`}
        subtitle="订阅流量与到期信息来自 Subscription-Userinfo 响应头"
        right={
          <button className="btn-ghost btn-sm" onClick={load}>
            <Icon name="refresh" className="h-3.5 w-3.5" /> 刷新列表
          </button>
        }
      >
        {loading ? (
          <div className="flex justify-center py-8">
            <Spinner className="h-5 w-5 text-sky-400" />
          </div>
        ) : subs.length === 0 ? (
          <EmptyState icon="nodes" title="还没有订阅" hint="在上方通过订阅链接、粘贴分享链接或导入文件添加节点" />
        ) : (
          <div className="grid gap-3 lg:grid-cols-2">
            {subs.map((sub) => {
              const ui = sub.userInfo
              const used = ui ? (ui.upload || 0) + (ui.download || 0) : 0
              const pct = ui && ui.total > 0 ? Math.min(100, (used / ui.total) * 100) : 0
              const expiring = ui && ui.expire > 0 && ui.expire * 1000 - Date.now() < 3 * 86400000
              return (
                <div key={sub.id} className="rounded-2xl border border-white/[0.06] bg-white/[0.02] p-4">
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <span className="truncate text-sm font-semibold text-white">{sub.name}</span>
                        <Badge tone={sub.kind === 'url' ? 'sky' : 'violet'}>{KIND_LABEL[sub.kind] || sub.kind}</Badge>
                        <Badge tone="slate">{sub.nodes?.length || 0} 节点</Badge>
                      </div>
                      <div className="mt-1 truncate text-[11px] text-slate-500" title={sub.url}>
                        {sub.url || `本地导入 · ${formatTime(sub.updatedAt)}`}
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      {sub.url && (
                        <label className="flex cursor-pointer items-center gap-1 text-[10px] text-slate-500" title="每 6 小时自动刷新一次订阅">
                          <input
                            type="checkbox"
                            checked={sub.autoUpdate}
                            disabled={busySub === sub.id}
                            onChange={() => toggleAutoUpdate(sub)}
                            className="accent-sky-400"
                          />
                          自动刷新
                        </label>
                      )}
                      {sub.url && (
                        <button className="btn-ghost btn-sm" disabled={busySub === sub.id} onClick={() => refreshSub(sub)} title="刷新订阅">
                          {busySub === sub.id ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="refresh" className="h-3.5 w-3.5" />}
                        </button>
                      )}
                      <button className="btn-danger btn-sm" disabled={delSub === sub.id} onClick={() => removeSub(sub)} title="删除订阅">
                        {delSub === sub.id ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="trash" className="h-3.5 w-3.5" />}
                      </button>
                    </div>
                  </div>
                  {ui && (
                    <div className="mt-3">
                      <div className="flex items-center justify-between text-[11px] text-slate-400">
                        <span>
                          已用 {formatBytes(used)} / {ui.total > 0 ? formatBytes(ui.total) : '不限'}
                        </span>
                        <span className={expiring ? 'text-amber-300' : 'text-slate-500'}>{formatExpire(ui.expire)}</span>
                      </div>
                      <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-white/[0.06]">
                        <div
                          className={`h-full rounded-full transition-all ${pct > 90 ? 'bg-rose-400' : pct > 70 ? 'bg-amber-400' : 'bg-sky-400'}`}
                          style={{ width: `${pct}%` }}
                        />
                      </div>
                    </div>
                  )}
                  {sub.lastError && (
                    <div className="mt-2 rounded-lg border border-rose-500/20 bg-rose-500/[0.07] px-2.5 py-1.5 text-[11px] text-rose-300">
                      最近错误：{sub.lastError}
                    </div>
                  )}
                  <div className="mt-2 text-[10px] text-slate-600">更新于 {formatTime(sub.updatedAt)}</div>
                </div>
              )
            })}
          </div>
        )}
      </Card>

      {/* Nodes table */}
      <Card
        title={`全部节点（${nodes.length}）`}
        subtitle="延迟测速调用 mihomo 内核的 /proxies/{name}/delay"
        right={
          <button className="btn-ghost btn-sm" disabled={testingAll || nodes.length === 0} onClick={testAll}>
            {testingAll ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="play" className="h-3.5 w-3.5" />}
            全部测速
          </button>
        }
        pad={false}
      >
        {nodes.length === 0 ? (
          <div className="px-5 pb-5">
            <EmptyState icon="inbox" title="暂无节点" hint="添加订阅或导入分享链接后，节点会出现在这里" />
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[760px]">
              <thead className="border-b border-white/[0.06]">
                <tr>
                  <th className="th">节点</th>
                  <th className="th">类型</th>
                  <th className="th">服务器</th>
                  <th className="th">来源订阅</th>
                  <th className="th">延迟</th>
                  <th className="th text-right">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-white/[0.04]">
                {nodes.map((n) => {
                  const active = status.selectedNode === n.name
                  const d = delays[n.name]
                  return (
                    <tr key={n.name} className={active ? 'bg-sky-500/[0.06]' : 'hover:bg-white/[0.02]'}>
                      <td className="td">
                        <div className="flex items-center gap-2">
                          {active && <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />}
                          <span className={`font-medium ${active ? 'text-emerald-200' : 'text-slate-200'}`}>{n.name}</span>
                        </div>
                      </td>
                      <td className="td">
                        <Badge tone="sky">{(n.type || '').toUpperCase()}</Badge>
                      </td>
                      <td className="td font-mono text-xs text-slate-400">
                        {n.server}:{n.port}
                      </td>
                      <td className="td text-xs text-slate-500">{n.subscriptionName}</td>
                      <td className="td">
                        {!d ? (
                          <span className="text-xs text-slate-600">—</span>
                        ) : d.state === 'testing' ? (
                          <Spinner className="h-3.5 w-3.5 text-sky-300" />
                        ) : d.state === 'ok' ? (
                          <Badge tone={d.delay! < 200 ? 'green' : d.delay! < 500 ? 'amber' : 'rose'}>{d.delay} ms</Badge>
                        ) : (
                          <Badge tone="rose">超时</Badge>
                        )}
                      </td>
                      <td className="td">
                        <div className="flex justify-end gap-2">
                          <button className="btn-ghost btn-sm" disabled={d?.state === 'testing'} onClick={() => testOne(n.name)}>
                            测速
                          </button>
                          <button className={active ? 'btn-ghost btn-sm text-emerald-300' : 'btn-primary btn-sm'} disabled={active || usingNode === n.name} onClick={() => useNode(n.name)}>
                            {usingNode === n.name ? <Spinner className="h-3.5 w-3.5" /> : active ? <Icon name="check" className="h-3.5 w-3.5" /> : null}
                            {active ? '当前' : '使用'}
                          </button>
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </div>
  )
}
