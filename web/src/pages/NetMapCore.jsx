// Карта сети без конечных устройств: карточки, порты на концах линий и шкала за сутки.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { api } from '../api.js'
import { bitrate, plural } from '../format.js'
import Icon from '../Icons.jsx'
import DeviceArt from './DeviceArt.jsx'
import { coreLayout } from './netmapCore.js'
import { buildTree, subtree } from './netmapLayout.js'
import { freshSNMP, wireWidth } from './ports.js'
import './NetMapCore.css'

const DAY = 24 * 60 // минут на шкале
const MIN_SCALE = 0.62 // мельче подписи не прочитать, дальше карту листают
const INET = 'internet' // устройство, на котором Sentra ведёт проверки интернета
const clock = (min) => new Date(Date.now() - min * 60000).toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit' })
const long = (m) => (m < 60 ? `${m} мин` : m < DAY ? `${Math.floor(m / 60)} ч ${m % 60} мин` : `${Math.floor(m / DAY)} д ${Math.floor(m % DAY / 60)} ч`)
const order = { busy: 1, lost: 2 }

export default function NetMapCore({ nodes: all, links, query, sel, setSel, line, pickLine, focus, setFocus, setEnds, children }) {
  const [channels, setChannels] = useState([])
  const [problems, setProblems] = useState(null)
  const [error, setError] = useState('')
  const [back, setBack] = useState(0) // сколько минут назад
  const [zoom, setZoom] = useState(null) // null — вписать по ширине
  const [room, setRoom] = useState(1000)
  const box = useRef(null)

  useEffect(() => {
    api.inet().then((r) => setChannels(r.config?.wan_channels || [])).catch(() => {}) // без канала карта начинается со шлюза
  }, [])
  useEffect(() => {
    const load = () => api.problems('all', 2).then((p) => { setProblems(p); setError('') }).catch((e) => setError(e.message))
    load()
    const t = setInterval(load, 30000)
    return () => clearInterval(t)
  }, [])

  const g = useMemo(() => {
    if (!focus) return coreLayout(all, links, channels)
    // ветка: само устройство, всё под ним и путь до верха карты
    const t = buildTree(all, links)
    const keep = subtree(t.children, focus)
    for (let p = t.parent.get(focus); p; p = t.parent.get(p)) keep.add(p)
    return coreLayout(all.filter((n) => keep.has(n.id)), links.filter((l) => keep.has(l.a) && keep.has(l.b)), channels)
  }, [all, links, channels, focus])

  useLayoutEffect(() => {
    const el = box.current
    const measure = () => setRoom(el.clientWidth - 40)
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  const whole = Math.min(1.1, room / g.width)
  const k = zoom ?? Math.max(MIN_SCALE, whole)
  // при смене масштаба середина окна остаётся на месте
  const last = useRef(null)
  useLayoutEffect(() => {
    const el = box.current
    const at = last.current === null ? 0.5 : (el.scrollLeft + el.clientWidth / 2) / last.current
    el.scrollLeft = at * el.scrollWidth - el.clientWidth / 2
    last.current = el.scrollWidth
  }, [k, g.width])
  const scale = (f) => setZoom(Math.min(2.2, Math.max(0.2, k * f)))

  // мышью карту таскают, на сенсорном экране она листается сама
  const drag = useRef(null)
  const down = (e) => { if (e.pointerType === 'mouse' && e.button === 0) drag.current = { x: e.clientX, left: box.current.scrollLeft, moved: false } }
  const move = (e) => {
    const d = drag.current
    if (!d || !(e.buttons & 1)) return
    if (Math.abs(e.clientX - d.x) > 4) d.moved = true
    if (d.moved) box.current.scrollLeft = d.left - (e.clientX - d.x)
  }
  const click = (e, f) => { e.stopPropagation(); if (!drag.current?.moved) f(); drag.current = null }

  const now = Date.now() / 1000
  const at = now - back * 60
  const hostOf = useMemo(() => new Map(g.cards.map((c) => [c.id, c.node?.host])), [g])
  const events = useMemo(() => {
    const mine = new Set([...hostOf.values()].map((h) => h?.id).filter(Boolean))
    return (problems || []).filter((p) => mine.has(p.host_id) || (p.host_id === INET && !focus))
  }, [problems, hostOf, focus])
  const list = events.map((e) => ({ ...e, from: Math.max(0, Math.round((now - e.opened_at) / 60)), to: e.closed_at ? Math.max(0, Math.round((now - e.closed_at) / 60)) : 0 }))
    .filter((e) => e.to < DAY).sort((a, b) => b.from - a.from)
  const active = list.filter((e) => (back ? e.opened_at <= at && (!e.closed_at || e.closed_at > at) : !e.closed_at))
  const byHost = (id) => active.filter((e) => e.host_id === id)
  const dead = (id) => { const h = hostOf.get(id); return h ? byHost(h.id).some((e) => e.kind === 'down') : false }
  const noInternet = byHost(INET).some((e) => e.kind === 'down')

  // Трафик известен только за последний опрос, на прошлое время остаются обрывы.
  const stateOf = (w) => {
    if (!back && w.flow) return w.flow.state
    const lost = [w.a, w.b].some((id, i) => dead(id) || (w.ports[i] && hostOf.get(id) && byHost(hostOf.get(id).id).some((e) => [w.ports[i].name, w.ports[i].traffic_label].some((n) => n && e.key === `if:${n}`))))
    return lost ? 'lost' : 'plain'
  }
  const on = g.cards.some((c) => c.id === sel) ? sel : null
  const near = on ? new Set([on, ...g.wires.filter((w) => w.a === on || w.b === on).flatMap((w) => [w.a, w.b])]) : line ? new Set([line.a, line.b]) : null
  const q = query.trim().toLowerCase()
  const miss = (n) => q && ![n.name, n.ip, n.mac, n.descr, ...(n.ips || [])].some((v) => v && v.toLowerCase().includes(q))
  const wires = g.wires.map((w) => {
    const picked = on ? w.a === on || w.b === on : !!line && w.link === line
    return { ...w, state: stateOf(w), picked, dim: near && !picked ? ' dim' : '' }
  }).sort((a, b) => (order[a.state] || 0) - (order[b.state] || 0))
  const animated = wires.length <= 150
  const has = (kind) => wires.some((w) => w.link?.kind === kind)
  const nameOf = useCallback((id) => { const c = g.cards.find((x) => x.id === id); return c?.wan ? c.wan.name || 'Интернет' : c?.node.name }, [g])
  const tip = (w) => [w.label, [w.a, w.b].map((id, i) => nameOf(id) + (w.ends[i].title ? `, порт ${w.ends[i].title}` : '')).join(' ↔ '),
    w.state === 'lost' ? 'Нет связи' : w.state === 'off' ? 'Порт выключен' : !back && w.flow?.down != null ? `К ${nameOf(w.b)} ${bitrate(w.flow.down)}, обратно ${bitrate(w.flow.up)}` : ''].filter(Boolean).join('\n')

  return (
    <div className="nc">
      <div className="nc-top">
        {focus ? <p className="nc-key">Показана ветка: {all.find((n) => n.id === focus)?.name} <button type="button" className="link-btn" onClick={() => setFocus(null)}>Вернуть всю карту</button></p>
          : <p className="nm-legend nc-key">{wires.some((w) => w.flow) && <><span className="l-wide">толще — больше трафика</span><span className="l-busy">порт загружен от 70%</span></>}<span className="l-lost">нет связи</span>
            {has('behind') && <span className="l-behind">где-то за этим портом</span>}{has('guess') && <span className="l-guess">порт неизвестен</span>}<b>10G, 1G — скорость порта</b></p>}
        <div className="nc-box" ref={box} onPointerDown={down} onPointerMove={move} onClick={(e) => click(e, () => setSel(null))}>
          {g.cards.length === 0 && <p className="muted">Коммутаторов и маршрутизаторов на карте пока нет.</p>}
          <div className="nc-size" style={{ width: g.width * k, height: g.height * k }}>
            <div className="nc-in" style={{ width: g.width, height: g.height, transform: `scale(${k})` }}>
              <svg className="nc-wires" width={g.width} height={g.height} aria-hidden="true">
                {wires.map((w) => {
                  const live = !back && w.flow?.down != null
                  const size = live ? wireWidth(w.flow) : 0
                  return <g key={w.key} className={`nm-link k-${w.link?.kind || 'direct'}${w.state === 'plain' ? '' : ` live f-${w.state}`}${w.dim}`} onClick={w.link ? (e) => click(e, () => pickLine(w.link.a, w.link.b)) : undefined}>
                    <path className="nm-hit" d={w.d}><title>{tip(w)}</title></path>
                    <path className="nm-wire" d={w.d} style={size ? { strokeWidth: size } : undefined} />
                    {animated && live && w.flow.down + w.flow.up > 0 && <path className="nm-flow" d={w.d} style={{ animationDuration: `${(3.4 - size * 0.22).toFixed(2)}s`, animationDirection: w.flow.down < w.flow.up ? 'reverse' : undefined }} />}
                  </g>
                })}
              </svg>
              {wires.flatMap((w) => w.ends.map((c, i) => c.text && <span key={w.key + i} className={`nc-chip c-${w.state}${w.dim}`} title={c.title} style={{ left: c.x, top: c.y, width: c.w }}>{c.text}</span>))}
              {wires.filter((w) => w.label).map((w) => <span key={w.key} className={`nc-label${w.dim}`} title={w.label} style={{ left: w.mid.x, top: w.mid.y }}>{w.label}</span>)}
              {g.cards.map((c) => {
                const place = { left: c.x, top: c.y, width: c.w }
                const faded = near && !near.has(c.id) ? ' dim' : ''
                if (c.wan) return <div key={c.id} className={`nc-card${noInternet ? ' off' : ''}${faded}`} style={place}><DeviceArt type="net" size={42} /><span className="nc-name"><b title={c.wan.name}>{c.wan.name || 'Интернет'}</b><small>{noInternet ? 'интернета нет' : 'Интернет'}</small></span></div>
                const n = c.node, h = n.host, m = h?.last_metrics || {}
                const mine = h ? byHost(h.id) : [], off = dead(c.id)
                const fresh = !back && !off && h && (h.kind === 'snmp' ? freshSNMP(h) : h.online)
                const load = [['ЦП', m.cpu_usage_percent, 'cpu'], ['ОЗУ', m.mem_used_percent, 'mem']].filter((x) => x[1] != null)
                const under = off ? 'нет связи' : n.gone ? 'не найдено' : c.behind ? `${c.behind} ${plural(c.behind, 'устройство', 'устройства', 'устройств')}` : n.ip !== n.name ? n.ip : ''
                return <button key={c.id} type="button" className={`nc-card${off ? ' off' : mine.some((e) => e.severity > 0) ? ' warn' : ''}${n.gone ? ' gone' : ''}${faded || (miss(n) ? ' dim' : '')}`} aria-pressed={on === c.id} style={place}
                  onClick={(e) => click(e, () => setSel(on === c.id ? null : c.id))}>
                  <DeviceArt type={n.type} size={42} />
                  <span className="nc-name"><b title={n.name}>{n.name}</b>{under && <small>{under}</small>}</span>
                  {fresh && load.length > 0 && <span className="nc-load">{load.map(([t, v, key]) => <span key={key} className={mine.some((e) => e.key === key) ? 'hot' : ''}>{t} {Math.round(v)}%</span>)}</span>}
                </button>
              })}
            </div>
          </div>
        </div>
        <div className="nc-ctl">
          <button type="button" className="icon-btn" aria-label="Приблизить" onClick={() => scale(1.25)}><Icon name="plus" size={18} /></button>
          <button type="button" className="icon-btn" aria-label="Отдалить" onClick={() => scale(1 / 1.25)}><svg width="18" height="18" viewBox="0 0 24 24" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" aria-hidden="true"><path d="M5 12h14" /></svg></button>
          <button type="button" className="btn" onClick={() => setZoom(whole)}>Показать всё</button>
          <label className="chk-pill"><input type="checkbox" checked={false} onChange={() => setEnds(true)} />Конечные устройства</label>
        </div>
        {children && <div className="nm-panel">{children}</div>}
      </div>
      <section className="nc-time" aria-label="Что было за сутки">
        <div className="nc-now"><b>{back ? clock(back) : 'Сейчас'}</b>
          <span className="muted">{back ? `${long(back)} назад. Трафик за прошлое время не хранится` : 'Сдвиньте, чтобы увидеть, что было раньше'}</span>
          {back > 0 && <button type="button" className="link-btn" onClick={() => setBack(0)}>Вернуться к текущему</button>}</div>
        <div className="nc-line">
          {list.map((e) => { const from = Math.min(DAY, e.from); return <button key={e.id} type="button" className={`nc-ev ${e.severity > 1 ? 'crit' : 'mild'}`} style={{ left: `min(${100 - from / DAY * 100}%, 100% - 10px)`, width: `max(10px, ${(from - e.to) / DAY * 100}%)` }}
            title={`${clock(e.from)} ${e.host_name}: ${e.title}`} aria-label={`${clock(e.from)} ${e.host_name}: ${e.title}`} onClick={() => setBack(e.closed_at ? Math.round((from + e.to) / 2) : 0)} /> })}
          <input type="range" min={0} max={DAY} step={1} value={DAY - back} aria-label="Показать состояние на время" aria-valuetext={back ? clock(back) : 'Сейчас'} onChange={(e) => setBack(DAY - Number(e.target.value))} />
        </div>
        <div className="nc-axis">{[24, 18, 12, 6, 0].map((h) => <span key={h}>{h ? clock(h * 60) : 'сейчас'}</span>)}</div>
        <div className="nc-what" role="status">
          {error ? <span className="muted">Не удалось загрузить журнал проблем: {error}</span> : problems && active.length === 0 ? <span className="muted">{back ? 'В это время проблем не было.' : 'Сейчас проблем нет.'}</span>
            : active.map((e) => <span key={e.id} className={e.severity > 1 ? 'crit' : 'mild'}>{e.host_name}: {e.title}{e.closed_at ? `, длилось ${long(Math.max(1, e.from - e.to))}` : `, уже ${long(e.from)}`}</span>)}</div>
      </section>
    </div>
  )
}
