import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { api } from '../api.js'
import { Link } from '../App.jsx'
import Icon from '../Icons.jsx'
import { ago, plural, statusText } from '../format.js'
import { when } from './Problems.jsx'
import { autoLayout, buildTree } from './netmapLayout.js'
import './NetMap.css'

export const TYPES = {
  router: 'Маршрутизатор', firewall: 'Межсетевой экран', switch: 'Коммутатор', ap: 'Точка доступа',
  hypervisor: 'Узел виртуализации', server: 'Сервер', vm: 'Виртуальная машина', nas: 'Хранилище (NAS)',
  pc: 'Компьютер', printer: 'Принтер', camera: 'Камера или регистратор', phone: 'IP-телефон', unknown: 'Не определено',
}
const typeName = (t) => TYPES[t] || { hub: 'Коммутатор без управления', net: 'Сеть' }[t] || t

const glyph = {
  router: <><circle cx="12" cy="12" r="8.5" /><path d="M12 10.5V5.8M10 7.6l2-2 2 2M12 13.5v4.7M10 16.4l2 2 2-2M5.6 12h3.9M7.6 10l2 2-2 2M18.4 12h-3.9M16.4 10l-2 2 2 2" /></>,
  firewall: <><rect x="3.5" y="5" width="17" height="14" rx="1.8" /><path d="M3.5 9.7h17M3.5 14.3h17M9 5v4.7M15 5v4.7M12 9.7v4.6M7 9.7v4.6M17 9.7v4.6M9 14.3V19M15 14.3V19" /></>,
  switch: <><rect x="2.5" y="8" width="19" height="8" rx="1.8" /><path d="M6 12.6v-1.2M9 12.6v-1.2M12 12.6v-1.2M15 12.6v-1.2M18 12.6v-1.2" /></>,
  hub: <><rect x="2.5" y="8" width="19" height="8" rx="1.8" strokeDasharray="2.5 2.5" /><path d="M8 12h.01M12 12h.01M16 12h.01" /></>,
  ap: <><path d="M4 10.5a11.5 11.5 0 0 1 16 0M7 13.7a7.2 7.2 0 0 1 10 0M9.8 16.7a3.2 3.2 0 0 1 4.4 0M12 19.4h.01" /></>,
  hypervisor: <><path d="m12 3.5 8.5 4.5-8.5 4.5L3.5 8 12 3.5ZM3.5 12l8.5 4.5 8.5-4.5M3.5 16l8.5 4.5 8.5-4.5" /></>,
  server: <><rect x="3.5" y="4" width="17" height="6.5" rx="1.8" /><rect x="3.5" y="13.5" width="17" height="6.5" rx="1.8" /><path d="M7 7.2h.01M7 16.7h.01M11 7.2h6M11 16.7h6" /></>,
  vm: <><rect x="4" y="4" width="16" height="16" rx="2.5" strokeDasharray="3 2.4" /><path d="M8.5 9.2 12 7.4l3.5 1.8v4.3L12 15.6l-3.5-2.1ZM8.5 9.2 12 11l3.5-1.8M12 11v4.6" /></>,
  nas: <><rect x="5" y="3.5" width="14" height="17" rx="2" /><path d="M8.5 7h7M8.5 10.5h7M8.5 14h7M12 17.4h.01" /></>,
  pc: <><rect x="3" y="4.5" width="18" height="11.5" rx="1.8" /><path d="M9 20h6M12 16v4" /></>,
  printer: <><path d="M7 9V4h10v5M7 17H4.8A1.3 1.3 0 0 1 3.5 15.700V10.300A1.3 1.3 0 0 1 4.8 9h14.400a1.3 1.3 0 0 1 1.3 1.300v5.400a1.3 1.3 0 0 1-1.3 1.300H17M7 14h10v6H7Z" /></>,
  camera: <><rect x="3" y="7" width="12.5" height="10" rx="1.8" /><path d="m15.5 11 5.5-3v8l-5.5-3" /></>,
  phone: <><path d="M6.5 3.8 9.2 4l1.3 4-2 1.700a12 12 0 0 0 5.8 5.800l1.7-2 4 1.3.2 2.700a2 2 0 0 1-2 2.200A15 15 0 0 1 4.3 5.800a2 2 0 0 1 2.2-2Z" /></>,
  net: <path d="M7 18.500a4 4 0 0 1-.6-8A5.8 5.8 0 0 1 17.6 9.6 4.5 4.5 0 0 1 17 18.500Z" />,
  unknown: <><circle cx="12" cy="12" r="8.5" /><path d="M9.7 9.700a2.4 2.4 0 1 1 3.5 2.100c-.8.4-1.2.9-1.2 1.700M12 16.600h.01" /></>,
}

function Glyph({ type, size = 24, ...rest }) {
  return <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" {...rest}>{glyph[type] || glyph.unknown}</svg>
}

const portNames = { 22: 'SSH', 80: 'HTTP', 443: 'HTTPS', 445: 'Общие папки', 3389: 'RDP', 1433: 'MS SQL', 1541: '1С', 5432: 'PostgreSQL', 8006: 'Proxmox', 8007: 'Proxmox Backup', 8291: 'WinBox', 9100: 'Печать', 554: 'RTSP', 5060: 'SIP', 902: 'VMware' }
const virtual = (n) => n.type === 'hub' || n.type === 'net'
const cut = (s, n) => (s.length > n ? s.slice(0, n - 1) + '…' : s)
const devWord = (n) => plural(n, 'устройство', 'устройства', 'устройств')

