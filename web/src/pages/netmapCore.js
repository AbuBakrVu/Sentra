// Раскладка карты без конечных устройств: ряды карточек от провайдера вниз,
// у каждого порта своя линия, поэтому запасные соединения видны отдельно.
import { buildTree } from './netmapLayout.js'
import { findPort, shortPort, traffic } from './ports.js'

const CORE = ['router', 'firewall', 'switch', 'ap', 'net', 'hub', 'hypervisor']
export const CARD_H = 62
const CARD_W = 276, GAP_X = 36, GAP_Y = 46, PEER_LINE = 70
const IN_ROW = 6 // карточек в ряду, дальше перенос
const CHIPS = 6 // портов в строке под карточкой
const CHIP_H = 22, CHIP_STEP = 28

const chipW = (t) => (t ? Math.round(t.length * 6.8 + 16) : 26)
const cut = (s) => (s.length > 20 ? s.slice(0, 19) + '…' : s)
const speedOf = (p) => (!p?.speed ? '' : p.speed >= 1e9 ? `${+(p.speed / 1e9).toFixed(1)}G` : `${Math.round(p.speed / 1e6)}M`)

// Основные устройства: сетевые и те, через которые проходит больше одной линии.
export function coreNodes(nodes, links) {
  const degree = {}
  for (const l of links) { degree[l.a] = (degree[l.a] || 0) + 1; degree[l.b] = (degree[l.b] || 0) + 1 }
  return nodes.filter((n) => CORE.includes(n.type) || degree[n.id] > 1)
}

function rowsOf(core, links) {
  const near = new Map(core.map((n) => [n.id, []]))
  for (const l of links) { near.get(l.a).push(l.b); near.get(l.b).push(l.a) }
  const rank = new Map()
  let last = -1
  // Ряд — расстояние до верхнего устройства. Отдельные части сети идут ниже главной.
  const { roots } = buildTree(core, links)
  const alone = roots.filter((r) => !near.get(r).length)
  for (const r of roots.filter((x) => near.get(x).length)) {
    const base = last + 1
    rank.set(r, base)
    for (const q = [r]; q.length;) {
      const id = q.shift()
      last = Math.max(last, rank.get(id))
      for (const x of near.get(id)) if (!rank.has(x)) { rank.set(x, rank.get(id) + 1); q.push(x) }
    }
  }
  for (const r of alone) rank.set(r, last + 1)
  const rows = []
  for (const n of core) (rows[rank.get(n.id)] ||= []).push(n.id)
  // Устройство стоит под теми, к кому подключено: так меньше пересечений.
  const at = new Map()
  const out = []
  for (const row of rows) {
    const mean = new Map(row.map((id) => {
      const up = near.get(id).filter((x) => rank.get(x) < rank.get(id)).map((x) => at.get(x))
      return [id, up.length ? up.reduce((a, b) => a + b, 0) / up.length : 0.5]
    }))
    row.sort((a, b) => mean.get(a) - mean.get(b))
    row.forEach((id, i) => at.set(id, (i + 0.5) / row.length))
    const parts = Math.ceil(row.length / IN_ROW)
    for (let i = 0; i < parts; i++) out.push(row.slice(Math.round(i * row.length / parts), Math.round((i + 1) * row.length / parts)))
  }
  return out
}

