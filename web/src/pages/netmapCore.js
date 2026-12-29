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
export function coreLayout(nodes, links, channels = []) {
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
    w.ends = [[A, pa, 'bottom', B], [B, pb, w.under ? 'bottom' : 'top', A]].map(([card, name, side, other], i) => {
      const text = [name && cut(shortPort(name)), i === 1 && speed].filter(Boolean).join(' · ')
      const chip = { text, title: name, w: chipW(text), other }
      card[peer ? 'side' : side].push(chip)
      return chip
    })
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
  const order = (x, y) => (x.other.col + 0.5) / rows[x.other.row].length - (y.other.col + 0.5) / rows[y.other.row].length
  for (const c of cards.values()) {
    for (const s of ['top', 'bottom', 'side']) c[s].sort(order)
    c.w = Math.max(CARD_W, ...lines(c.top).map(sum), ...lines(c.bottom).map(sum))
  }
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
  for (const c of cards.values()) {
    for (const s of ['top', 'bottom']) lines(c[s]).forEach((chips, i) => {
      let x = c.x + (c.w - sum(chips)) / 2
      for (const k of chips) { k.x = x; k.y = s === 'top' ? c.y - (i + 1) * CHIP_STEP : c.y + CARD_H + 6 + i * CHIP_STEP; x += k.w + 6 }
    })
    for (const right of [true, false]) {
      const chips = c.side.filter((k) => (k.other.col > c.col) === right)
      chips.forEach((k, i) => { k.x = right ? c.x + c.w + 6 : c.x - 6 - k.w; k.y = c.y + CARD_H / 2 - (chips.length * CHIP_STEP - 6) / 2 + i * CHIP_STEP })
    }
  }
  for (const w of wires) Object.assign(w, wirePath(w))
  const under = wires.some((w) => w.under && w.ends[0].other.row === rows.length - 1)
  return { cards: [...cards.values()], wires, width, height: Math.max(CARD_H, y - GAP_Y) + (under ? 44 : 4) }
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
