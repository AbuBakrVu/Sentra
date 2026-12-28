import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { api } from '../api.js'
import { Link } from '../App.jsx'
import './Terminal.css'

// Консоль устройства в отдельной вкладке. Соединение держит сервер Sentra,
// сюда по WebSocket приходит только текст. Пароль живёт до отправки.

const PROTO = { ssh: ['SSH', 22], telnet: ['Telnet', 23] }
const colors = {
  background: '#0F1113', foreground: '#E4E6E8', cursor: '#E4E6E8', cursorAccent: '#0F1113', selectionBackground: '#3D4B5C',
  black: '#1D2023', red: '#FF6B6E', green: '#46C97F', yellow: '#F5B83D', blue: '#6FA3FF', magenta: '#C792EA', cyan: '#4FC7CB', white: '#D5D8DB',
  brightBlack: '#7D848B', brightRed: '#FF9294', brightGreen: '#7BE0A5', brightYellow: '#FFD37A', brightBlue: '#9DC0FF', brightMagenta: '#DDB6F5', brightCyan: '#8ADFE2', brightWhite: '#FFFFFF',
}
const loginKey = (id) => `sentra.login.${id}`
function savedLogin(id) { try { return localStorage.getItem(loginKey(id)) || '' } catch { return '' } }
function rememberLogin(id, v) { try { localStorage.setItem(loginKey(id), v) } catch { /* приватный режим */ } }

