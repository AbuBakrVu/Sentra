// Порты коммутаторов: состояние, группы на схеме и то, как порт на линии карты
// сопоставляется с интерфейсом, который Sentra опрашивает по SNMP.

const BUSY = 0.7 // доля скорости порта, с которой он считается загруженным

const portShort = { fastethernet: 'Fa', gigabitethernet: 'Gi', twogigabitethernet: 'Tw', fivegigabitethernet: 'Fi', tengigabitethernet: 'Te', twentyfivegige: 'Twe', twentyfivegigabitethernet: 'Twe', fortygigabitethernet: 'Fo', hundredgige: 'Hu', hundredgigabitethernet: 'Hu', ethernet: 'Eth', 'port-channel': 'Po' }
// на линии мало места: Te1/0/3 вместо TenGigabitEthernet1/0/3
export const shortPort = (p) => p.replace(/^([a-z-]+?)[ -]*(?=\d)/i, (all, name) => portShort[name.toLowerCase()] || all)

// Разъёмы устройства. Интерфейс кластера на передней панели не подтверждён.
export const isJack = (p) => p.physical && p.name !== 'if_cluster'

// Молчащее устройство показывает последние известные цифры, для карты они не годятся.
export const freshSNMP = (host, now = Date.now() / 1000) =>
  host?.kind === 'snmp' && !host.snmp_poll_failed && host.last_seen > 0 && now - host.last_seen < 180

const disabled = (p) => p.admin_status === 2 || (p.admin_status == null && p.admin_up === false)
export const load = (p) => (p.speed > 0 && (p.rx != null || p.tx != null) ? Math.max(p.rx || 0, p.tx || 0) * 8 / p.speed : null)

// up, busy — на связи; lost — связь была и пропала; free — ничего не включено; off — выключен администратором
export function portState(p, watched) {
  if (disabled(p)) return 'off'
  if (p.up) return load(p) >= BUSY ? 'busy' : 'up'
  if (p.oper_status != null && ![2, 5, 6, 7].includes(p.oper_status)) return 'unknown'
  return watched?.includes(p.name) ? 'lost' : 'free'
}

// Порт по имени с карты. Голый номер, вписанный человеком, подходит, только
// если такой порт на устройстве один.
export function findPort(host, name) {
  const all = host?.meta?.ifaces || []
  const want = shortPort(String(name).trim()).toLowerCase()
  const names = (p) => [p.name, p.hardware_name, host.snmp_port_names?.[p.traffic_label || p.name]]
  const exact = all.find((p) => names(p).some((x) => x && shortPort(x).toLowerCase() === want))
  if (exact || !/^\d+$/.test(want)) return exact
  const same = all.filter((p) => isJack(p) && /(\d+)$/.exec(p.name)?.[1] === want)
  return same.length === 1 ? same[0] : undefined
}

// Что сейчас идёт по линии. Смотрим порт верхнего устройства, а если Sentra его
// не опрашивает — порт нижнего. down — к нижнему устройству, up — от него.
export function traffic(link, upper, lower) {
  const mine = (n) => (link.a === n.id ? link.a_ports : link.b_ports) || []
  for (const n of [upper, lower]) {
    if (!freshSNMP(n.host)) continue
    const ports = mine(n).map((x) => findPort(n.host, x)).filter(Boolean)
    if (!ports.length || ports.length < mine(n).length) continue
    const live = ports.filter((p) => p.up)
    if (!live.length) {
      const states = ports.map((p) => portState(p, [p.name]))
      return states.includes('unknown') ? null : { state: states.includes('lost') ? 'lost' : 'off' }
    }
    if (live.some((p) => p.rx == null || p.tx == null)) return null
    const sum = (k) => live.reduce((s, p) => s + p[k], 0)
    const [down, up] = n === upper ? [sum('tx'), sum('rx')] : [sum('rx'), sum('tx')]
    return { state: live.some((p) => portState(p) === 'busy') ? 'busy' : 'up', down, up }
  }
  return null
}

// Толщина линии: 0,1 Мбит/с почти нить, 10 Гбит/с толстая.
export const wireWidth = (t) => Math.max(1.6, Math.min(11, 1.5 + 1.9 * Math.log10(Math.max(1, (t.down + t.up) * 8 / 1e5))))

// Порты с одинаковым началом имени стоят на схеме вместе: Gi1/0/1…24, затем Te1/1/1…4.
// Большую группу ставим в два ряда, как на передней панели: нечётные над чётными.
export function portBanks(ports) {
  const groups = new Map()
  for (const p of ports) {
    const m = /^(.*?)(\d+)$/.exec(p.hardware_name || p.name)
    const key = m ? m[1] : ''
    if (!groups.has(key)) groups.set(key, [])
    groups.get(key).push({ port: p, no: m ? Number(m[2]) : null })
  }
  return [...groups].map(([prefix, items]) => {
    const numbered = prefix !== '' && items.length >= 4 && new Set(items.map((i) => i.no)).size === items.length
    if (numbered) items.sort((a, b) => a.no - b.no)
    const first = numbered && items[0].no === 0 ? 0 : 1
    const last = numbered ? items[items.length - 1].no : 0
    const two = numbered && items.length > 8 && last <= items.length * 1.5
    return {
      prefix, two, title: numbered ? prefix.replace(/[/:.-]$/, '') : '',
      items: items.map(({ port, no }) => ({
        port, label: numbered ? String(no) : shortPort(port.hardware_name || port.name),
        place: two ? { gridColumn: Math.floor((no - first) / 2) + 1, gridRow: (no - first) % 2 + 1 } : undefined,
      })),
    }
  })
}