export default function NetMap({ canManage }) {
  const [data, setData] = useState(null)
  const [hosts, setHosts] = useState([])
  const [error, setError] = useState('')
  const [form, setForm] = useState(false)
  const [view, setView] = useState('map')
  const [query, setQuery] = useState('')
  const [ends, setEnds] = useState(true)
  const [only, setOnly] = useState('') // в списке: fresh — новые, gone — не найденные
  const [sel, setSel] = useState(null)

  const load = useCallback(() => api.netmap().then((d) => { setData(d); setError('') }).catch((e) => setError(e.message)), [])
  useEffect(() => { load() }, [load])

  const running = !!data?.scan.running
  useEffect(() => {
    if (!running) return
    const t = setInterval(load, 1500)
    return () => clearInterval(t)
  }, [running, load])

  const loadHosts = useCallback(() => api.hosts().then(setHosts).catch(() => {}), [])
  useEffect(() => {
    loadHosts()
    const t = setInterval(loadHosts, 30000)
    return () => clearInterval(t)
  }, [loadHosts])

  // результаты сканирования + правки человека + текущее состояние из мониторинга
  const nodes = useMemo(() => {
    if (!data?.map) return []
    const byId = new Map(hosts.map((h) => [h.id, h]))
    const byAddr = new Map(hosts.filter((h) => h.kind === 'ping' || h.kind === 'snmp').map((h) => [String(h.meta?.addr || '').split(':')[0], h]))
    return data.map.nodes.map((n) => {
      const e = data.edits[n.id] || {}
      const host = byId.get(n.host_id) || byAddr.get(n.ip)
      return {
        ...n, host, type: e.type || n.type, name: e.name || (host && host.name !== n.ip && host.name) || n.name || n.ip || n.mac || 'Без имени',
        tone: host ? host.status : n.state, fresh: n.appeared > 0 && data.map.scanned - n.appeared < 7 * 86400, gone: n.state === 'gone',
      }
    })
  }, [data, hosts])
  const real = nodes.filter((n) => !virtual(n))
  const selected = nodes.find((n) => n.id === sel)

  const saveEdits = useCallback(async (patch) => {
    // правка хранится целиком, поэтому дополняем прежнюю
    const body = Object.fromEntries(Object.entries(patch).map(([id, p]) => [id, { ...data.edits[id], ...p }]))
    setData((d) => ({ ...d, edits: { ...d.edits, ...body } }))
    try {
      const edits = await api.netmapEdit(body)
      setData((d) => ({ ...d, edits }))
    } catch (e) { setError(e.message); load() }
  }, [data, load])

  if (!data) return error ? <p className="banner critical" role="alert">{error}</p> : <p className="muted">Загрузка…</p>
  const map = data.map
  const showForm = canManage && !running && (form || !map)
  const fresh = real.filter((n) => n.fresh).length
  const gone = real.filter((n) => n.gone).length
  const showOnly = (kind) => { setOnly(kind); setQuery(''); setView('list') }

  return (
    <div className="nm">
      <div className="nm-head">
        <div>
          <h1 className="headline">Карта сети</h1>
          {map && <p className="muted nm-sum">
            {real.length} {devWord(real.length)}, в мониторинге {real.filter((n) => n.host).length}
            {fresh > 0 && <>, <button type="button" className="link-btn" onClick={() => showOnly('fresh')}>новых за неделю {fresh}</button></>}
            {gone > 0 && <>, <button type="button" className="link-btn" onClick={() => showOnly('gone')}>не найдено {gone}</button></>}.
            {' '}Просканировано {ago(map.scanned)}: {map.networks.length > 4 ? `${map.networks.length} ${plural(map.networks.length, 'сеть', 'сети', 'сетей')}` : map.networks.join(', ')}
            {data.next && !running ? `. Следующее сканирование ${soon(data.next)}` : ''}
            {canManage && !running && !form && <>. <button type="button" className="link-btn" onClick={() => setForm(true)}>{data.next ? 'Изменить расписание' : 'Настроить расписание'}</button></>}
          </p>}
        </div>
        {map && <div className="nm-tools">
          <label className="sr-only" htmlFor="nm-q">Найти на карте</label>
          <input id="nm-q" className="nm-q" value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Имя, IP или MAC" autoComplete="off" />
          <div className="toolbar" role="group" aria-label="Вид">
            {[['map', 'Карта'], ['list', 'Список']].map(([k, t]) => <button key={k} type="button" className={view === k ? 'seg active' : 'seg'} aria-pressed={view === k} onClick={() => { setView(k); setOnly('') }}>{t}</button>)}
          </div>
          {canManage && !running && <button type="button" className="btn primary" aria-expanded={showForm} onClick={() => setForm((v) => !v)}>{showForm ? 'Закрыть' : 'Сканировать заново'}</button>}
        </div>}
      </div>

      {error && <p className="banner critical" role="alert">{error}</p>}
      {data.scan.error && !running && <p className="banner warning" role="status">{data.scan.error}</p>}
      {running && <Running scan={data.scan} canManage={canManage} stop={() => api.netmapStop().then(load).catch((e) => setError(e.message))} />}
      {showForm && <ScanForm data={data} first={!map} reload={load} started={() => { setForm(false); setSel(null); load() }} />}
      {!map && !running && !canManage && <p className="muted">Карты пока нет: её создаёт инженер или администратор.</p>}

      {map && view === 'map' && (
        <Canvas nodes={nodes} links={map.links} edits={data.edits} query={query} ends={ends} setEnds={setEnds} sel={sel} setSel={setSel}
          scanned={map.scanned} canManage={canManage} saveEdits={saveEdits}
          reset={() => api.netmapReset().then((edits) => setData((d) => ({ ...d, edits }))).catch((e) => setError(e.message))}>
          {selected && <Panel key={selected.id} node={selected} nodes={nodes} links={map.links} edit={data.edits[selected.id]} canManage={canManage}
            close={() => setSel(null)} pick={setSel} save={(p) => saveEdits({ [selected.id]: p })} added={loadHosts}
            remove={() => api.netmapRemove(selected.id).then(() => { setSel(null); load() })} />}
        </Canvas>
      )}
      {map && view === 'list' && <List nodes={real} all={nodes} links={map.links} query={query} only={only} showAll={() => setOnly('')} show={(id) => { setSel(id); setView('map') }} />}
    </div>
  )
}

