import { useCallback, useEffect, useState } from 'react'
import {
  api, post, patch, del, Unauthorized,
  type APIKey, type Message, type Settings, type StatusResponse,
} from './api'

type Tab = 'status' | 'keys' | 'test' | 'mcp' | 'messages' | 'settings'

const TABS: { id: Tab; label: string; icon: string }[] = [
  { id: 'status', label: '登录状态', icon: '◉' },
  { id: 'keys', label: 'API Keys', icon: '⚿' },
  { id: 'test', label: '测试推送', icon: '➤' },
  { id: 'mcp', label: 'MCP 接入', icon: '⌘' },
  { id: 'messages', label: '消息记录', icon: '☰' },
  { id: 'settings', label: '设置', icon: '⚙' },
]

export default function App() {
  const [tab, setTab] = useState<Tab>('status')
  const [status, setStatus] = useState<StatusResponse | null>(null)
  const [keys, setKeys] = useState<APIKey[]>([])
  const [settings, setSettings] = useState<Settings | null>(null)
  const [messages, setMessages] = useState<Message[]>([])
  const [msgTotal, setMsgTotal] = useState(0)
  const [error, setError] = useState('')
  const [flash, setFlash] = useState('')
  const [needToken, setNeedToken] = useState(false)
  const [secret, setSecret] = useState('')
  const [tokenInput, setTokenInput] = useState('')

  const notify = (msg: string) => {
    setFlash(msg)
    window.setTimeout(() => setFlash(''), 3500)
  }

  const load = useCallback(async () => {
    try {
      const [s, k, st, m] = await Promise.all([
        api<StatusResponse>('/api/status'),
        api<{ ok: boolean; keys: APIKey[] }>('/api/keys'),
        api<{ ok: boolean; settings: Settings }>('/api/settings'),
        api<{ ok: boolean; messages: Message[]; total: number }>('/api/messages?limit=50'),
      ])
      setStatus(s); setKeys(k.keys); setSettings(st.settings)
      setMessages(m.messages); setMsgTotal(m.total)
      setNeedToken(false); setError('')
    } catch (e) {
      if (e instanceof Unauthorized) setNeedToken(true)
      else setError(e instanceof Error ? e.message : String(e))
    }
  }, [])

  useEffect(() => { void load() }, [load])
  useEffect(() => {
    const t = window.setInterval(() => { if (tab === 'status' || tab === 'messages') void load() }, 15000)
    return () => window.clearInterval(t)
  }, [load, tab])

  if (needToken) {
    return (
      <div className="gate">
        <div className="gate-card">
          <h1>管理后台鉴权</h1>
          <p>该服务启用了 ADMIN_TOKEN，请输入管理令牌。</p>
          <input value={tokenInput} onChange={e => setTokenInput(e.target.value)}
            placeholder="ADMIN_TOKEN" type="password" />
          <button onClick={() => {
            localStorage.setItem('wn_admin_token', tokenInput.trim())
            void load()
          }}>进入后台</button>
        </div>
      </div>
    )
  }

  return (
    <div className="app">
      <aside className="sidebar">
        <div className="brand"><span className="logo">微</span><div><b>WeChat Notify</b><small>微信通知网关</small></div></div>
        <nav>
          {TABS.map(t => (
            <button key={t.id} className={tab === t.id ? 'active' : ''} onClick={() => setTab(t.id)}>
              <span className="ico">{t.icon}</span>{t.label}
            </button>
          ))}
        </nav>
        <div className="side-foot">
          <span className={status?.wechat.logged_in ? 'dot ok' : 'dot bad'} />
          {status?.wechat.logged_in ? '微信通道已连接' : '等待扫码登录'}
          <small>v{status?.version || '—'}</small>
        </div>
      </aside>

      <main>
        <header className="topbar">
          <h1>{TABS.find(t => t.id === tab)?.label}</h1>
          <div className="topbar-actions">
            <a className="gh-link" href="https://github.com/onewesong/wechat-notify" target="_blank" rel="noreferrer" title="GitHub 仓库" aria-label="GitHub 仓库">
              <svg viewBox="0 0 16 16" width="20" height="20" fill="currentColor" aria-hidden="true"><path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27s1.36.09 2 .27c1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8Z"/></svg>
            </a>
            <button className="ghost" onClick={() => void load()}>↻ 刷新</button>
          </div>
        </header>
        {error && <div className="alert">{error}</div>}
        {flash && <div className="toast">{flash}</div>}

        <div className="content">
          {tab === 'status' && <StatusPanel status={status} onRefresh={load} notify={notify} />}
          {tab === 'keys' && <KeysPanel keys={keys} settings={settings} onRefresh={load} notify={notify} onSecret={setSecret} />}
          {tab === 'test' && <TestPanel keys={keys} notify={notify} onRefresh={load} />}
          {tab === 'mcp' && <McpPanel settings={settings} notify={notify} />}
          {tab === 'messages' && <MessagesPanel messages={messages} total={msgTotal} keys={keys} onRefresh={load} notify={notify} />}
          {tab === 'settings' && <SettingsPanel settings={settings} onRefresh={load} notify={notify} />}
        </div>
      </main>

      {secret && (
        <div className="modal" onClick={() => setSecret('')}>
          <div className="modal-card" onClick={e => e.stopPropagation()}>
            <h2>新密钥（仅显示一次）</h2>
            <p>请立即复制保存，关闭后无法再次查看明文。</p>
            <code className="secret">{secret}</code>
            <div className="row">
              <button onClick={() => { void navigator.clipboard.writeText(secret); notify('已复制') }}>复制</button>
              <button className="ghost" onClick={() => setSecret('')}>关闭</button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}

function StatusPanel({ status, onRefresh, notify }: {
  status: StatusResponse | null
  onRefresh: () => Promise<void>
  notify: (s: string) => void
}) {
  const w = status?.wechat
  return (
    <div className="grid">
      <section className="card">
        <h2>微信连接</h2>
        <div className="kv">
          <span>登录状态</span><b className={w?.logged_in ? 'good' : 'warn'}>{w?.logged_in ? '已登录' : '未登录'}</b>
          <span>账号</span><b>{w?.account_id || '—'}</b>
          <span>用户</span><b>{w?.user_id || '—'}</b>
          <span>会话上下文</span><b>{w?.context_tokens ?? 0} 条</b>
          <span>最近保活</span><b>{w?.last_updates && !w.last_updates.startsWith('0001') ? w.last_updates.replace('T', ' ').slice(0, 19) : '—'}</b>
          <span>上次错误</span><b>{w?.last_error || '无'}</b>
        </div>
      </section>
      <section className="card">
        <h2>扫码登录</h2>
        {w?.logged_in ? (
          <div className="empty">微信通道已连接，无需扫码。<br />若会话超时，可点下方按钮重新生成二维码。</div>
        ) : (
          <img className="qr" src={`/login/qr.png?t=${Date.now()}`} alt="登录二维码" />
        )}
        <div className="row">
          <button onClick={async () => {
            await post('/api/login/refresh', {})
            notify('已重新生成二维码，请稍候刷新')
            window.setTimeout(() => void onRefresh(), 1200)
          }}>重新生成二维码</button>
          <button className="ghost" onClick={() => void onRefresh()}>刷新状态</button>
        </div>
        <p className="hint">二维码约 2 分钟过期，服务会自动换新；会话失效（errcode -14）时也会自动重新发起扫码。</p>
      </section>
      <section className="card wide">
        <h2>调用方式</h2>
        <p className="hint">兼容企业微信机器人 Webhook 格式，现有脚本只需更换域名与 key。</p>
        <pre>{`curl -X POST 'https://<webhook-host>/cgi-bin/webhook/send?key=<API_KEY>' \\
  -H 'Content-Type: application/json' \\
  -d '{"msgtype":"text","text":{"content":"服务器告警：磁盘 90%"}}'`}</pre>
        <p className="hint">响应：<code>{'{"errcode":0,"errmsg":"ok"}'}</code>；错误码 40001 无效 key、40003 参数错、45009 限流、50001 会话失效、50002 无会话上下文。</p>
      </section>
    </div>
  )
}

function PrefixInput({ value, onSave, notify }: {
  value: string
  onSave: (v: string) => Promise<void>
  notify: (s: string) => void
}) {
  const [draft, setDraft] = useState(value)
  const [saving, setSaving] = useState(false)
  useEffect(() => { setDraft(value) }, [value])
  const commit = async () => {
    if (draft === value || saving) return
    setSaving(true)
    try {
      await onSave(draft)
    } catch (e) {
      setDraft(value)
      notify(e instanceof Error ? `保存前缀失败：${e.message}` : '保存前缀失败')
    } finally {
      setSaving(false)
    }
  }
  return <input className="inline" value={draft} disabled={saving}
    onChange={e => setDraft(e.target.value)}
    onBlur={() => void commit()}
    onKeyDown={e => {
      if (e.key === 'Enter') { e.preventDefault(); e.currentTarget.blur() }
      if (e.key === 'Escape') { setDraft(value); e.currentTarget.blur() }
    }} />
}

function KeysPanel({ keys, settings, onRefresh, notify, onSecret }: {
  keys: APIKey[]
  settings: Settings | null
  onRefresh: () => Promise<void>
  notify: (s: string) => void
  onSecret: (s: string) => void
}) {
  const [form, setForm] = useState({ name: '', prefix: '', note: '', rate_limit: 10, record: true })
  const create = async () => {
    try {
      const r = await post<{ ok: boolean; secret: string }>('/api/keys', { ...form, rate_limit: Number(form.rate_limit) })
      onSecret(r.secret)
      setForm({ name: '', prefix: '', note: '', rate_limit: 10, record: true })
      await onRefresh(); notify('API Key 已创建')
    } catch (e) { notify(e instanceof Error ? e.message : '创建失败') }
  }
  const update = async (id: number, p: Partial<APIKey>) => {
    await patch(`/api/keys/${id}`, p); await onRefresh(); notify('已保存')
  }
  return (
    <div className="grid">
      <section className="card wide">
        <h2>新建 API Key</h2>
        <div className="form">
          <label>名称<input value={form.name} onChange={e => setForm({ ...form, name: e.target.value })} placeholder="如：服务器告警" /></label>
          <label>消息前缀<input value={form.prefix} onChange={e => setForm({ ...form, prefix: e.target.value })} placeholder="如：[告警] " /></label>
          <label>限流（次/分钟）<input type="number" value={form.rate_limit} onChange={e => setForm({ ...form, rate_limit: Number(e.target.value) })} /></label>
          <label>备注<input value={form.note} onChange={e => setForm({ ...form, note: e.target.value })} placeholder="可选" /></label>
          <label className="check"><input type="checkbox" checked={form.record} onChange={e => setForm({ ...form, record: e.target.checked })} /> 记录该 Key 的消息</label>
          <button onClick={() => void create()}>创建</button>
        </div>
        <p className="hint">默认限流 {settings?.default_rate_limit ?? 10} 次/分钟；前缀会自动拼在消息内容前（分隔符可在「设置」中配置）。</p>
      </section>
      <section className="card wide">
        <h2>密钥列表（{keys.length}）</h2>
        <div className="table-wrap">
          <table>
            <thead><tr><th>名称</th><th>Key</th><th>前缀</th><th>限流</th><th>记录</th><th>状态</th><th>最近使用</th><th>操作</th></tr></thead>
            <tbody>
              {keys.length === 0 && <tr><td colSpan={8} className="empty">暂无密钥，先在上方创建一个</td></tr>}
              {keys.map(k => (
                <tr key={k.id}>
                  <td><b>{k.name}</b>{k.note && <small>{k.note}</small>}</td>
                  <td><code>{k.key_hint}</code></td>
                  <td><PrefixInput value={k.prefix} notify={notify}
                    onSave={v => update(k.id, { prefix: v })} /></td>
                  <td>{k.rate_limit}/min</td>
                  <td><input type="checkbox" checked={k.record} onChange={e => void update(k.id, { record: e.target.checked })} /></td>
                  <td><button className={`pill ${k.enabled ? 'on' : ''}`} onClick={() => void update(k.id, { enabled: !k.enabled })}>{k.enabled ? '启用' : '停用'}</button></td>
                  <td>{k.last_used_at || '—'}</td>
                  <td className="ops">
                    <button className="link" onClick={async () => {
                      const r = await post<{ secret: string }>(`/api/keys/${k.id}/rotate`, {})
                      onSecret(r.secret); await onRefresh(); notify('密钥已轮换，旧密钥立即失效')
                    }}>轮换</button>
                    <button className="link danger" onClick={async () => {
                      if (!window.confirm(`删除「${k.name}」？使用该 Key 的调用将立即失效。`)) return
                      await del(`/api/keys/${k.id}`); await onRefresh(); notify('已删除')
                    }}>删除</button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  )
}

function TestPanel({ keys, notify, onRefresh }: {
  keys: APIKey[]
  notify: (s: string) => void
  onRefresh: () => Promise<void>
}) {
  const [keyID, setKeyID] = useState<number>(0)
  const [msgtype, setMsgtype] = useState<'text' | 'markdown' | 'image' | 'file' | 'video'>('text')
  const [text, setText] = useState('')
  const [mediaURL, setMediaURL] = useState('')
  const [mediaBase64, setMediaBase64] = useState('')
  const [fileName, setFileName] = useState('')
  const [md5, setMd5] = useState('')
  const [result, setResult] = useState('')
  useEffect(() => { if (!keyID && keys.length) setKeyID(keys[0].id) }, [keys, keyID])
  const isMedia = msgtype === 'image' || msgtype === 'file' || msgtype === 'video'
  const canSend = !!keyID && (isMedia ? !!(mediaURL.trim() || mediaBase64.trim()) : !!text.trim())
  const send = async () => {
    try {
      const payload: Record<string, unknown> = { key_id: keyID, msgtype }
      if (isMedia) {
        if (mediaURL.trim()) payload.media_url = mediaURL.trim()
        if (mediaBase64.trim()) payload.media_base64 = mediaBase64.trim()
        if (fileName.trim()) payload.file_name = fileName.trim()
        if (md5.trim()) payload.md5 = md5.trim()
      } else {
        payload.text = text
      }
      const r = await post<{ ok: boolean; errcode: number; errmsg: string; content: string }>('/api/test', payload)
      setResult(`${r.ok ? '✅' : '❌'} errcode=${r.errcode} errmsg=${r.errmsg}\n最终内容：${r.content}`)
      notify(r.ok ? '推送成功，请查看微信' : '推送失败，见结果')
      await onRefresh()
    } catch (e) { setResult(`❌ ${e instanceof Error ? e.message : '请求失败'}`) }
  }
  return (
    <section className="card wide">
      <h2>测试消息推送</h2>
      <p className="hint">使用所选 Key 的前缀与配置向当前微信会话发送消息；Markdown 默认原文发送，媒体支持图片（PNG/JPEG/GIF/WEBP）、文件与视频（MP4/MOV），上限 20 MiB，可用公网 URL 或 base64。</p>
      <div className="form">
        <label>使用 Key<select value={keyID} onChange={e => setKeyID(Number(e.target.value))}>
          {keys.map(k => <option key={k.id} value={k.id}>{k.name}（{k.key_hint}）</option>)}
        </select></label>
        <label>消息格式<select value={msgtype} onChange={e => setMsgtype(e.target.value as typeof msgtype)}>
          <option value="text">text（原样）</option>
          <option value="markdown">markdown（原生渲染）</option>
          <option value="image">image（图片）</option>
          <option value="file">file（文件）</option>
          <option value="video">video（视频）</option>
        </select></label>
        {isMedia ? <>
          <label className="full">公网 URL<input value={mediaURL} onChange={e => setMediaURL(e.target.value)} placeholder="https://example.com/photo.png（内网/回环地址会被拦截）" /></label>
          <label className="full">或 Base64（含 data: 前缀亦可）<textarea rows={3} value={mediaBase64} onChange={e => setMediaBase64(e.target.value)} placeholder="iVBORw0KGgo..." /></label>
          <label>文件名<input value={fileName} onChange={e => setFileName(e.target.value)} placeholder="可选，URL 自动推断" /></label>
          <label>MD5 校验<input value={md5} onChange={e => setMd5(e.target.value)} placeholder="可选，十六进制" /></label>
        </> : <label className="full">消息内容<textarea rows={4} value={text} onChange={e => setText(e.target.value)} placeholder={msgtype === 'markdown' ? '## 服务告警\n\n- **磁盘** 使用率 90%\n- [查看详情](https://example.com)' : '你好，这是一条测试消息'} /></label>}
        <button onClick={() => void send()} disabled={!canSend}>发送测试消息</button>
      </div>
      {result && <pre className="result">{result}</pre>}
    </section>
  )
}

function McpPanel({ settings, notify }: {
  settings: Settings | null
  notify: (s: string) => void
}) {
  const base = (settings?.webhook_public_url || 'https://<webhook-host>').replace(/\/$/, '')
  const config = `{
  "mcpServers": {
    "wechat-notify": {
      "url": "${base}/mcp",
      "headers": { "Authorization": "Bearer <API_KEY>" }
    }
  }
}`
  const listTools = `curl -s -X POST '${base}/mcp' \\
  -H 'Content-Type: application/json' \\
  -H 'Accept: application/json, text/event-stream' \\
  -H 'Authorization: Bearer <API_KEY>' \\
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'`
  return (
    <div className="grid">
      <section className="card wide">
        <h2>Streamable HTTP 端点</h2>
        <div className="kv">
          <span>MCP 端点</span><b><code>{base}/mcp</code></b>
          <span>传输协议</span><b>Streamable HTTP（无状态 JSON，不支持 SSE 流）</b>
          <span>协议版本</span><b>2025-06-18 / 2025-03-26</b>
          <span>鉴权方式</span><b>与 Webhook 相同的 API Key（Bearer / X-API-Key / ?key=）</b>
          <span>唯一工具</span><b><code>send_wechat_message</code></b>
        </div>
        <p className="hint">MCP 与 Webhook 共用 9479 端口。所有请求（含 initialize、tools/list）都必须携带有效且启用的 API Key；该 Key 决定消息前缀、限流与是否记录，等于把 MCP 会话绑定到同一身份。</p>
      </section>
      <section className="card wide">
        <h2>客户端配置</h2>
        <pre>{config}</pre>
        <div className="row">
          <button onClick={() => { void navigator.clipboard.writeText(config); notify('已复制 MCP 配置') }}>复制配置</button>
        </div>
        <p className="hint">也可用 <code>https://…/mcp?key=&lt;API_KEY&gt;</code> 或 <code>X-API-Key</code> 传 Key。浏览器类客户端需在 <code>MCP_ALLOWED_ORIGINS</code> 中登记 Origin。</p>
      </section>
      <section className="card wide">
        <h2>能力与边界</h2>
        <p>工具 <code>send_wechat_message</code> 参数：<code>msgtype</code>（text / markdown / image / file / video，默认 text）；文本用 <code>content</code>，媒体用 <code>media_url</code> 或 <code>media_base64</code>（可选 <code>file_name</code>、<code>md5</code>）。markdown 默认原文透传，由微信原生渲染。内部只转发到 <code>/cgi-bin/webhook/send</code>，返回企微风格 <code>{'{"errcode":0,"errmsg":"ok"}'}</code>。</p>
        <p className="hint">不提供 resources / prompts / logging，也不暴露任何管理 API（密钥增删、消息记录、设置修改均不可通过 MCP 调用）。</p>
        <pre>{listTools}</pre>
      </section>
    </div>
  )
}

function MessagesPanel({ messages, total, keys, onRefresh, notify }: {
  messages: Message[]
  total: number
  keys: APIKey[]
  onRefresh: () => Promise<void>
  notify: (s: string) => void
}) {
  const [filter, setFilter] = useState(0)
  const shown = filter ? messages.filter(m => m.key_id === filter) : messages
  return (
    <section className="card wide">
      <div className="row between">
        <h2>消息记录（{total}）</h2>
        <div className="row">
          <select value={filter} onChange={e => setFilter(Number(e.target.value))}>
            <option value={0}>全部 Key</option>
            {keys.map(k => <option key={k.id} value={k.id}>{k.name}</option>)}
          </select>
          <button className="ghost" onClick={() => void onRefresh()}>刷新</button>
          <button className="ghost danger" onClick={async () => {
            if (!window.confirm('清空全部消息记录？')) return
            await del('/api/messages'); await onRefresh(); notify('已清空')
          }}>清空</button>
        </div>
      </div>
      <div className="table-wrap">
        <table>
          <thead><tr><th>时间</th><th>Key</th><th>内容</th><th>结果</th><th>来源</th><th>耗时</th></tr></thead>
          <tbody>
            {shown.length === 0 && <tr><td colSpan={6} className="empty">暂无记录</td></tr>}
            {shown.map(m => (
              <tr key={m.id}>
                <td className="nowrap">{m.created_at}</td>
                <td>{m.key_name || `id=${m.key_id}`}</td>
                <td className="content">{m.content}</td>
                <td><span className={m.errcode === 0 ? 'good' : 'warn'}>{m.errcode === 0 ? '成功' : `失败 ${m.errcode}`}</span><small>{m.errmsg}</small></td>
                <td>{m.source_ip}</td>
                <td>{m.duration_ms}ms</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}

function SettingsPanel({ settings, onRefresh, notify }: {
  settings: Settings | null
  onRefresh: () => Promise<void>
  notify: (s: string) => void
}) {
  const [form, setForm] = useState<Settings | null>(settings)
  useEffect(() => setForm(settings), [settings])
  if (!form) return <div className="card">加载中…</div>
  const save = async () => {
    try {
      await patch('/api/settings', form)
      await onRefresh(); notify('设置已保存')
    } catch (e) { notify(e instanceof Error ? e.message : '保存失败') }
  }
  return (
    <div className="grid">
      <section className="card wide">
        <h2>消息记录与限流</h2>
        <div className="form">
          <label className="check"><input type="checkbox" checked={form.record_enabled} onChange={e => setForm({ ...form, record_enabled: e.target.checked })} /> 保留消息记录</label>
          <label>记录上限（0 = 不保留）<input type="number" value={form.max_records} onChange={e => setForm({ ...form, max_records: Number(e.target.value) })} /></label>
          <label>默认限流（次/分钟）<input type="number" value={form.default_rate_limit} onChange={e => setForm({ ...form, default_rate_limit: Number(e.target.value) })} /></label>
          <label>前缀分隔符<input value={form.prefix_separator} onChange={e => setForm({ ...form, prefix_separator: e.target.value })} placeholder="留空直接拼接，可填空格或换行" /></label>
          <label className="full">Webhook 公网地址（仅用于文档展示）<input value={form.webhook_public_url} onChange={e => setForm({ ...form, webhook_public_url: e.target.value })} placeholder="https://wx-hook.example.com" /></label>
          <label className="check full"><input type="checkbox" checked={form.markdown_render} onChange={e => setForm({ ...form, markdown_render: e.target.checked })} /> 服务端降级排版（把 # 标题、表格等压成纯文本；默认关闭，让微信原生渲染）</label>
          <button onClick={() => void save()}>保存设置</button>
        </div>
        <p className="hint">写入新记录时按上限裁剪旧数据；单个 Key 还可在「API Keys」页关闭记录。限流按 Key 独立计算（每分钟窗口）。微信原生渲染 Markdown 子集：加粗、行内代码、链接、列表、引用、代码块；# 标题不转字号。</p>
      </section>
      <section className="card wide">
        <h2>调用示例</h2>
        <pre>{`curl -X POST '${form.webhook_public_url || 'https://<webhook-host>'}/cgi-bin/webhook/send?key=<API_KEY>' \\
  -H 'Content-Type: application/json' \\
  -d '{"msgtype":"text","text":{"content":"Hello from wechat-notify"}}'

# Markdown（原文发送，微信原生渲染加粗/行内代码/链接/列表/引用）
curl -X POST '${form.webhook_public_url || 'https://<webhook-host>'}/cgi-bin/webhook/send?key=<API_KEY>' \\
  -H 'Content-Type: application/json' \\
  -d '{"msgtype":"markdown","markdown":{"content":"## 服务告警\\n\\n- **磁盘** 90%"}}'

# 图片（企微 base64 + 可选 md5，也支持 image.url）
curl -X POST '${form.webhook_public_url || 'https://<webhook-host>'}/cgi-bin/webhook/send?key=<API_KEY>' \\
  -H 'Content-Type: application/json' \\
  -d '{"msgtype":"image","image":{"base64":"<BASE64>","md5":"<MD5>"}}'

# 文件 / 视频（公网 URL，或 file.base64 / video.base64）
curl -X POST '${form.webhook_public_url || 'https://<webhook-host>'}/cgi-bin/webhook/send?key=<API_KEY>' \\
  -H 'Content-Type: application/json' \\
  -d '{"msgtype":"file","file":{"url":"https://example.com/report.pdf","file_name":"report.pdf"}}'`}</pre>
      </section>
    </div>
  )
}
