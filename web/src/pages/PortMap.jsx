import { Link } from '../App.jsx'
import { bitrate } from '../format.js'
import { Glyph, typeName } from './NetMap.jsx'
import { load, portBanks, portState } from './ports.js'
import './PortMap.css'

export function linkStatus(port) {
  if (port.admin_status === 2 || (port.admin_status == null && port.admin_up === false)) return 'Выключен'
  if (port.up) return 'На связи'
  if (port.oper_status === 6) return 'Отсутствует'
  if (port.oper_status === 3 || port.admin_status === 3) return 'Тестирование'
  if (port.oper_status === 5) return 'Ожидает подключения'
  if (port.oper_status === 2 || port.oper_status === 7 || (port.oper_status == null && port.up === false)) return 'Нет связи'
  return 'Неизвестно'
}

// Порт, который ни разу не был на связи, просто свободен: это не потеря связи.
const statusOf = (port, state) => (state === 'free' && linkStatus(port) === 'Нет связи' ? 'Свободен' : linkStatus(port))

function percent(rate, speed) {
  if (rate == null || !(speed > 0)) return '—'
  return (rate * 8 / speed).toLocaleString('ru-RU', { style: 'percent', maximumFractionDigits: 1 })
}
// 1 Гбит/с, 100 Мбит/с
const lineSpeed = (port) => bitrate(port.speed > 0 ? port.speed / 8 : null)

const note = (port) => (port.alias && port.alias !== port.name && port.alias !== port.hardware_name ? port.alias : '')

function Port({ port, label, place, peer, state, stale, selected, select }) {
  const title = port.hardware_name || port.name
  const status = stale ? 'Нет свежих данных' : statusOf(port, state)
  const up = state === 'up' || state === 'busy'
  const name = peer?.node.name || note(port)
  const details = [title, title !== port.name && port.name, note(port), port.mac, status, peer && `Подключено: ${peer.node.name}`]
  if (up) details.push(`Скорость линка: ${lineSpeed(port)}`, `Загрузка на приём: ${percent(port.rx, port.speed)}`, `На передачу: ${percent(port.tx, port.speed)}`)
  return (
    <button type="button" className={`pm-port f-${state}`} style={place} aria-pressed={selected} title={details.filter(Boolean).join('\n')}
      aria-label={[title, status, state === 'busy' && 'загружен', name].filter(Boolean).join(', ')} onClick={() => select(port.index ?? port.name)}>
      <span className="pm-dev">{peer && <Glyph type={peer.node.type} size={26} />}</span>
      <span className="pm-name">{name}</span>
      <span className="pm-jack">{label}</span>
      <span className="pm-sub">{up ? <>↓ {bitrate(port.rx)}<br />↑ {bitrate(port.tx)}</> : status}</span>
    </button>
  )
}

export default function PortMap({ ports, meta, peers, stale, selected, select }) {
  const stateOf = (port) => (stale ? 'unknown' : portState(port, meta.if_watch))
  const banks = portBanks(ports)
  const active = ports.includes(selected) ? selected : null
  const state = active && stateOf(active)
  const peer = active && peers.get(active.index ?? active.name)
  const used = load(active || {})
  return (<>
    <div className="pm" role="group" aria-label="Схема портов">
      {banks.map((b) => <div key={b.prefix} className="pm-group">
        {b.title && banks.length > 1 && <p className="pm-title">{b.title}</p>}
        <div className={b.two ? 'pm-bank two' : 'pm-bank'}>
          {b.items.map(({ port, label, place }) => <Port key={port.index ?? port.name} port={port} label={label} place={place} peer={peers.get(port.index ?? port.name)}
            state={stateOf(port)} stale={stale} selected={port === selected} select={select} />)}
        </div>
      </div>)}
      {!stale && <p className="pm-key"><span className="f-up">на связи</span><span className="f-busy">загружен от 70%</span><span className="f-lost">связь пропала</span><span className="f-free">свободен</span><span className="f-off">выключен</span></p>}
    </div>
    {active && <section className="pm-info" aria-label="Выбранный порт">
      <h3>{active.hardware_name || active.name}</h3>
      <dl>
        {active.hardware_name && active.hardware_name !== active.name && <><dt>Интерфейс</dt><dd>{active.name}</dd></>}
        <dt>Состояние</dt><dd>{stale ? 'Нет свежих данных' : statusOf(active, state)}</dd>
        {peer && <><dt>{peer.behind ? 'За этим портом' : 'Подключено'}</dt><dd>{peer.node.name}, {typeName(peer.node.type).replace(/^[А-Я](?=[а-я])/, (c) => c.toLowerCase())}{peer.remote ? `, порт ${peer.remote.replace(/^порт /, '')}` : ''} <Link to={`/map?device=${encodeURIComponent(peer.node.id)}`}>Показать на карте</Link></dd></>}
        {peer?.label && <><dt>Подпись линии</dt><dd>{peer.label}</dd></>}
        {note(active) && <><dt>Описание</dt><dd>{note(active)}</dd></>}
        {(state === 'up' || state === 'busy') && <><dt>Скорость линка</dt><dd>{lineSpeed(active)}</dd>
          {used != null && <><dt>Загрузка</dt><dd>приём {percent(active.rx, active.speed)}, передача {percent(active.tx, active.speed)}</dd></>}</>}
        {active.mac && <><dt>MAC</dt><dd>{active.mac}</dd></>}
      </dl>
    </section>}
  </>)
}