// «завтра в 11:00»
function soon(unix) {
  const d = new Date(unix * 1000)
  const time = d.toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit' })
  const days = Math.round((new Date(d).setHours(0, 0, 0, 0) - new Date().setHours(0, 0, 0, 0)) / 86400000)
  if (days < 2) return `${days === 0 ? 'сегодня' : 'завтра'} в ${time}`
  return `${d.toLocaleDateString('ru-RU', { day: 'numeric', month: 'long' })} в ${time}`
}

const stages = { ping: 'Ищем устройства', identify: 'Узнаём имена и открытые порты', snmp: 'Опрашиваем по SNMP и читаем соседей', build: 'Строим карту' }

function Running({ scan, stop, canManage }) {
  const pct = scan.total ? Math.round(100 * scan.done / scan.total) : 0
  return (
    <section className="card nm-run" aria-live="polite">
      <div>
        <b>{stages[scan.stage] || 'Сканирование'}</b>
        <span className="muted">{scan.total > 0 && `${scan.done} из ${scan.total}`}</span>
        {canManage && <button type="button" className="btn" onClick={stop}>Остановить</button>}
      </div>
      <progress max="100" value={pct} aria-label={stages[scan.stage]} />
    </section>
  )
}

const MAX_ADDRS = 16384
const sizeOf = (net) => { const bits = Number(net.split('/')[1] ?? 32); return bits >= 0 && bits <= 32 ? 2 ** (32 - bits) : 0 }

// Спрашивает у шлюза по SNMP, какие подсети у него есть.
function FindNetworks({ list, add, community, hint }) {
  const [addr, setAddr] = useState('')
  const [found, setFound] = useState(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function find() {
    if (busy) return
    setBusy(true)
    setError('')
    try { setFound((await api.netmapNetworks(addr.trim(), community)).networks) } catch (e) { setError(e.message); setFound(null) }
    setBusy(false)
  }
  const show = found || hint
  const rest = show.filter((n) => !n.too_big && !list.includes(n.network))
  return (
    <fieldset className="nm-find">
      <legend>Найти сети автоматически</legend>
      <p className="muted small">Sentra спросит у шлюза по SNMP, какие подсети у него есть. Если шлюз уже подключён к Sentra по SNMP, адрес можно не указывать.</p>
      <div>
        <input value={addr} aria-label="Адрес шлюза" placeholder="Адрес шлюза, например 192.168.1.1" autoComplete="off" spellCheck={false}
          onChange={(e) => setAddr(e.target.value)} onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); find() } }} />
        <button type="button" className="btn" disabled={busy} onClick={find}>{busy ? 'Спрашиваем…' : 'Найти сети'}</button>
        {rest.length > 1 && <button type="button" className="btn" onClick={() => add(rest.map((n) => n.network))}>Добавить все ({rest.length})</button>}
      </div>
      {error && <p className="banner critical" role="alert">{error}</p>}
      {found?.length === 0 && <p className="muted small">Шлюз ответил, но внутренних сетей не назвал.</p>}
      {!found && hint.length > 0 && <p className="small">При прошлом сканировании маршрутизаторы назвали сети, которых нет на карте:</p>}
      {show.length > 0 && <ul>{show.map((n) => {
        const has = list.includes(n.network)
        return <li key={n.network}><b>{n.network}</b>
          <span className="muted small">{n.iface ? `${n.from}, ${n.iface}` : `маршрут на ${n.from}`}{n.too_big && '. Крупнее /20: впишите нужную часть вручную'}</span>
          {!n.too_big && <button type="button" className="link-btn" disabled={has} onClick={() => add([n.network])}>{has ? 'добавлена' : 'добавить'}</button>}</li>
      })}</ul>}
    </fieldset>
  )
}

