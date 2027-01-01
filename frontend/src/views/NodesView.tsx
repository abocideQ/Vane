import React, { useEffect, useMemo, useRef, useState } from 'react'
import { api, formatBytes, formatExpire, NodeInfo, PickedFile, Status, Subscription } from '../api'
import { Icon, Modal, Segmented, Spinner } from '../components/ui'
import type { Notify } from '../App'

type DelayState = { state: 'testing' | 'ok' | 'fail'; delay?: number }
type AddTab = 'url' | 'paste' | 'file' | 'qr'

function isHTTPURL(s: string): boolean {
  return /^https?:\/\//i.test(s.trim())
}

function readFileAsDataURL(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result || ''))
    reader.onerror = () => reject(reader.error || new Error('读取图片失败'))
    reader.readAsDataURL(file)
  })
}

export default function NodesView({
  status,
  online,
  notify,
  refresh,
}: {
  status: Status
  online: boolean
  notify: Notify
  refresh: () => Promise<void>
}) {
  const [subs, setSubs] = useState<Subscription[]>([])
  const [nodes, setNodes] = useState<NodeInfo[]>([])
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  const [addOpen, setAddOpen] = useState(false)
  const [tab, setTab] = useState<AddTab>('url')
  const [url, setUrl] = useState('')
  const [name, setName] = useState('')
  const [content, setContent] = useState('')
  const [qrText, setQrText] = useState('')
  const [qrPreview, setQrPreview] = useState('')
  const [qrFileName, setQrFileName] = useState('')
  const [qrLoading, setQrLoading] = useState(false)
  const [qrError, setQrError] = useState('')
  const [pickingFile, setPickingFile] = useState(false)
  const [adding, setAdding] = useState(false)
  const [busySub, setBusySub] = useState<string | null>(null)
  const [delSub, setDelSub] = useState<string | null>(null)
  const [delays, setDelays] = useState<Record<string, DelayState>>({})
  const [progress, setProgress] = useState<{ done: number; total: number } | null>(null)
  const [usingNode, setUsingNode] = useState<string | null>(null)
  const [query, setQuery] = useState('')
  const fileRef = useRef<HTMLInputElement | null>(null)

  const load = async () => {
    setLoading(true)
    try {
      const [s, n] = await Promise.all([api<Subscription[]>('/api/subscriptions'), api<NodeInfo[]>('/api/nodes')])
      setSubs(Array.isArray(s) ? s : [])
      setNodes(Array.isArray(n) ? n : [])
      setLoadError('')
    } catch (e: any) {
      setLoadError(e?.message || '无法连接 Vane 核心')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    if (!online) {
      setLoading(false)
      return
    }
    load()
  }, [online])

  const filteredNodes = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return nodes
    return nodes.filter(
      (n) =>
        n.name.toLowerCase().includes(q) ||
        (n.server || '').toLowerCase().includes(q) ||
        (n.subscriptionName || '').toLowerCase().includes(q) ||
        (n.type || '').toLowerCase().includes(q),
    )
  }, [nodes, query])

  const resetAddForm = () => {
    setTab('url')
    setUrl('')
    setName('')
    setContent('')
    setQrText('')
    setQrPreview('')
    setQrFileName('')
    setQrLoading(false)
    setQrError('')
    setPickingFile(false)
    if (fileRef.current) fileRef.current.value = ''
  }

  const decodeQRDataURL = async (dataURL: string, fileName: string) => {
    setQrError('')
    setQrLoading(true)
    setQrText('')
    setQrPreview(dataURL)
    setQrFileName(fileName)
    try {
      const res = await api<{ text: string }>('/api/qr/decode', { method: 'POST', body: { image: dataURL } })
      const text = (res.text || '').trim()
      if (!text) throw new Error('未识别到二维码内容')
      setQrText(text)
      notify(isHTTPURL(text) ? '识别成功：已识别为订阅链接' : '识别成功：已识别为节点内容', 'success')
    } catch (e: any) {
      setQrPreview('')
      setQrFileName('')
      const msg = e?.message || '二维码识别失败'
      setQrError(msg)
      notify(msg, 'error')
    } finally {
      setQrLoading(false)
    }
  }

  const handleQRFile = async (file: File | null) => {
    if (!file) return
    const lower = file.name.toLowerCase()
    const okType = file.type === 'image/png' || file.type === 'image/jpeg' || file.type === 'image/gif' || /\.(png|jpe?g|gif)$/.test(lower)
    if (!okType) {
      const msg = '仅支持 PNG / JPG / GIF 二维码图片'
      setQrError(msg)
      notify(msg, 'error')
      return
    }
    if (file.size > 8 * 1024 * 1024) {
      const msg = '图片过大，请选择 8MB 以内的二维码图片'
      setQrError(msg)
      notify(msg, 'error')
      return
    }
    try {
      const dataURL = await readFileAsDataURL(file)
      await decodeQRDataURL(dataURL, file.name)
    } catch (e: any) {
      const msg = e?.message || '读取图片失败'
      setQrError(msg)
      notify(msg, 'error')
    } finally {
      if (fileRef.current) fileRef.current.value = ''
    }
  }

  const pickQRImage = async () => {
    if (pickingFile || qrLoading) return
    setPickingFile(true)
    try {
      const picked = await api<PickedFile>('/api/file/pick', { method: 'POST', body: { kind: 'image' } })
      if (picked.canceled) return
      if (!picked.dataUrl) throw new Error('未获取到图片')
      await decodeQRDataURL(picked.dataUrl, picked.name || '二维码图片')
    } catch (e: any) {
      if (e?.status === 501) {
        fileRef.current?.click()
        return
      }
      const msg = e?.message || '选择图片失败'
      setQrError(msg)
      notify(msg, 'error')
    } finally {
      setPickingFile(false)
    }
  }

  const pickTextFile = async () => {
    if (pickingFile) return
    setPickingFile(true)
    try {
      const picked = await api<PickedFile>('/api/file/pick', { method: 'POST', body: { kind: 'text' } })
      if (picked.canceled) return
      const text = picked.text || ''
      setContent(text)
      if (!name.trim() && picked.name) setName(picked.name.replace(/\.[^.]+$/, ''))
      setTab('paste')
      notify(`已读取 ${picked.name || '文件'}，确认后点击「添加」`, 'success')
    } catch (e: any) {
      if (e?.status === 501) {
        fileRef.current?.click()
        return
      }
      notify(`选择文件失败：${e?.message || e}`, 'error')
    } finally {
      setPickingFile(false)
    }
  }

  const add = async () => {
    if (adding) return
    const payload: any = { name: name.trim(), autoUpdate: tab === 'url' }
    if (tab === 'url') {
      if (!url.trim()) {
        notify('请输入订阅链接', 'error')
        return
      }
      payload.url = url.trim()
    } else if (tab === 'qr') {
      const text = qrText.trim()
      if (!text) {
        notify('请先选择包含二维码的图片', 'error')
        return
      }
      if (isHTTPURL(text)) {
        payload.url = text
        payload.autoUpdate = true
      } else {
        payload.content = text
        payload.kind = 'qr'
      }
    } else {
      if (!content.trim()) {
        notify('请粘贴订阅内容或选择文件', 'error')
        return
      }
      payload.content = content
      payload.kind = tab
    }
    setAdding(true)
    try {
      const rec = await api<Subscription>('/api/subscriptions', { method: 'POST', body: payload })
      notify(`已添加「${rec.name}」，共 ${rec.nodes?.length || 0} 个节点`, 'success')
      setAddOpen(false)
      resetAddForm()
      await load()
      await refresh()
    } catch (e: any) {
      notify(e?.message || '添加失败', 'error')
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
      notify(`已读取 ${file.name}，确认后点击「添加」`, 'success')
    } catch (e: any) {
      notify(`读取文件失败：${e?.message || e}`, 'error')
    }
  }

  const refreshSub = async (sub: Subscription) => {
    if (busySub) return
    setBusySub(sub.id)
    try {
      const rec = await api<Subscription>(`/api/subscriptions/${sub.id}/refresh`, { method: 'POST' })
      notify(`「${rec.name}」已刷新，共 ${rec.nodes?.length || 0} 个节点`, 'success')
      await load()
      await refresh()
    } catch (e: any) {
      notify(e?.message || '刷新失败', 'error')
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
      notify(`「${rec.name}」自动刷新已${rec.autoUpdate ? '开启' : '关闭'}`, 'success')
    } catch (e: any) {
      notify(e?.message || '操作失败', 'error')
    } finally {
      setBusySub(null)
    }
  }

  const removeSub = async (sub: Subscription) => {
    if (delSub) return
    if (!window.confirm(`删除订阅「${sub.name}」及其全部节点？`)) return
    setDelSub(sub.id)
    try {
      await api(`/api/subscriptions/${sub.id}`, { method: 'DELETE' })
      notify(`已删除「${sub.name}」`, 'success')
      await load()
      await refresh()
    } catch (e: any) {
      notify(e?.message || '删除失败', 'error')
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
    if (progress || nodes.length === 0) return
    const queue = nodes.map((n) => n.name)
    const total = queue.length
    setProgress({ done: 0, total })
    let ok = 0
    const workers = Array.from({ length: Math.min(4, queue.length) }, async () => {
      while (queue.length > 0) {
        const name = queue.shift()
        if (!name) break
        if (await testOne(name)) ok++
        setProgress((p) => (p ? { ...p, done: p.done + 1 } : p))
      }
    })
    await Promise.all(workers)
    setProgress(null)
    notify(`测速完成：${ok}/${total} 个节点可用`, ok > 0 ? 'success' : 'error')
  }

  const useNode = async (nodeName: string) => {
    if (usingNode || nodeName === status.selectedNode) return
    setUsingNode(nodeName)
    try {
      await api('/api/node', { method: 'PUT', body: { name: nodeName } })
      notify(`已切换到 ${nodeName}`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '切换失败', 'error')
    } finally {
      setUsingNode(null)
    }
  }

  return (
    <div>
      <h1 className="mb-6 text-[28px] font-normal tracking-tight text-g-text md:text-[32px]">节点</h1>

      {/* Toolbar */}
      <div className="mb-5 flex flex-wrap items-center gap-2">
        <div className="relative min-w-[160px] flex-1">
          <Icon name="search" className="pointer-events-none absolute left-4 top-1/2 h-4 w-4 -translate-y-1/2 text-g-muted" />
          <input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索节点"
            className="input rounded-full py-2.5 pl-11"
          />
        </div>
        <button className="btn-ghost" disabled={!!progress || nodes.length === 0} onClick={testAll}>
          {progress ? <Spinner className="h-4 w-4" /> : <Icon name="zap" className="h-4 w-4" />}
          {progress ? `测速中 ${progress.done}/${progress.total}` : '全部测速'}
        </button>
        <button className="btn-primary" onClick={() => setAddOpen(true)}>
          <Icon name="plus" className="h-4 w-4" />
          添加订阅
        </button>
      </div>

      {/* Subscriptions compact bars */}
      {subs.length > 0 && (
        <div className="mb-4 overflow-hidden rounded-[22px] bg-g-surface">
          <div className="divide-y divide-white/[0.045]">
            {subs.map((sub) => {
              const ui = sub.userInfo
              const used = ui ? (ui.upload || 0) + (ui.download || 0) : 0
              const pct = ui && ui.total > 0 ? Math.min(100, (used / ui.total) * 100) : 0
              const expiring = ui && ui.expire > 0 && ui.expire * 1000 - Date.now() < 3 * 86400000
              return (
                <div key={sub.id} className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
                  <div className="flex min-w-0 flex-1 items-center gap-2 md:w-44 md:flex-none">
                    <span className="truncate text-sm font-medium text-g-text">{sub.name}</span>
                    <span className="shrink-0 text-[11px] text-g-muted">{sub.nodes?.length || 0} 节点</span>
                  </div>

                  {ui ? (
                    <div className="hidden min-w-0 flex-1 items-center gap-3 md:flex">
                      <div className="h-1 min-w-[60px] flex-1 overflow-hidden rounded-full bg-g-surface2">
                        <div className={`h-full rounded-full ${pct > 90 ? 'bg-g-red' : 'bg-g-accent'}`} style={{ width: `${pct}%` }} />
                      </div>
                      <span className={`whitespace-nowrap text-[11px] ${expiring ? 'text-g-amber' : 'text-g-muted'}`}>
                        {formatBytes(Math.max(0, (ui.total || 0) - used))} 可用 · {formatExpire(ui.expire)}
                      </span>
                    </div>
                  ) : (
                    <div className="hidden flex-1 text-[11px] text-g-muted md:block">
                      {sub.kind === 'url' ? '订阅链接' : '本地导入'}
                    </div>
                  )}

                  <div className="ml-auto flex shrink-0 items-center gap-1">
                    {sub.url && (
                      <label className="mr-1 hidden cursor-pointer items-center gap-1.5 text-[11px] text-g-muted sm:flex" title="每 6 小时自动刷新">
                        <input
                          type="checkbox"
                          checked={sub.autoUpdate}
                          disabled={busySub === sub.id}
                          onChange={() => toggleAutoUpdate(sub)}
                          className="h-3.5 w-3.5 accent-white"
                        />
                        自动
                      </label>
                    )}
                    {sub.url && (
                      <button
                        className="rounded-full p-2 text-g-muted transition-colors hover:bg-g-surface2 hover:text-g-text disabled:opacity-40"
                        disabled={busySub === sub.id}
                        onClick={() => refreshSub(sub)}
                        title="刷新订阅"
                      >
                        {busySub === sub.id ? <Spinner className="h-4 w-4" /> : <Icon name="refresh" className="h-4 w-4" />}
                      </button>
                    )}
                    <button
                      className="rounded-full p-2 text-g-muted transition-colors hover:bg-g-surface2 hover:text-g-red disabled:opacity-40"
                      disabled={delSub === sub.id}
                      onClick={() => removeSub(sub)}
                      title="删除订阅"
                    >
                      {delSub === sub.id ? <Spinner className="h-4 w-4" /> : <Icon name="trash" className="h-4 w-4" />}
                    </button>
                  </div>

                  {/* Mobile meta line */}
                  <div className="flex w-full items-center gap-3 md:hidden">
                    {ui ? (
                      <>
                        <div className="h-1 flex-1 overflow-hidden rounded-full bg-g-surface2">
                          <div className={`h-full rounded-full ${pct > 90 ? 'bg-g-red' : 'bg-g-accent'}`} style={{ width: `${pct}%` }} />
                        </div>
                        <span className={`whitespace-nowrap text-[10px] ${expiring ? 'text-g-amber' : 'text-g-muted'}`}>
                          {formatBytes(used)} / {ui.total > 0 ? formatBytes(ui.total) : '不限'} · {formatExpire(ui.expire)}
                        </span>
                      </>
                    ) : (
                      <span className="text-[10px] text-g-muted">{sub.lastError || '本地导入'}</span>
                    )}
                  </div>
                  {sub.lastError && (
                    <div className="w-full text-[11px] text-g-red">上次刷新失败：{sub.lastError}</div>
                  )}
                </div>
              )
            })}
          </div>
        </div>
      )}

      {/* Nodes list */}
      {!online || loadError ? (
        <div className="flex flex-col items-center justify-center rounded-[24px] bg-g-surface px-6 py-14 text-center">
          <div className="flex h-12 w-12 items-center justify-center rounded-full bg-g-red/10 text-g-red">
            <Icon name="alert" className="h-5 w-5" />
          </div>
          <p className="mt-4 text-sm text-g-text">无法连接 Vane 核心</p>
          <p className="mt-1 max-w-md break-all text-xs text-g-muted">
            {online ? loadError : '后台服务暂不可用，连接恢复后会自动刷新'}
          </p>
          <button className="btn-ghost mt-4" disabled={!online || loading} onClick={() => load()}>
            {loading ? <Spinner className="h-4 w-4" /> : '重新加载'}
          </button>
        </div>
      ) : loading ? (
        <div className="flex justify-center py-16">
          <Spinner className="h-5 w-5 text-g-accent" />
        </div>
      ) : nodes.length === 0 ? (
        <div className="flex flex-col items-center justify-center rounded-[24px] bg-g-surface px-6 py-14 text-center">
          <div className="flex h-12 w-12 items-center justify-center rounded-full bg-g-surface2 text-g-muted">
            <Icon name="nodes" className="h-5 w-5" />
          </div>
          <p className="mt-4 text-sm text-g-text">还没有节点</p>
          <p className="mt-1 text-xs text-g-muted">添加订阅或粘贴分享链接，节点会自动出现在这里</p>
          <button className="btn-primary mt-5" onClick={() => setAddOpen(true)}>
            <Icon name="plus" className="h-4 w-4" /> 添加订阅
          </button>
        </div>
      ) : filteredNodes.length === 0 ? (
        <div className="rounded-[24px] bg-g-surface px-6 py-12 text-center text-sm text-g-muted">没有找到包含「{query}」的节点</div>
      ) : (
        <div className="overflow-hidden rounded-[24px] bg-g-surface">
          <div className="divide-y divide-white/[0.045]">
            {filteredNodes.map((n) => {
              const active = status.selectedNode === n.name
              const d = delays[n.name]
              return (
                <div
                  key={n.name}
                  data-testid="node-row"
                  role="button"
                  tabIndex={0}
                  onClick={() => useNode(n.name)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault()
                      useNode(n.name)
                    }
                  }}
                  className={`flex cursor-pointer items-center gap-3 px-4 py-3.5 transition-colors ${
                    active ? 'bg-g-surface2' : 'hover:bg-white/[0.08]'
                  }`}
                >
                  <span
                    className={`flex h-5 w-5 shrink-0 items-center justify-center rounded-full border transition-colors ${
                      active ? 'border-g-accent bg-g-accent text-g-onAccent' : 'border-g-dim/50'
                    }`}
                  >
                    {usingNode === n.name ? <Spinner className="h-3 w-3" /> : active ? <Icon name="check" className="h-3 w-3" /> : null}
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className={`truncate text-sm ${active ? 'font-medium text-g-accent' : 'text-g-text'}`}>{n.name}</div>
                    <div className="mt-0.5 truncate text-[11px] text-g-muted">
                      {(n.type || '').toUpperCase()} · {n.server}:{n.port}
                    </div>
                  </div>
                  {d?.state === 'ok' && (
                    <span className={`shrink-0 font-mono text-xs ${d.delay! < 200 ? 'text-g-green' : d.delay! < 500 ? 'text-g-amber' : 'text-g-red'}`}>
                      {d.delay} ms
                    </span>
                  )}
                  {d?.state === 'fail' && <span className="shrink-0 text-xs text-g-red">超时</span>}
                  <button
                    onClick={(e) => {
                      e.stopPropagation()
                      testOne(n.name)
                    }}
                    disabled={d?.state === 'testing'}
                    title="测速"
                    className="shrink-0 rounded-full p-2 text-g-muted transition-colors hover:bg-g-surface2 hover:text-g-text disabled:opacity-40"
                  >
                    {d?.state === 'testing' ? <Spinner className="h-4 w-4" /> : <Icon name="zap" className="h-4 w-4" />}
                  </button>
                </div>
              )
            })}
          </div>
        </div>
      )}

      {/* Add subscription modal */}
      <Modal
        open={addOpen}
        title="添加订阅"
        onClose={() => {
          setAddOpen(false)
          resetAddForm()
        }}
      >
        <div className="space-y-4">
          <Segmented
            value={tab}
            onChange={setTab}
            items={[
              { key: 'url', label: '链接' },
              { key: 'paste', label: '粘贴' },
              { key: 'file', label: '文件' },
              { key: 'qr', label: '二维码' },
            ]}
          />

          {tab === 'url' && (
            <div className="space-y-3">
              <input
                autoFocus
                className="input"
                placeholder="https://example.com/subscription"
                value={url}
                onChange={(e) => setUrl(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && add()}
              />
              <input className="input" placeholder="名称（可选）" value={name} onChange={(e) => setName(e.target.value)} />
            </div>
          )}

          {tab === 'paste' && (
            <div className="space-y-3">
              <textarea
                autoFocus
                className="input min-h-[160px] resize-y font-mono text-xs leading-relaxed"
                placeholder={'vless://…\nhysteria2://…\ntrojan://…'}
                value={content}
                onChange={(e) => setContent(e.target.value)}
              />
              <input className="input" placeholder="名称（可选）" value={name} onChange={(e) => setName(e.target.value)} />
            </div>
          )}

          {tab === 'file' && (
            <div
              onDragOver={(e) => e.preventDefault()}
              onDrop={(e) => {
                e.preventDefault()
                onFile(e.dataTransfer.files?.[0] || null)
              }}
              className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-g-border px-6 py-10 text-center"
            >
              <div className="flex h-11 w-11 items-center justify-center rounded-full bg-g-surface2 text-g-muted">
                <Icon name="download" className="h-5 w-5" />
              </div>
              <p className="mt-3 text-sm text-g-text">拖拽文件到此处，或点击选择</p>
              <p className="mt-1 text-xs text-g-muted">支持 YAML / Base64 / 分享链接 / sing-box / WireGuard</p>
              <input
                ref={fileRef}
                type="file"
                accept=".yaml,.yml,.json,.conf,.txt,text/*"
                className="hidden"
                onChange={(e) => onFile(e.target.files?.[0] || null)}
              />
              <button className="btn-ghost btn-sm mt-3" disabled={pickingFile} onClick={pickTextFile}>
                选择文件
              </button>
            </div>
          )}

          {tab === 'qr' && (
            <div className="space-y-3">
              <div
                onDragOver={(e) => e.preventDefault()}
                onDrop={(e) => {
                  e.preventDefault()
                  handleQRFile(e.dataTransfer.files?.[0] || null)
                }}
                className={`rounded-2xl border border-dashed px-5 py-5 text-center transition-colors ${
                  qrError ? 'border-g-red/40 bg-g-red/[0.04]' : 'border-g-border bg-g-bg hover:border-g-accent/40'
                }`}
              >
                {qrPreview ? (
                  <div className="flex flex-col items-center">
                    <div className="relative rounded-2xl bg-white p-2">
                      <img src={qrPreview} alt="二维码预览" className="h-36 w-36 rounded-lg object-contain" />
                      {qrLoading && (
                        <div className="absolute inset-0 flex items-center justify-center rounded-2xl bg-black/55">
                          <Spinner className="h-6 w-6 text-g-accent" />
                        </div>
                      )}
                    </div>
                    <div className="mt-2 max-w-full truncate text-[11px] text-g-muted">{qrFileName}</div>
                  </div>
                ) : (
                  <div className="flex flex-col items-center py-3">
                    <div className="flex h-12 w-12 items-center justify-center rounded-full bg-g-surface2 text-g-muted">
                      {qrLoading ? <Spinner className="h-5 w-5 text-g-accent" /> : <Icon name="qr" className="h-6 w-6" />}
                    </div>
                    <p className="mt-3 text-sm text-g-text">{qrLoading ? '正在识别二维码…' : '拖拽二维码图片到此处，或点击选择'}</p>
                    <p className="mt-1 text-xs text-g-muted">支持 PNG / JPG / GIF，图片只在本机识别</p>
                  </div>
                )}
                {qrError && !qrLoading && <p className="mt-2 text-xs text-g-red">{qrError}</p>}
                <input
                  ref={fileRef}
                  type="file"
                  accept="image/png,image/jpeg,image/gif"
                  className="hidden"
                  onChange={(e) => handleQRFile(e.target.files?.[0] || null)}
                />
                <button className="btn-ghost btn-sm mt-3" disabled={qrLoading || pickingFile} onClick={pickQRImage}>
                  {qrPreview ? '重新选择图片' : '选择图片'}
                </button>
              </div>

              {qrText && (
                <div className="rounded-2xl bg-g-bg p-3.5">
                  <div className="mb-1.5 flex items-center justify-between gap-2">
                    <span className="text-[11px] text-g-muted">
                      识别结果 · {isHTTPURL(qrText) ? '订阅链接' : '节点内容'}
                    </span>
                    <button
                      className="inline-flex items-center gap-1 text-[11px] text-g-muted transition-colors hover:text-g-accent"
                      onClick={() => {
                        navigator.clipboard?.writeText(qrText).then(() => notify('已复制识别结果', 'success')).catch(() => {})
                      }}
                    >
                      <Icon name="copy" className="h-3 w-3" /> 复制
                    </button>
                  </div>
                  <div className="max-h-24 overflow-y-auto break-all font-mono text-[11px] leading-relaxed text-g-text">{qrText}</div>
                </div>
              )}

              <input className="input" placeholder="名称（可选）" value={name} onChange={(e) => setName(e.target.value)} />
            </div>
          )}

          <div className="flex items-center justify-between gap-3 pt-1">
            <span className="text-[11px] text-g-muted">仅在本机解析，只提取节点</span>
            <div className="flex gap-2">
              <button
                className="btn-ghost"
                onClick={() => {
                  setAddOpen(false)
                  resetAddForm()
                }}
              >
                取消
              </button>
              <button
                className="btn-primary"
                disabled={adding || qrLoading || (tab === 'qr' && !qrText.trim())}
                onClick={add}
              >
                {adding ? <Spinner className="h-4 w-4" /> : null}
                添加
              </button>
            </div>
          </div>
        </div>
      </Modal>
    </div>
  )
}
