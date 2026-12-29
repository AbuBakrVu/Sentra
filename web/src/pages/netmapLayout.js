// Раскладка карты: дерево от шлюза вниз. Конечные устройства стоят под своим
// коммутатором блоком в несколько рядов, ветки с другими коммутаторами — по бокам от него.

export const CELL_W = 124
export const CELL_H = 140
const GUTTER = 28 // проход для вертикальной линии посередине блока
const GAP = 34

const rank = { firewall: 6, router: 5, net: 4, switch: 3, hub: 2, ap: 1 }

export function buildTree(nodes, links) {
  const byId = new Map(nodes.map((n) => [n.id, n]))
  const adj = new Map(nodes.map((n) => [n.id, []]))
  for (const l of links) {
    if (!byId.has(l.a) || !byId.has(l.b)) continue
    adj.get(l.a).push(l.b)
    adj.get(l.b).push(l.a)
  }
  const weight = (n) => (n.top ? 1e6 : 0) + (rank[n.type] || 0) * 1000 + adj.get(n.id).length
  const order = [...nodes].sort((a, b) => weight(b) - weight(a))
  const parent = new Map()
  const children = new Map(nodes.map((n) => [n.id, []]))
  const roots = []
  for (const r of order) {
    if (parent.has(r.id)) continue
    parent.set(r.id, null)
    roots.push(r.id)
    for (let q = [r.id]; q.length;) {
      const id = q.shift()
      for (const x of adj.get(id)) {
        if (parent.has(x)) continue
        parent.set(x, id)
        children.get(id).push(x)
        q.push(x)
      }
    }
  }
  return { roots, parent, children, byId }
}

// Подключения, заданные человеком, поверх найденных сканированием. Устройство
// отцепляется от прежнего места вместе со всем, что стоит под ним.
export function applyManual(nodes, links, edits) {
  const have = new Set(nodes.map((n) => n.id))
  let out = links
  for (const [id, e] of Object.entries(edits)) {
    if (!e.parent || !have.has(id) || !have.has(e.parent)) continue
    const { children } = buildTree(nodes, out)
    if (subtree(children, id).has(e.parent)) continue // новое место стоит ниже самого устройства
    const kids = new Set(children.get(id))
    // место задано человеком, но порты сканирование могло увидеть и само
    const found = links.find((l) => joins(l, id, e.parent))
    const [up, own] = !found ? [] : found.a === id ? [found.b_ports, found.a_ports] : [found.a_ports, found.b_ports]
    out = out.filter((l) => !((l.a === id && !kids.has(l.b)) || (l.b === id && !kids.has(l.a))))
    out.push({ a: e.parent, b: id, a_ports: up, b_ports: own, a_set: e.port, kind: 'direct', via: 'manual' })
  }
  return out === links ? { nodes, links } : dropEmpty(nodes, out)
}

export const virtual = (n) => n.type === 'hub' || n.type === 'net'

// Результаты сканирования, правки человека и текущее состояние из мониторинга вместе.
export function composeMap(data, hosts) {
  const byId = new Map(hosts.map((h) => [h.id, h]))
  const byAddr = new Map(hosts.filter((h) => h.kind === 'ping' || h.kind === 'snmp').map((h) => [String(h.meta?.addr || '').split(':')[0], h]))
  const all = data.map.nodes.map((n) => {
    const e = data.edits[n.id] || {}
    const host = byId.get(n.host_id) || byAddr.get(n.ip)
    return {
      ...n, host, type: e.type || n.type, name: e.name || (host && host.name !== n.ip && host.name) || n.name || n.ip || n.mac || 'Без имени',
      tone: host ? host.status : n.state, fresh: n.appeared > 0 && data.map.scanned - n.appeared < 7 * 86400, gone: n.state === 'gone', top: !!e.top,
      noname: !virtual(n) && !e.name && !n.name && !(host && host.name !== n.ip),
    }
  })
  const placed = applyManual(all, data.map.links, data.edits)
  const ids = data.hidden || []
  const lines = data.links || []
  const left = applyHidden(placed.nodes, applyLines(placed.links, lines), ids)
  return { nodes: left.nodes, links: applyLines(left.links, lines), hidden: all.filter((n) => ids.includes(n.id)) }
}

const joins = (l, a, b) => (l.a === a && l.b === b) || (l.a === b && l.b === a)

// Подписи и порты, которые человек указал на линиях. Найденные порты остаются
// рядом в auto_a и auto_b: пустое поле возвращает к ним.
export function applyLines(links, lines) {
  const key = (a, b) => JSON.stringify(a < b ? [a, b] : [b, a])
  const byPair = new Map(lines.map((e) => [key(e.a, e.b), e]))
  return links.map((l) => {
    const e = byPair.get(key(l.a, l.b))
    if (!e && !l.a_set) return l
    const [a, b] = !e ? [] : e.a === l.a ? [e.a_port, e.b_port] : [e.b_port, e.a_port]
    const auto_a = l.auto_a || l.a_ports || []
    const auto_b = l.auto_b || l.b_ports || []
    const a_set = a || l.a_set
    const b_set = b || l.b_set
    return { ...l, label: e?.label, auto_a, auto_b, a_set, b_set, a_ports: a_set ? [a_set] : auto_a, b_ports: b_set ? [b_set] : auto_b }
  })
}