const WEEK = [['Пн', 'понедельник'], ['Вт', 'вторник'], ['Ср', 'среда'], ['Чт', 'четверг'], ['Пт', 'пятница'], ['Сб', 'суббота'], ['Вс', 'воскресенье']]
const UNITS = { hour: ['час', 'часа', 'часов', 720], day: ['день', 'дня', 'дней', 365], week: ['неделю', 'недели', 'недель', 52], month: ['месяц', 'месяца', 'месяцев', 12] }
const hhmm = (m) => `${String(Math.floor(m / 60)).padStart(2, '0')}:${String(m % 60).padStart(2, '0')}`

function Schedule({ cfg, next, reload }) {
  const saved = cfg.schedule || {}
  const [mode, setMode] = useState(saved.mode || '')
  const [every, setEvery] = useState(String(saved.every || 1))
  const [unit, setUnit] = useState(saved.unit || 'day')
  const [days, setDays] = useState(saved.days || [1])
  const [time, setTime] = useState(hhmm(saved.mode ? saved.minute : 660))
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [done, setDone] = useState(false)

  const [h, m] = time.split(':').map(Number)
  const n = Number(every)
  const hourly = mode === 'interval' && unit === 'hour'
  const body = mode === '' ? { mode } : mode === 'interval'
    ? { mode, every: n, unit, minute: hourly ? 0 : h * 60 + m }
    : { mode, days: [...days].sort(), minute: h * 60 + m }
  const same = mode === (saved.mode || '') && (mode === '' || (body.minute === saved.minute && (mode === 'interval'
    ? n === saved.every && unit === saved.unit : body.days.join() === (saved.days || []).join())))
  const valid = mode === '' || ((hourly || time) && (mode === 'interval' ? Number.isInteger(n) && n >= 1 && n <= UNITS[unit][3] : days.length > 0))
  const change = (set) => (v) => { set(v); setDone(false); setError('') }
  // часы сервера могут идти по другому поясу, чем у браузера
  const drift = cfg.server_time && Math.abs(new Date(cfg.server_time) - Date.now()) > 5 * 60000

  async function save(e) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try { await api.netmapSchedule(body); await reload(); setDone(true) } catch (err) { setError(err.message) }
    setBusy(false)
  }
  return (
    <form className="card nm-sched" onSubmit={save} aria-labelledby="nm-sched-h">
      <b id="nm-sched-h">Обновлять карту</b>
      <div className="toolbar" role="group" aria-label="Как обновлять">
        {[['', 'Только вручную'], ['interval', 'Через промежуток'], ['weekdays', 'По дням недели']].map(([k, t]) => (
          <button key={k} type="button" className={mode === k ? 'seg active' : 'seg'} aria-pressed={mode === k} onClick={() => change(setMode)(k)}>{t}</button>))}
      </div>
      {mode === 'interval' && <div className="nm-when">
        <label htmlFor="nm-every">{plural(n || 1, unit === 'week' ? 'Каждую' : 'Каждый', 'Каждые', 'Каждые')}</label>
        <input id="nm-every" type="number" min="1" max={UNITS[unit][3]} step="1" value={every} onChange={(e) => change(setEvery)(e.target.value)} />
        <select aria-label="Единица" value={unit} onChange={(e) => change(setUnit)(e.target.value)}>
          {Object.entries(UNITS).map(([k, u]) => <option key={k} value={k}>{plural(n || 1, u[0], u[1], u[2])}</option>)}</select>
        {!hourly && <label>в <input type="time" required value={time} onChange={(e) => change(setTime)(e.target.value)} /></label>}
      </div>}
      {mode === 'weekdays' && <div className="nm-when">
        <div className="nm-days" role="group" aria-label="Дни недели">
          {WEEK.map(([t, full], i) => { const on = days.includes(i + 1); return (
            <button key={t} type="button" aria-label={full} aria-pressed={on} className={on ? 'on' : ''}
              onClick={() => change(setDays)(on ? days.filter((d) => d !== i + 1) : [...days, i + 1])}>{t}</button>) })}</div>
        <label>в <input type="time" required value={time} onChange={(e) => change(setTime)(e.target.value)} /></label>
      </div>}
      {mode === 'weekdays' && days.length === 0 && <p className="muted small">Выберите хотя бы один день.</p>}
      {mode !== '' && !hourly && drift && <p className="muted small">Время указывается по часам сервера, сейчас на нём {cfg.server_time.slice(11)}.</p>}
      {mode !== '' && <p className="muted small">Сети и доступ берутся из последнего запуска. Удобнее рабочее время: компьютеры, выключенные при сканировании, попадут в «не найдено».</p>}
      <div className="nm-when">
        <button type="submit" className="btn primary" disabled={busy || same || !valid}>{busy ? 'Сохраняем…' : 'Сохранить расписание'}</button>
        <span className="muted" role="status">{same && next ? `${done ? 'Сохранено. ' : ''}Следующее сканирование ${soon(next)}` : same && done ? 'Сохранено. Карта обновляется только вручную' : ''}</span>
      </div>
      {error && <p className="banner critical" role="alert">{error}</p>}
    </form>
  )
}