export default function Terminal({ id }) {
  const [proto, setProto] = useState(() => (window.location.search.includes('telnet') ? 'telnet' : 'ssh'))
  const [port, setPort] = useState(String(PROTO[proto][1]))
  const [user, setUser] = useState(() => savedLogin(id))
  const [password, setPassword] = useState('')
  const [node, setNode] = useState(null)
  const [state, setState] = useState('form') // form, busy, ready, closed
  const [ask, setAsk] = useState(null) // вопрос устройства или Sentra
  const [answer, setAnswer] = useState('')
  const [error, setError] = useState('')
  const box = useRef(null)
  const live = useRef({})

  useEffect(() => {
    api.netmap().then((d) => {
      const n = d.map?.nodes.find((x) => x.id === id)
      if (!n) return setError('Этого устройства нет на карте.')
      setNode({ ip: n.ip, name: d.edits[id]?.name || n.name || n.ip })
    }).catch((e) => setError(e.message))
  }, [id])
  useEffect(() => { if (node) document.title = `${node.name}, ${PROTO[proto][0]} — Sentra` }, [node, proto])
  useEffect(() => () => live.current.stop?.(), [])
  useEffect(() => {
    if (state !== 'ready') return
    const warn = (e) => e.preventDefault()
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [state])

  // только когда консоль уже видна: скрытому элементу браузер фокус не даёт
  useLayoutEffect(() => { if (state === 'ready') { live.current.fit?.fit(); live.current.term?.focus() } }, [state])

  const say = (m) => live.current.ws?.send(JSON.stringify(m))

  function open(e) {
    e.preventDefault()
    live.current.stop?.()
    setError('')
    setAsk(null)
    setState('busy')
    if (proto === 'ssh') rememberLogin(id, user.trim())

    const term = new XTerm({ theme: colors, fontFamily: 'ui-monospace, "Cascadia Mono", Consolas, "DejaVu Sans Mono", Menlo, monospace', fontSize: 14, scrollback: 5000, cursorBlink: true })
    const fit = new FitAddon()
    term.loadAddon(fit)
    box.current.replaceChildren()
    term.open(box.current)
    fit.fit()
    const ws = new WebSocket(`${window.location.origin.replace(/^http/, 'ws')}/api/netmap/nodes/${encodeURIComponent(id)}/terminal`)
    ws.binaryType = 'arraybuffer'
    let ready = false
    let over = false
    const end = (text) => {
      if (over) return
      over = true
      setAsk(null)
      setError(text)
      setState(ready ? 'closed' : 'form')
      term.options.cursorBlink = false
      term.options.disableStdin = true
    }
    const first = { type: 'open', proto, port: Number(port), user: user.trim(), password, cols: term.cols, rows: term.rows }
    setPassword('')
    ws.onopen = () => ws.send(JSON.stringify(first))
    ws.onclose = () => end(ready ? 'Связь с сервером Sentra прервалась' : 'Сервер Sentra не открыл консоль. Если перед ним стоит прокси, он должен пропускать WebSocket.')
    ws.onmessage = (ev) => {
      if (typeof ev.data !== 'string') return term.write(new Uint8Array(ev.data))
      const m = JSON.parse(ev.data)
      if (m.type === 'ready') { ready = true; setAsk(null); setState('ready') }
      else if (m.type === 'hostkey' || m.type === 'prompt') { setAnswer(''); setAsk(m) }
      else if (m.type === 'error' || m.type === 'closed') end(m.text)
    }
    const enc = new TextEncoder()
    term.onData((d) => {
      if (ws.readyState !== WebSocket.OPEN) return
      const bytes = enc.encode(d)
      for (let i = 0; i < bytes.length; i += 32768) ws.send(bytes.slice(i, i + 32768)) // вставка бывает большой
    })
    term.onResize(({ cols, rows }) => { if (ready && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'resize', cols, rows })) })
    const watch = new ResizeObserver(() => { if (box.current?.offsetHeight) fit.fit() })
    watch.observe(box.current)
    live.current = { ws, term, fit, end: (text) => { end(text); ws.close() }, stop: () => { over = true; watch.disconnect(); ws.close(); term.dispose(); live.current = {} } }
  }

  const swap = (p) => { setProto(p); setPort(String(PROTO[p][1])); setError('') }
  const form = state === 'form' || state === 'busy'
  return (
    <div className="term">
      <header>
        <b>{node?.name || 'Консоль'}</b>
        {node && <span>{PROTO[proto][0]}, {node.ip}{Number(port) !== PROTO[proto][1] ? `:${port}` : ''}</span>}
        <span className="term-state" role="status">{state === 'ready' ? 'Подключено' : state === 'busy' ? 'Подключаемся…' : state === 'closed' ? 'Отключено' : ''}</span>
        {state === 'ready' && <button type="button" className="btn" onClick={() => live.current.end?.('Вы отключились')}>Отключиться</button>}
        {state === 'closed' && <button type="button" className="btn" onClick={() => { live.current.stop?.(); setState('form'); setError('') }}>Подключиться снова</button>}
        <Link to="/map" className="btn">К карте</Link>
      </header>
      {state === 'closed' && error && <p className="banner warning" role="alert">{error}</p>}
      <div className="term-box" ref={box} hidden={form} />
      {form && <main>
        {ask?.type === 'hostkey' ? <section className="card">
          <h1>{ask.changed ? 'Ключ устройства изменился' : 'Первое подключение по SSH'}</h1>
          <p>{ask.changed
            ? 'Раньше по этому адресу отвечало устройство с другим ключом. Так бывает после переустановки, сброса или замены. Если ничего такого не делали, не продолжайте: ваш пароль может перехватить посторонний.'
            : 'Sentra ещё не подключалась к этому устройству и запомнит его ключ. Если ключ потом изменится, она предупредит.'}</p>
          <p className="term-key">{ask.key.type}<br />{ask.key.fingerprint}</p>
          <div className="row-actions">
            <button type="button" className={ask.changed ? 'btn danger-btn' : 'btn primary'} autoFocus={!ask.changed} onClick={() => { say({ type: 'trust', ok: true }); setAsk(null) }}>{ask.changed ? 'Доверять новому ключу' : 'Доверять и продолжить'}</button>
            <button type="button" className="btn" autoFocus={ask.changed} onClick={() => say({ type: 'trust' })}>Отмена</button>
          </div>
        </section> : ask ? <form className="card form" onSubmit={(e) => { e.preventDefault(); say({ type: 'answer', text: answer }); setAsk(null) }}>
          <h1>Устройство спрашивает</h1>
          <label><span>{ask.text || 'Ответ'}</span><input autoFocus type={ask.echo ? 'text' : 'password'} value={answer} autoComplete="one-time-code" onChange={(e) => setAnswer(e.target.value)} /></label>
          <button className="btn primary" type="submit">Ответить</button>
        </form> : <form className="card form" onSubmit={open}>
          <h1>Подключение к {node?.name || 'устройству'}</h1>
          <div className="toolbar" role="group" aria-label="Способ">
            {Object.entries(PROTO).map(([k, [t]]) => <button key={k} type="button" className={proto === k ? 'seg active' : 'seg'} aria-pressed={proto === k} onClick={() => swap(k)}>{t}</button>)}
          </div>
          {proto === 'ssh' && <>
            <label><span>Логин на устройстве</span><input value={user} required autoFocus={!user} autoComplete="off" autoCapitalize="none" spellCheck={false} onChange={(e) => setUser(e.target.value)} /></label>
            <label><span>Пароль</span><input type="password" value={password} autoFocus={!!user} autoComplete="off" onChange={(e) => setPassword(e.target.value)} /></label>
          </>}
          <label><span>Порт</span><input className="term-port" type="number" min="1" max="65535" required value={port} onChange={(e) => setPort(e.target.value)} /></label>
          <p className="muted small">{proto === 'ssh' ? 'Пароль Sentra не сохраняет.' : 'Логин и пароль спросит само устройство. Telnet передаёт их по сети открытым текстом: если устройство умеет SSH, выберите его.'}</p>
          {error && <p className="banner critical" role="alert">{error}</p>}
          <button className="btn primary" type="submit" disabled={state === 'busy' || !node}>{state === 'busy' ? 'Подключаемся…' : 'Подключиться'}</button>
        </form>}
      </main>}
    </div>
  )
}