// Устройства, удалённые с карты. То, что стояло под удалённым, поднимается к
// ближайшему оставшемуся, чтобы ветка не рассыпалась.
export function applyHidden(nodes, links, ids) {
  const hidden = new Set(ids)
  if (!nodes.some((n) => hidden.has(n.id))) return { nodes, links }
  const { parent } = buildTree(nodes, links)
  const out = links.filter((l) => !hidden.has(l.a) && !hidden.has(l.b))
  for (const n of nodes) {
    if (hidden.has(n.id) || !hidden.has(parent.get(n.id))) continue
    let below = parent.get(n.id)
    let up = parent.get(below)
    while (hidden.has(up)) { below = up; up = parent.get(up) }
    if (!up) continue // удалили верхнее устройство: ветка становится отдельной
    const l = links.find((x) => (x.a === up && x.b === below) || (x.a === below && x.b === up))
    out.push({ a: up, b: n.id, a_ports: l.a === up ? l.a_ports : l.b_ports, kind: l.kind === 'guess' ? 'guess' : 'behind', via: 'hidden' })
  }
  return dropEmpty(nodes.filter((n) => !hidden.has(n.id)), out)
}

// Убирает условные узлы, за которыми никого не осталось.
function dropEmpty(nodes, out) {
  const degree = {}
  for (const l of out) { degree[l.a] = (degree[l.a] || 0) + 1; degree[l.b] = (degree[l.b] || 0) + 1 }
  const empty = new Set(nodes.filter((n) => (n.type === 'hub' || n.type === 'net') && !(degree[n.id] > 1)).map((n) => n.id))
  return { nodes: nodes.filter((n) => !empty.has(n.id)), links: out.filter((l) => !empty.has(l.a) && !empty.has(l.b)) }
}

export function subtree(children, id) {
  const out = new Set([id])
  for (const x of out) for (const k of children.get(x) || []) out.add(k)
  return out
}

const ipKey = (n) => (n.ip || '').split('.').map((x) => x.padStart(3, '0')).join('.') + n.name

// Пробуем блоки разной ширины и берём раскладку, которая крупнее всего
// помещается в окно с таким соотношением сторон.
export function autoLayout(nodes, links, aspect = 1.8) {
  const tree = buildTree(nodes, links)
  let best = null
  for (const maxHalf of [1, 2, 3, 4, 6]) {
    const pos = arrange(tree, maxHalf)
    const p = Object.values(pos)
    if (!p.length) return pos
    const w = Math.max(...p.map((v) => v.x)) - Math.min(...p.map((v) => v.x)) + CELL_W
    const h = Math.max(...p.map((v) => v.y)) - Math.min(...p.map((v) => v.y)) + CELL_H
    const scale = Math.min(aspect / w, 1 / h)
    if (!best || scale > best.scale * 1.02) best = { pos, scale }
  }
  return best.pos
}

function arrange({ roots, children, byId }, maxHalf) {
  const pos = {}

  // Возвращает ширину влево и вправо от оси узла и записывает смещения.
  function place(id) {
    const kids = children.get(id).map((k) => byId.get(k)).sort((a, b) => ipKey(a).localeCompare(ipKey(b)))
    const leaves = kids.filter((k) => children.get(k.id).length === 0)
    const branches = kids.filter((k) => children.get(k.id).length > 0).map((k) => ({ id: k.id, ...place(k.id) }))
    const items = [{ id, x: 0, y: 0 }]
    let left = CELL_W / 2
    let right = CELL_W / 2
    if (leaves.length === 1) {
      items.push({ id: leaves[0].id, x: 0, y: CELL_H })
    } else if (leaves.length > 1) {
      const half = Math.min(maxHalf, Math.max(1, Math.ceil(Math.sqrt(leaves.length * 1.5) / 2)))
      const cols = half * 2
      leaves.forEach((k, i) => {
        const row = Math.floor(i / cols)
        const inRow = Math.min(cols, leaves.length - row * cols)
        const c = i % cols
        // неполный ряд ставим по центру, но ось оставляем свободной
        const l = Math.ceil(inRow / 2)
        const x = c < l ? -(l - c - 0.5) * CELL_W - GUTTER / 2 : (c - l + 0.5) * CELL_W + GUTTER / 2
        items.push({ id: k.id, x, y: (row + 1) * CELL_H })
      })
      const used = Math.min(half, Math.ceil(leaves.length / 2))
      left = right = used * CELL_W + GUTTER / 2
    }
    const shift = (b, dx) => { for (const i of b.items) items.push({ id: i.id, x: i.x + dx, y: i.y + CELL_H }) }
    if (leaves.length === 0 && branches.length) {
      // ветки в ряд, узел — посередине между крайними
      const at = []
      let x = 0
      for (const b of branches) { at.push(x + b.left); x += b.left + b.right + GAP }
      const axis = (at[0] + at[at.length - 1]) / 2
      branches.forEach((b, i) => shift(b, at[i] - axis))
      return { left: Math.max(axis, CELL_W / 2), right: Math.max(x - GAP - axis, CELL_W / 2), items }
    }
    branches.forEach((b, i) => {
      if (i % 2 === 0) {
        shift(b, right + GAP + b.left)
        right += GAP + b.left + b.right
      } else {
        shift(b, -(left + GAP + b.right))
        left += GAP + b.left + b.right
      }
    })
    return { left: Math.max(left, CELL_W / 2), right: Math.max(right, CELL_W / 2), items }
  }

  let x = 0
  for (const r of roots) {
    const t = place(r)
    for (const i of t.items) pos[i.id] = { x: x + t.left + i.x, y: i.y }
    x += t.left + t.right + GAP * 2
  }
  return pos
}