function ScanForm({ data, first, started, reload }) {
  const cfg = data.config || {}
  const suggest = data.suggest || []
  const [nets, setNets] = useState(() => (cfg.networks?.length ? cfg.networks : suggest.slice(0, 1)).join('\n'))
  const [community, setCommunity] = useState('')
  const [forget, setForget] = useState(false)
  const [useSaved, setUseSaved] = useState(!!cfg.use_saved)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const list = nets.split(/[\s,;]+/).filter(Boolean)
  const more = suggest.filter((s) => !list.includes(s))
  const total = list.reduce((sum, n) => sum + sizeOf(n), 0)
  const add = (items) => setNets((v) => [...new Set([...v.split(/[\s,;]+/).filter(Boolean), ...items])].join('\n'))

  async function submit(e) {
    e.preventDefault()
    setBusy(true)
    setError('')
    const body = { networks: list, use_saved: useSaved }
    if (community.trim() || forget || !cfg.has_community) body.community = community.trim()
    try { await api.netmapScan(body); started() } catch (err) { setError(err.message); setBusy(false) }
  }

  return (<>
    <form className="card nm-form" onSubmit={submit}>
      {first && <p className="nm-lead">Sentra обойдёт указанные сети, найдёт устройства и нарисует, что к чему подключено. Сеть /24 занимает одну-две минуты.</p>}
      <div className="nm-fields">
        <label>Какие сети сканировать
          <textarea rows={3} value={nets} onChange={(e) => setNets(e.target.value)} required placeholder={'192.168.1.0/24\n192.168.2.0/24'} spellCheck={false} />
          <small className={total > MAX_ADDRS ? 'nm-over' : 'muted'}>По одной в строке. {total > 0 ? `Адресов выбрано: ${total.toLocaleString('ru-RU')}, предел ${MAX_ADDRS.toLocaleString('ru-RU')}.` : `Всего до ${MAX_ADDRS.toLocaleString('ru-RU')} адресов.`}</small>
        </label>
        <label>SNMP Community коммутаторов
          <input value={community} onChange={(e) => { setCommunity(e.target.value); setForget(false) }} autoComplete="off" spellCheck={false}
            placeholder={forget ? 'Будет удалён' : cfg.has_community ? 'Сохранён, оставьте пустым' : 'Например, public'} />
          <small className="muted">По SNMP коммутаторы сообщают, какое устройство на каком порту. Без него карта покажет только список устройств по сетям.
            {cfg.has_community && !forget && <> <button type="button" className="link-btn" onClick={() => { setCommunity(''); setForget(true) }}>Удалить сохранённый</button></>}</small>
        </label>
      </div>
      {more.length > 0 && <p className="nm-suggest"><span className="muted">Здесь уже есть ваши устройства:</span>
        {more.map((s) => <button key={s} type="button" className="btn" onClick={() => add([s])}>+ {s}</button>)}</p>}
      <FindNetworks list={list} add={add} community={community.trim()} hint={data.map?.others || []} />
      <label className="nm-check"><input type="checkbox" checked={useSaved} onChange={(e) => setUseSaved(e.target.checked)} />
        <span>Пробовать на всех адресах доступы SNMP уже подключённых устройств<small className="muted">Включайте только в своей сети: доступ увидит каждое устройство, которому его предложат.</small></span></label>
      {error && <p className="banner critical" role="alert">{error}</p>}
      <button className="btn primary" type="submit" disabled={busy || list.length === 0}>{busy ? 'Запускаем…' : 'Начать сканирование'}</button>
    </form>
    {!first && <Schedule cfg={cfg} next={data.next} reload={reload} />}
  </>)
}

// Линия вниз от родителя: по оси, затем вбок над рядом и к устройству.
function linkPath(p, c) {
  if (c.y - p.y < 70) return `M${p.x},${p.y}L${c.x},${c.y}`
  return `M${p.x},${p.y}V${c.y - 44}H${c.x}V${c.y}`
}