// channels — каналы провайдеров: { name, host, iface }.
// moved — куда человек поставил устройства: id → { cx, cy }, середина карточки по
// горизонтали и её верх. Отсчёт от середины карты, поэтому новые устройства их не сдвигают.
export function coreLayout(nodes, links, channels = [], moved = {}) {
  const core = coreNodes(nodes, links)
  const byId = new Map(core.map((n) => [n.id, n]))
  const inner = links.filter((l) => byId.has(l.a) && byId.has(l.b))
  const rows = rowsOf(core, inner)
  const cards = new Map(core.map((n) => [n.id, { id: n.id, node: n, behind: 0, top: [], bottom: [], side: [] }]))
  for (const l of links) {
    if (byId.has(l.a) && !byId.has(l.b)) cards.get(l.a).behind++
    if (byId.has(l.b) && !byId.has(l.a)) cards.get(l.b).behind++
  }
  const wan = channels.map((c, i) => ({ ...c, id: `wan:${i}`, to: core.find((n) => n.host?.id === c.host)?.id })).filter((c) => c.to)
  for (const c of wan) cards.set(c.id, { id: c.id, wan: c, top: [], bottom: [], side: [] })
  if (wan.length) rows.unshift(wan.map((c) => c.id))
  rows.forEach((row, r) => row.forEach((id, i) => Object.assign(cards.get(id), { row: r, col: i })))

  const wires = []
  const attach = (w) => {
    const [s, e] = w.ends
    s.card[w.peer ? 'side' : 'bottom'].push(s)
    e.card[w.peer ? 'side' : w.under ? 'bottom' : 'top'].push(e)
  }
  const add = (key, link, a, b, pa, pb, label) => {
    if (cards.get(a).row > cards.get(b).row || (cards.get(a).row === cards.get(b).row && cards.get(a).col > cards.get(b).col)) [a, b, pa, pb] = [b, a, pb, pa]
    const A = cards.get(a), B = cards.get(b)
    // через карточку между ними прямую линию не провести, она идёт снизу
    const peer = A.row === B.row && B.col - A.col === 1
    const port = (id, name) => (name ? findPort(byId.get(id)?.host, name) : undefined)
    const ports = [port(a, pa), port(b, pb)]
    const flow = traffic({ a, b, a_ports: pa ? [pa] : [], b_ports: pb ? [pb] : [] }, byId.get(a) || { id: a }, byId.get(b) || { id: b })
    const w = { key, link, a, b, peer, under: A.row === B.row && !peer, label, ports, flow }
    const speed = speedOf(ports[0]) || speedOf(ports[1])
    w.ends = [[A, pa, B], [B, pb, A]].map(([card, name, other], i) => {
      const text = [name && cut(shortPort(name)), i === 1 && speed].filter(Boolean).join(' · ')
      return { text, title: name, w: chipW(text), card, other }
    })
    attach(w)
    wires.push(w)
  }
  for (const c of wan) add(c.id, null, c.id, c.to, '', c.iface)
  for (const l of inner) {
    const n = Math.max(l.a_ports?.length || 0, l.b_ports?.length || 0, 1)
    for (let i = 0; i < n; i++) add(`${l.a}|${l.b}|${i}`, l, l.a, l.b, l.a_ports?.[i], l.b_ports?.[i], i ? undefined : l.label)
  }

  // Карточка не уже своих портов, поэтому подписи соседей не сталкиваются.
  const lines = (chips) => Array.from({ length: Math.ceil(chips.length / CHIPS) }, (_, i) => chips.slice(i * CHIPS, (i + 1) * CHIPS))
  const sum = (chips) => chips.reduce((n, c) => n + c.w + 6, -6)
  const fit = (order) => {
    for (const c of cards.values()) {
      for (const side of ['top', 'bottom', 'side']) c[side].sort(order)
      c.w = Math.max(CARD_W, ...lines(c.top).map(sum), ...lines(c.bottom).map(sum))
    }
  }
  const part = (c) => (c.col + 0.5) / rows[c.row].length
  fit((x, y) => part(x.other) - part(y.other))
  const gapAfter = (row, i) => {
    const between = wires.filter((w) => w.peer && w.a === row[i] && w.b === row[i + 1])
    return between.length ? Math.max(...between.map((w) => w.ends[0].w + w.ends[1].w)) + PEER_LINE + 12 : GAP_X
  }
  const gaps = rows.map((row) => row.slice(1).map((_, i) => gapAfter(row, i)))
  const wide = rows.map((row, r) => row.reduce((n, id) => n + cards.get(id).w, 0) + gaps[r].reduce((a, b) => a + b, 0))
  const width = Math.max(CARD_W, ...wide)
  let y = 0
  rows.forEach((row, r) => {
    const many = (s) => Math.max(...row.map((id) => Math.ceil(cards.get(id)[s].length / CHIPS)))
    const tall = Math.max(CARD_H, ...row.map((id) => cards.get(id).side.length * CHIP_STEP / 2)) // соседей не больше двух
    y += many('top') * CHIP_STEP + (tall - CARD_H) / 2
    let x = (width - wide[r]) / 2
    row.forEach((id, i) => { const c = cards.get(id); c.x = x; c.y = y; x += c.w + (gaps[r][i] || 0) })
    y += CARD_H + (tall - CARD_H) / 2 + many('bottom') * CHIP_STEP + GAP_Y
  })
  // Середина карты — ноль по горизонтали.
  for (const c of cards.values()) c.x -= width / 2
  if ([...cards.keys()].some((id) => moved[id])) {
    // То, что человек сам не ставил, едет вслед за устройством сверху, провайдер — за шлюзом.
    const { parent } = buildTree(core, inner)
    const shift = new Map()
    for (const id of rows.flat()) {
      const c = cards.get(id), m = moved[id]
      if (!c.wan) shift.set(id, m ? { x: m.cx - c.x - c.w / 2, y: m.cy - c.y } : shift.get(parent.get(id)) || { x: 0, y: 0 })
    }
    for (const c of cards.values()) {
      const d = shift.get(c.wan ? c.wan.to : c.id)
      c.mid = c.x + c.w / 2 + d.x
      c.y += d.y
      Object.assign(c, { top: [], bottom: [], side: [] })
    }
    // с какой стороны подходит линия, теперь решает место карточек
    for (const w of wires) {
      const [s, e] = w.ends
      const level = Math.abs(s.card.y - e.card.y) < CARD_H + CHIP_H
      if (level ? s.card.mid > e.card.mid : s.card.y > e.card.y) { turn(w); w.ends.reverse() }
      const [p, q] = w.ends.map((x) => x.card)
      const room = q.mid - q.w / 2 - p.mid - p.w / 2
      const between = [...cards.values()].some((c) => c !== p && c !== q && c.mid > p.mid && c.mid < q.mid && Math.abs(c.y - p.y) < CARD_H)
      w.peer = level && !between && room > w.ends[0].w + w.ends[1].w + 30
      w.under = level && !w.peer
      attach(w)
    }
    fit((x, y) => x.other.mid - y.other.mid)
    for (const c of cards.values()) c.x = c.mid - c.w / 2
  }
  for (const c of cards.values()) {
    for (const s of ['top', 'bottom']) lines(c[s]).forEach((chips, i) => {
      let x = c.x + (c.w - sum(chips)) / 2
      for (const k of chips) { k.x = x; k.y = s === 'top' ? c.y - (i + 1) * CHIP_STEP : c.y + CARD_H + 6 + i * CHIP_STEP; x += k.w + 6 }
    })
    for (const right of [true, false]) {
      const chips = c.side.filter((k) => (k.other.x > c.x) === right)
      chips.forEach((k, i) => { k.x = right ? c.x + c.w + 6 : c.x - 6 - k.w; k.y = c.y + CARD_H / 2 - (chips.length * CHIP_STEP - 6) / 2 + i * CHIP_STEP })
    }
  }
  for (const w of wires) Object.assign(w, wirePath(w))
  const all = [...cards.values()]
  const chips = wires.flatMap((w) => w.ends)
  const box = all.length === 0 ? { x0: 0, y0: 0, x1: CARD_W, y1: CARD_H } : {
    x0: Math.min(...all.map((c) => c.x), ...chips.map((c) => c.x)), x1: Math.max(...all.map((c) => c.x + c.w), ...chips.map((c) => c.x + c.w)),
    y0: Math.min(...all.map((c) => c.y), ...chips.map((c) => c.y)), y1: Math.max(...all.map((c) => c.y + CARD_H), ...chips.map((c) => c.y + CHIP_H), ...wires.filter((w) => w.under).map((w) => w.mid.y + 12)),
  }
  return { cards: all, wires, box }
}

