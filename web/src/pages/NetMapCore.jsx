// Карта сети без конечных устройств: карточки, порты на концах линий и шкала за сутки.
// Двигать, удалять и подписывать здесь можно так же, как на полной карте.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { api } from '../api.js'
import { bitrate, plural } from '../format.js'
import Icon from '../Icons.jsx'
import DeviceArt from './DeviceArt.jsx'
import { useMapCamera } from './mapCamera.js'
import { CARD_H, coreLayout } from './netmapCore.js'
import { buildTree, subtree } from './netmapLayout.js'
import { freshSNMP, wireWidth } from './ports.js'
import './NetMapCore.css'

const DAY = 24 * 60 // минут на шкале
const MIN_SCALE = 0.62 // мельче подписи не прочитать, дальше карту листают
const INET = 'internet' // устройство, на котором Sentra ведёт проверки интернета
const clock = (min) => new Date(Date.now() - min * 60000).toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit' })
const long = (m) => (m < 60 ? `${m} мин` : m < DAY ? `${Math.floor(m / 60)} ч ${m % 60} мин` : `${Math.floor(m / DAY)} д ${Math.floor(m % DAY / 60)} ч`)
const order = { busy: 1, lost: 2 }

export default function NetMapCore({ nodes: all, links, query, sel, setSel, line, pickLine, focus, setFocus, setEnds, edits, scanned, canManage, saveEdits, connect, reset, children }) {
  const [channels, setChannels] = useState([])
  const [problems, setProblems] = useState(null)
  const [error, setError] = useState('')
  const [back, setBack] = useState(0) // сколько минут назад
  const [drag, setDrag] = useState(null) // { id, ids, dx, dy, over } — что тащим и над кем
  const box = useRef(null)
  const act = useRef({ pts: new Map() })
  const { cam, setCam, zoom } = useMapCamera(box)

  useEffect(() => {
    api.inet().then((r) => setChannels(r.config?.wan_channels || [])).catch(() => {}) // без канала карта начинается со шлюза
  }, [])
  useEffect(() => {
    const load = () => api.problems('all', 2).then((p) => { setProblems(p); setError('') }).catch((e) => setError(e.message))
    load()
    const t = setInterval(load, 30000)
    return () => clearInterval(t)
  }, [])

  const tree = useMemo(() => buildTree(all, links), [all, links])
  const branch = useMemo(() => {
    if (!focus) return null
    // ветка: само устройство, всё под ним и путь до верха карты
    const keep = subtree(tree.children, focus)
    for (let p = tree.parent.get(focus); p; p = tree.parent.get(p)) keep.add(p)
    return keep
  }, [tree, focus])
  // свои места устройств действуют только на всей карте, ветка раскладывается сама
  const placed = useMemo(() => (focus ? {} : Object.fromEntries(Object.entries(edits).filter(([, e]) => e.cx != null).map(([id, e]) => [id, { cx: e.cx, cy: e.cy }]))), [edits, focus])
  const still = useMemo(() => (branch
    ? coreLayout(all.filter((n) => branch.has(n.id)), links.filter((l) => branch.has(l.a) && branch.has(l.b)), channels)
    : coreLayout(all, links, channels, placed)), [all, links, channels, branch, placed])
  const g = useMemo(() => (drag ? coreLayout(all, links, channels, { ...placed, ...drag.to }) : still), [all, links, channels, placed, still, drag])

  const fit = useCallback((whole) => {
    const r = box.current.getBoundingClientRect()
    const { x0, y0, x1, y1 } = still.box
    const top = 46, h = r.height - top - 70 // сверху подписи, снизу кнопки
    const all = Math.min(1.1, (r.width - 40) / (x1 - x0), h / (y1 - y0))
    const k = whole ? all : Math.max(MIN_SCALE, all)
    setCam({ k, x: r.width / 2 - k * (x0 + x1) / 2, y: top - k * y0 + Math.max(0, (h - k * (y1 - y0)) / 2) })
  }, [still, setCam])
  const fitRef = useRef(fit)
  fitRef.current = fit
  useLayoutEffect(() => { fitRef.current(false) }, [scanned, focus, channels])

  const q = query.trim().toLowerCase()
  const hit = useCallback((n) => [n.name, n.ip, n.mac, n.descr, ...(n.ips || [])].some((v) => v && v.toLowerCase().includes(q)), [q])
  const centre = (c) => {
    const r = box.current.getBoundingClientRect()
    setCam((old) => { const k = Math.max(old.k, 0.8); return { k, x: r.width / 2 - k * (c.x + c.w / 2), y: r.height / 2 - k * (c.y + CARD_H / 2) } })
  }
  const show = useRef(null)
  show.current = (test) => { const c = still.cards.find((x) => x.node && test(x.node)); if (c) centre(c) }
  useEffect(() => { if (q) show.current(hit) }, [q, hit])
  useEffect(() => { if (sel) show.current((n) => n.id === sel) }, []) // eslint-disable-line -- пришли из списка

  const down = (e, id, link) => {
    if (e.button > 0) return
    e.stopPropagation()
    box.current.setPointerCapture(e.pointerId)
    const a = act.current
    a.pts.set(e.pointerId, { x: e.clientX, y: e.clientY })
    a.start = { x: e.clientX, y: e.clientY }
    const one = a.pts.size === 1
    a.id = one ? id : undefined
    a.link = one ? link : undefined
    a.alone = e.shiftKey
    a.moved = !one
    if (!one) setDrag(null)
  }
  const move = (e) => {
    const a = act.current
    const p = a.pts.get(e.pointerId)
    if (!p) return
    if (!a.moved && Math.hypot(e.clientX - a.start.x, e.clientY - a.start.y) < 5) return
    a.moved = true
    const r = box.current.getBoundingClientRect()
    if (a.pts.size === 2) {
      const [o] = [...a.pts].filter(([k]) => k !== e.pointerId).map(([, v]) => v)
      zoom(Math.hypot(e.clientX - o.x, e.clientY - o.y) / (Math.hypot(p.x - o.x, p.y - o.y) || 1), (e.clientX + o.x) / 2 - r.left, (e.clientY + o.y) / 2 - r.top)
    } else if (a.id && canManage && !focus) {
      const dx = (e.clientX - a.start.x) / cam.k, dy = (e.clientY - a.start.y) / cam.k
      const under = subtree(tree.children, a.id)
      const at = { x: (e.clientX - r.left - cam.x) / cam.k, y: (e.clientY - r.top - cam.y) / cam.k }
      const over = still.cards.find((c) => c.node && c.node.type !== 'net' && !under.has(c.id) && at.x > c.x && at.x < c.x + c.w && at.y > c.y && at.y < c.y + CARD_H)?.id
      setDrag({ id: a.id, over, to: Object.fromEntries(still.cards.filter((c) => under.has(c.id)).map((c) => {
        const go = !a.alone || c.id === a.id // с Shift остальные остаются на месте
        return [c.id, { cx: Math.round(c.x + c.w / 2 + (go ? dx : 0)), cy: Math.round(c.y + (go ? dy : 0)) }]
      })) })
    } else if (!a.id || !canManage || focus) setCam((c) => ({ ...c, x: c.x + e.clientX - p.x, y: c.y + e.clientY - p.y }))
    a.pts.set(e.pointerId, { x: e.clientX, y: e.clientY })
  }
  const up = (e) => {
    const a = act.current
    if (!a.pts.delete(e.pointerId)) return
    if (e.type === 'pointerup' && !a.moved) {
      if (a.link) pickLine(a.link.a, a.link.b)
      else setSel(a.id || null)
    }
    if (drag && e.type === 'pointerup') {
      if (!drag.over) saveEdits(drag.to)
      else if (tree.parent.get(drag.id) !== drag.over) connect(drag.id, drag.over)
    }
    setDrag(null)
  }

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
  const miss = (n) => q && !hit(n)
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
      <div className="nm-stage nc-stage" ref={box} onPointerDown={(e) => down(e)} onPointerMove={move} onPointerUp={up} onPointerCancel={up}>
        {g.cards.length === 0 && <p className="muted nc-empty">Коммутаторов и маршрутизаторов на карте пока нет.</p>}
        <div className="nc-in" style={{ transform: `translate(${cam.x}px,${cam.y}px) scale(${cam.k})` }}>
              <svg className="nc-wires" style={{ left: g.box.x0, top: g.box.y0 }} width={g.box.x1 - g.box.x0} height={g.box.y1 - g.box.y0} viewBox={`${g.box.x0} ${g.box.y0} ${g.box.x1 - g.box.x0} ${g.box.y1 - g.box.y0}`} aria-hidden="true">
                {wires.map((w) => {
                  const live = !back && w.flow?.down != null
                  const size = live ? wireWidth(w.flow) : 0
                  return <g key={w.key} className={`nm-link k-${w.link?.kind || 'direct'}${w.state === 'plain' ? '' : ` live f-${w.state}`}${w.dim}`} onPointerDown={w.link ? (e) => down(e, undefined, w.link) : undefined}>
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
                return <button key={c.id} type="button" className={`nc-card${off ? ' off' : mine.some((e) => e.severity > 0) ? ' warn' : ''}${n.gone ? ' gone' : ''}${faded || (miss(n) ? ' dim' : '')}${drag?.over === c.id ? ' over' : ''}${drag?.to[c.id] ? ' dragged' : ''}`} aria-pressed={on === c.id} style={place}
                  onPointerDown={(e) => down(e, c.id)} onKeyDown={(e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); setSel(c.id) } }}>
                  <DeviceArt type={n.type} size={42} />
                  <span className="nc-name"><b title={n.name}>{n.name}</b>{under && <small>{under}</small>}</span>
                  {fresh && load.length > 0 && <span className="nc-load">{load.map(([t, v, key]) => <span key={key} className={mine.some((e) => e.key === key) ? 'hot' : ''}>{t} {Math.round(v)}%</span>)}</span>}
                </button>
              })}
        </div>
        <div className="nm-ctl" onPointerDown={(e) => e.stopPropagation()}>
          <button type="button" className="icon-btn" aria-label="Приблизить" onClick={() => zoom(1.3)}><Icon name="plus" size={18} /></button>
          <button type="button" className="icon-btn" aria-label="Отдалить" onClick={() => zoom(1 / 1.3)}><svg width="18" height="18" viewBox="0 0 24 24" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" aria-hidden="true"><path d="M5 12h14" /></svg></button>
          <button type="button" className="btn" onClick={() => fit(true)}>Показать всё</button>
          <label className="chk-pill"><input type="checkbox" checked={false} onChange={() => setEnds(true)} />Конечные устройства</label>
          {canManage && Object.keys(placed).length > 0 && <button type="button" className="btn" onClick={() => window.confirm('Вернуть автоматическую расстановку? Все устройства, которые вы передвинули на этой карте, встанут на прежние места.') && reset()}>Расставить заново</button>}
        </div>
        {focus ? <p className="nm-focus">Показана ветка: {all.find((n) => n.id === focus)?.name} <button type="button" className="link-btn" onPointerDown={(e) => e.stopPropagation()} onClick={() => setFocus(null)}>Вернуть всю карту</button></p>
          : <p className="nm-legend">{wires.some((w) => w.flow) && <><span className="l-wide">толще — больше трафика</span><span className="l-busy">порт загружен от 70%</span></>}<span className="l-lost">нет связи</span>
            {has('behind') && <span className="l-behind">где-то за этим портом</span>}{has('guess') && <span className="l-guess">порт неизвестен</span>}<b>10G, 1G — скорость порта</b></p>}
        {drag && <p className="nm-hint">{drag.over ? `Отпустите, чтобы подключить к ${nameOf(drag.over)}` : 'Перетащите на другое устройство, чтобы подключить к нему'}</p>}
        {children && <div className="nm-panel" onPointerDown={(e) => e.stopPropagation()}>{children}</div>}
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