function Canvas({ nodes, links, edits, query, ends, setEnds, sel, setSel, scanned, canManage, saveEdits, reset, children }) {
  const box = useRef(null)
  const [cam, setCam] = useState({ x: 0, y: 0, k: 1 })
  const [drag, setDrag] = useState(null) // {id, x, y} — перетаскиваемое устройство
  const act = useRef({ pts: new Map() })

  const degree = useMemo(() => {
    const d = {}
    for (const l of links) { d[l.a] = (d[l.a] || 0) + 1; d[l.b] = (d[l.b] || 0) + 1 }
    return d
  }, [links])
  const infra = useCallback((n) => ['router', 'firewall', 'switch', 'ap', 'net', 'hub', 'hypervisor'].includes(n.type) || degree[n.id] > 1, [degree])
  const shown = useMemo(() => (ends ? nodes : nodes.filter(infra)), [nodes, ends, infra])
  const ids = useMemo(() => new Set(shown.map((n) => n.id)), [shown])
  const lines = useMemo(() => links.filter((l) => ids.has(l.a) && ids.has(l.b)), [links, ids])
  const [aspect, setAspect] = useState(1.8)
  useLayoutEffect(() => { const r = box.current.getBoundingClientRect(); setAspect(r.width / r.height) }, [])
  const auto = useMemo(() => autoLayout(shown, lines, aspect), [shown, lines, aspect])
  const pos = useMemo(() => {
    const out = {}
    for (const n of shown) {
      const e = edits[n.id]
      out[n.id] = drag?.id === n.id ? drag : e?.x != null && ends ? { x: e.x, y: e.y } : auto[n.id]
    }
    return out
  }, [shown, edits, auto, drag, ends])
  const moved = Object.values(edits).some((e) => e.x != null)

  const fit = useCallback(() => {
    const r = box.current?.getBoundingClientRect()
    const p = Object.values(pos)
    if (!r || !p.length) return
    const x0 = Math.min(...p.map((v) => v.x)) - 80, x1 = Math.max(...p.map((v) => v.x)) + 80
    const y0 = Math.min(...p.map((v) => v.y)) - 50, y1 = Math.max(...p.map((v) => v.y)) + 80
    const top = 30, h = r.height - top - 64 // сверху подписи линий, снизу кнопки
    const k = Math.min(1.15, r.width / (x1 - x0), h / (y1 - y0))
    setCam({ k, x: r.width / 2 - k * (x0 + x1) / 2, y: k * (y1 - y0) < h * 0.7 ? top + 10 - k * y0 : top + h / 2 - k * (y0 + y1) / 2 })
  }, [pos])
  const fitRef = useRef(fit)
  fitRef.current = fit
  useLayoutEffect(() => { fitRef.current() }, [scanned, ends, aspect])

  const zoom = useCallback((f, cx, cy) => setCam((c) => {
    const r = box.current.getBoundingClientRect()
    const px = cx ?? r.width / 2, py = cy ?? r.height / 2
    const k = Math.min(2.5, Math.max(0.08, c.k * f))
    return { k, x: px - (px - c.x) * k / c.k, y: py - (py - c.y) * k / c.k }
  }), [])
  useEffect(() => {
    const el = box.current
    const wheel = (e) => {
      if (e.target.closest('.nm-panel')) return
      e.preventDefault()
      const r = el.getBoundingClientRect()
      zoom(Math.exp(-e.deltaY * (e.ctrlKey ? 0.01 : 0.0015)), e.clientX - r.left, e.clientY - r.top)
    }
    el.addEventListener('wheel', wheel, { passive: false })
    return () => el.removeEventListener('wheel', wheel)
  }, [zoom])

  // поиск: подсвечиваем и показываем первое совпадение
  const q = query.trim().toLowerCase()
  const hit = useCallback((n) => [n.name, n.ip, n.mac, n.descr, ...(n.ips || [])].some((v) => v && v.toLowerCase().includes(q)), [q])
  const centre = useCallback((id) => {
    const p = pos[id]
    const r = box.current?.getBoundingClientRect()
    if (p && r) setCam((c) => { const k = Math.max(c.k, 0.8); return { k, x: r.width / 2 - k * p.x, y: r.height / 2 - k * p.y } })
  }, [pos])
  const centreRef = useRef(centre)
  centreRef.current = centre
  useEffect(() => {
    if (!q) return
    const f = shown.find(hit)
    if (f) centreRef.current(f.id)
  }, [q, hit, shown])
  useEffect(() => { if (sel) centreRef.current(sel) }, []) // eslint-disable-line -- пришли из списка

  const down = (e, id) => {
    if (e.button > 0) return
    e.stopPropagation()
    box.current.setPointerCapture(e.pointerId)
    const a = act.current
    a.pts.set(e.pointerId, { x: e.clientX, y: e.clientY })
    a.start = { x: e.clientX, y: e.clientY }
    a.id = a.pts.size === 1 ? id : undefined
    a.moved = a.pts.size > 1
  }
  const move = (e) => {
    const a = act.current
    const p = a.pts.get(e.pointerId)
    if (!p) return
    const dx = e.clientX - p.x, dy = e.clientY - p.y
    if (!a.moved && Math.hypot(e.clientX - a.start.x, e.clientY - a.start.y) < 5) return
    a.moved = true
    if (a.pts.size === 2) {
      const [o] = [...a.pts].filter(([k]) => k !== e.pointerId).map(([, v]) => v)
      const r = box.current.getBoundingClientRect()
      zoom(Math.hypot(e.clientX - o.x, e.clientY - o.y) / (Math.hypot(p.x - o.x, p.y - o.y) || 1), (e.clientX + o.x) / 2 - r.left, (e.clientY + o.y) / 2 - r.top)
    } else if (a.id && canManage && ends) {
      setDrag((d) => ({ id: a.id, x: (d || pos[a.id]).x + dx / cam.k, y: (d || pos[a.id]).y + dy / cam.k }))
    } else setCam((c) => ({ ...c, x: c.x + dx, y: c.y + dy }))
    a.pts.set(e.pointerId, { x: e.clientX, y: e.clientY })
  }
  const up = (e) => {
    const a = act.current
    if (!a.pts.delete(e.pointerId)) return
    if (e.type === 'pointerup' && !a.moved) setSel(a.id || null)
    if (drag) {
      if (e.type === 'pointerup') saveEdits({ [drag.id]: { x: Math.round(drag.x), y: Math.round(drag.y) } })
      setDrag(null)
    }
  }

  const near = useMemo(() => {
    if (!sel) return null
    const s = new Set([sel])
    for (const l of lines) { if (l.a === sel) s.add(l.b); if (l.b === sel) s.add(l.a) }
    return s
  }, [sel, lines])

  return (
    <div className="nm-stage" ref={box} onPointerDown={(e) => down(e)} onPointerMove={move} onPointerUp={up} onPointerCancel={up}>
      <svg width="100%" height="100%" role="group" aria-label="Схема соединений">
        <g transform={`translate(${cam.x},${cam.y}) scale(${cam.k})`}>
          {lines.map((l) => {
            const flip = pos[l.a].y > pos[l.b].y
            const [p, c] = flip ? [pos[l.b], pos[l.a]] : [pos[l.a], pos[l.b]]
            const [pp, cp] = flip ? [l.b_ports, l.a_ports] : [l.a_ports, l.b_ports]
            const on = sel && (l.a === sel || l.b === sel)
            const text = [pp?.join(', '), cp?.join(', ')].filter(Boolean).join(' ↔ ')
            const elbow = c.y - p.y >= 70
            return <g key={l.a + '|' + l.b} className={`nm-link k-${l.kind}${on ? ' on' : ''}${sel && !on ? ' dim' : ''}`}>
              <path d={linkPath(p, c)} />
              {text && cam.k > 0.5 && <text x={elbow ? c.x + 5 : (p.x + c.x) / 2} y={elbow ? c.y - 31 : (p.y + c.y) / 2 - 5}>{cut(text, on ? 40 : 18)}<title>{text}</title></text>}
            </g>
          })}
          {shown.map((n) => {
            const p = pos[n.id]
            const dim = (q && !hit(n)) || (near && !near.has(n.id))
            const cls = ['nm-node', `t-${n.type}`, `s-${n.tone}`, sel === n.id && 'sel', dim && 'dim', q && hit(n) && 'hit'].filter(Boolean).join(' ')
            return <g key={n.id} className={cls} transform={`translate(${p.x},${p.y})`} role="button" tabIndex={0}
              aria-label={`${typeName(n.type)} ${n.name}${n.host ? ', ' + statusText[n.host.status] : ''}`}
              onPointerDown={(e) => down(e, n.id)} onKeyDown={(e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); setSel(n.id) } }}>
              <rect className="nm-tile" x="-24" y="-24" width="48" height="48" rx="14" />
              <g transform="translate(-13,-13)"><Glyph type={n.type} size={26} /></g>
              {n.host && <circle className="nm-dot" cx="20" cy="-20" r="6" />}
              {n.fresh && <text className="nm-new" x="0" y="-30">новое</text>}
              <text className="nm-name" y="40">{cut(n.name, 17)}<title>{n.name}</title></text>
              {n.ip && n.ip !== n.name && <text className="nm-ip" y="54">{n.ip}</text>}
            </g>
          })}
        </g>
      </svg>
      <div className="nm-ctl" onPointerDown={(e) => e.stopPropagation()}>
        <button type="button" className="icon-btn" aria-label="Приблизить" onClick={() => zoom(1.3)}><Icon name="plus" size={18} /></button>
        <button type="button" className="icon-btn" aria-label="Отдалить" onClick={() => zoom(1 / 1.3)}><svg width="18" height="18" viewBox="0 0 24 24" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" aria-hidden="true"><path d="M5 12h14" /></svg></button>
        <button type="button" className="btn" onClick={fit}>Показать всё</button>
        <label className="chk-pill"><input type="checkbox" checked={ends} onChange={(e) => setEnds(e.target.checked)} />Конечные устройства</label>
        {canManage && moved && <button type="button" className="btn" onClick={() => window.confirm('Вернуть автоматическую расстановку? Все устройства, которые вы передвинули, встанут на прежние места.') && reset()}>Расставить заново</button>}
      </div>
      <p className="nm-legend"><span className="l-direct">подключено</span><span className="l-behind">где-то за этим портом</span><span className="l-guess">порт неизвестен</span></p>
      {children && <div className="nm-panel" onPointerDown={(e) => e.stopPropagation()}>{children}</div>}
    </div>
  )
}