// Линия идёт сверху вниз, поэтому после перестановки её концы могут поменяться местами.
function turn(w) {
  [w.a, w.b] = [w.b, w.a]
  w.ports.reverse()
  if (w.flow?.down != null) w.flow = { ...w.flow, down: w.flow.up, up: w.flow.down }
}

function wirePath({ ends: [s, e], peer, under }) {
  if (peer) return { d: `M${s.x + s.w},${s.y + CHIP_H / 2}L${e.x},${e.y + CHIP_H / 2}`, mid: { x: (s.x + s.w + e.x) / 2, y: s.y - 1 } }
  const x1 = s.x + s.w / 2, x2 = e.x + e.w / 2
  // без подписи порта линия доходит до самой карточки
  const y1 = s.text ? s.y + CHIP_H : s.y - 6
  if (under) {
    const y2 = e.text ? e.y + CHIP_H : e.y - 6, low = Math.max(y1, y2) + 44
    return { d: `M${x1},${y1}C${x1},${low} ${x2},${low} ${x2},${y2}`, mid: { x: (x1 + x2) / 2, y: low - 11 } }
  }
  const y2 = e.text ? e.y : e.y + CHIP_STEP, m = (y2 - y1) / 2
  return { d: `M${x1},${y1}C${x1},${y1 + m} ${x2},${y2 - m} ${x2},${y2}`, mid: { x: (x1 + x2) / 2, y: (y1 + y2) / 2 } }
}