function neighbours(id, links, byId) {
  return links.filter((l) => l.a === id || l.b === id).map((l) => {
    const mine = l.a === id
    return { node: byId.get(mine ? l.b : l.a), port: (mine ? l.a_ports : l.b_ports)?.join(', '), remote: (mine ? l.b_ports : l.a_ports)?.join(', '), kind: l.kind, via: l.via }
  }).filter((x) => x.node)
}

const viaText = { lldp: 'LLDP', cdp: 'CDP', mndp: 'MNDP', fdb: 'таблица MAC-адресов', sentra: 'Proxmox или VMware', subnet: 'общая сеть' }

function Panel({ node: n, nodes, links, edit, canManage, close, pick, save, added, remove }) {
  const [name, setName] = useState(edit?.name || '')
  const [msg, setMsg] = useState('')
  const [busy, setBusy] = useState(false)
  const byId = useMemo(() => new Map(nodes.map((x) => [x.id, x])), [nodes])
  const near = neighbours(n.id, links, byId).sort((a, b) => (a.port || '').localeCompare(b.port || '', 'ru', { numeric: true }))
  async function watch() {
    setBusy(true)
    setMsg('')
    try { await api.addIP(n.ip, n.name === n.ip ? '' : n.name.slice(0, 100)); await added() } catch (e) { setMsg(e.message) }
    setBusy(false)
  }
  return (
    <aside aria-label={n.name}>
      <header><Glyph type={n.type} size={28} /><div><h2>{n.name}</h2><p className="muted small">{typeName(n.type)}</p></div>
        <button type="button" className="icon-btn" aria-label="Закрыть" onClick={close}><Icon name="close" size={16} /></button></header>
      {virtual(n) ? <p className="small">{n.descr}</p> : <>
        <p className="small">{n.host ? <span className={`badge s-${n.host.status}`}>{statusText[n.host.status]}</span>
          : n.gone ? `Не найдено при последнем сканировании. Видели ${ago(n.seen)}`
          : n.state === 'up' ? 'Отвечал при сканировании, в мониторинг не добавлен' : 'На проверки не отвечает, его видят соседние устройства'}</p>
        <dl>
          {n.ip && <><dt>IP</dt><dd>{[n.ip, ...(n.ips || [])].join(', ')}</dd></>}
          {n.mac && <><dt>MAC</dt><dd>{n.mac}</dd></>}
          {n.descr && <><dt>Описание</dt><dd>{n.descr}</dd></>}
          {n.ports?.length > 0 && <><dt>Открыто</dt><dd>{n.ports.map((p) => portNames[p] || p).join(', ')}</dd></>}
          <dt>SNMP</dt><dd>{n.snmp ? 'отвечает' : 'не отвечает'}</dd>
        </dl>
        {n.host ? <Link to={`/hosts/${n.host.id}`} className="btn primary">Открыть карточку</Link>
          : canManage && n.ip && <button type="button" className="btn primary" disabled={busy} onClick={watch}>Следить по ping</button>}
        {!n.host && canManage && n.snmp && <> <Link to="/add/snmp" className="btn">Подключить по SNMP</Link></>}
        {n.gone && canManage && <> <button type="button" className="btn" onClick={() => remove().catch((e) => setMsg(e.message))}>Убрать с карты</button></>}
        {msg && <p className="banner critical" role="alert">{msg}</p>}
      </>}
      {near.length > 0 && <><h3>Соединения ({near.length})</h3>
        <ul>{near.map((x) => <li key={x.node.id}>
          <button type="button" className="link-btn" onClick={() => pick(x.node.id)}>{x.node.name}</button>
          <span className="muted small">{[x.port, x.remote && `у соседа ${x.remote}`].filter(Boolean).join(', ') || (x.kind === 'guess' ? 'порт неизвестен' : '')}</span>
          <span className="muted small">{viaText[x.via]}</span></li>)}</ul></>}
      {canManage && !virtual(n) && <form onSubmit={(e) => { e.preventDefault(); save({ name: name.trim() || undefined }) }}>
        <h3>Исправить</h3>
        <label>Название на карте<span><input value={name} maxLength={100} placeholder={n.name} onChange={(e) => setName(e.target.value)} /><button className="btn" type="submit" disabled={name.trim() === (edit?.name || '')}>Сохранить</button></span></label>
        <label>Тип<select value={edit?.type || ''} onChange={(e) => save({ type: e.target.value || undefined })}>
          <option value="">Определять автоматически</option>{Object.entries(TYPES).map(([k, t]) => <option key={k} value={k}>{t}</option>)}</select></label>
      </form>}
    </aside>
  )
}

function List({ nodes, all, links, query, show, only, showAll }) {
  const byId = useMemo(() => new Map(all.map((x) => [x.id, x])), [all])
  const q = query.trim().toLowerCase()
  const rows = nodes.filter((n) => (!only || n[only]) && (!q || [n.name, n.ip, n.mac, n.descr, typeName(n.type)].some((v) => v && v.toLowerCase().includes(q))))
  const { parent } = useMemo(() => buildTree(all, links), [all, links])
  const up = (n) => {
    const x = neighbours(n.id, links, byId).find((y) => y.node.id === parent.get(n.id))
    if (!x || x.node.type === 'net') return ''
    return x.node.name + (x.remote ? `, ${x.remote}` : '')
  }
  return (<>
    {only && <p className="nm-only">{only === 'gone' ? 'Не найдены при последнем сканировании' : 'Появились за последнюю неделю'} <button type="button" className="link-btn" onClick={showAll}>Показать все устройства</button></p>}
    <div className="tbl-box nm-list"><table className="tbl">
      <thead><tr><th>Устройство</th><th>Тип</th><th>IP</th><th>MAC</th><th>Подключено к</th><th>Мониторинг</th></tr></thead>
      <tbody>{rows.map((n) => <tr key={n.id}>
        <td data-label="Устройство"><button type="button" className="link-btn" onClick={() => show(n.id)}>{n.name}</button></td>
        <td data-label="Тип">{typeName(n.type)}</td><td data-label="IP">{n.ip || '—'}</td><td data-label="MAC">{n.mac || '—'}</td>
        <td data-label="Подключено к">{up(n) || '—'}</td>
        <td data-label="Мониторинг">{n.host ? <span className={`badge s-${n.host.status}`}>{statusText[n.host.status]}</span> : <span className="muted">нет</span>}{n.gone && <span className="muted small"> видели {ago(n.seen)}</span>}{n.fresh && <span className="muted small"> появилось {when(n.appeared)}</span>}</td>
      </tr>)}</tbody></table>
      {rows.length === 0 && <p className="muted">Ничего не нашлось.</p>}</div>
  </>)
}
