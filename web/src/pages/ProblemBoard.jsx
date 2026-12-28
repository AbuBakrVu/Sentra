import { useState } from 'react'
import { Link } from '../App.jsx'
import Icon from '../Icons.jsx'
import { bitrate, plural } from '../format.js'
import { groups, isNode, needsEye, since, useWanReadings } from './Overview.jsx'
import { ms, wanTitle } from './Internet.jsx'
import { pctText } from '../Availability.jsx'
import './ProblemBoard.css'

// Первый экран обзора: где и что сломалось. Одни и те же проблемы раскладываются
// либо по местам (узел, сеть, службы), либо по видам (диски, память, связь).

const LIMIT = 5 // строк в карточке, остальное по кнопке

const KINDS = [
  { id: 'down', title: 'Связь', is: (p) => p.key === 'offline' || p.key === 'node_offline', calm: 'Все устройства отвечают' },
  { id: 'inet', title: 'Интернет', is: (p) => p.host.kind === 'inet' },
  { id: 'disk', title: 'Диски', is: (p) => p.key.startsWith('disk:'), calm: 'Места хватает' },
  { id: 'mem', title: 'Память', is: (p) => p.key === 'mem', calm: 'Памяти хватает' },
  { id: 'cpu', title: 'Процессор', is: (p) => p.key === 'cpu', calm: 'Перегрузки нет' },
  { id: 'net', title: 'Сеть', is: (p) => p.key.startsWith('if:') || p.key === 'snmp_data' },
  { id: 'backup', title: 'Резервные копии', is: (p) => p.key.startsWith('backup') },
  { id: 'other', title: 'Другое', is: () => true },
]
// интернет проверяем раньше связи: у канала свои ключи проблем
const kindOf = (p) => (p.host.kind === 'inet' ? 'inet' : KINDS.find((k) => k.is(p)).id)

const tone = (list) => (list.some((p) => p.severity === 2) ? 'crit' : list.length ? 'warn' : 'ok')
// взятое в работу уже кто-то чинит, оно уходит вниз среди равных по важности
const byUrgency = (a, b) => b.severity - a.severity || !!a.ack_by - !!b.ack_by || b.opened_at - a.opened_at
const byTone = (a, b) => { const r = { crit: 0, warn: 1, ok: 2 }; return r[tone(a.list)] - r[tone(b.list)] }
const percent = (p) => (/^(disk:|mem$|cpu$)/.test(p.key) ? Number(p.title.match(/(\d+)\s?%/)?.[1]) || null : null)

function Ago({ p }) {
  return <span className="pb-ago">{since(p.opened_at)}</span>
}

function Ack({ p }) {
  return p.ack_by ? <span className="pb-ack">В работе у {p.ack_by}{p.ack_comment ? `: ${p.ack_comment}` : ''}</span> : null
}

function More({ list, children }) {
  const [all, setAll] = useState(false)
  const rest = list.length - LIMIT
  return (<>
    {(all ? list : list.slice(0, LIMIT)).map(children)}
    {rest > 0 && <button type="button" className="link-btn pb-more" onClick={() => setAll(!all)}>{all ? 'Свернуть' : `Ещё ${rest}`}</button>}
  </>)
}

function Card({ id, title, to, list, note, count, children }) {
  const t = tone(list)
  return (
    <section className={`pb-card t-${t}`} aria-labelledby={id}>
      <div className="pb-head">
        <h2 id={id}>{to ? <Link to={to}>{title}</Link> : title}</h2>
        {count ? <b className="pb-count">{list.length}</b>
          : <span className={`badge s-${t === 'crit' ? 'critical' : 'warning'}`}>{t === 'crit' ? 'Авария' : 'Внимание'}</span>}
      </div>
      {note && <p className="pb-note">{note}</p>}
      {children}
    </section>
  )
}

// ---------- по местам ----------

function Places({ open, hosts }) {
  const cards = groups(hosts).map((g) => {
    const ids = new Set(g.items.map((h) => h.id))
    return { ...g, node: g.items.find(isNode), list: open.filter((p) => ids.has(p.host.id)).sort(byUrgency) }
  })
  const inet = open.filter((p) => p.host.kind === 'inet').sort(byUrgency)
  if (inet.length) cards.unshift({ key: 'inet', title: 'Интернет', items: [], list: inet })
  const bad = cards.filter((c) => c.list.length).sort(byTone)
  const calm = cards.filter((c) => !c.list.length)
  return (<>
    <div className="pb-grid">
      {bad.map((c) => {
        const own = c.list.filter((p) => p.host.id === c.node?.id || c.key === 'inet')
        const rest = c.list.filter((p) => !own.includes(p))
        const down = own.some((p) => p.key === 'offline' || p.key === 'node_offline')
        const ok = c.items.filter((h) => !needsEye(h) && h.status === 'ok').length
        const machines = c.items.length - 1
        return (
          <Card key={c.key} id={`pb-${c.key}`} title={c.title} to={c.key === 'inet' ? '/internet' : c.node && `/hosts/${c.node.id}`} list={c.list} note={c.note}>
            {own.map((p) => <p key={p.id} className={`pb-own sev-${p.severity}`}><span>{p.title}</span><Ago p={p} /><Ack p={p} /></p>)}
            {down && machines > 0 && c.node && <p className="pb-note">Пока узел не вернётся, о {machines} {plural(machines, 'машине', 'машинах', 'машинах')} на нём данных нет.</p>}
            <More list={rest}>{(p) => (
              <Link key={p.id} to={`/hosts/${p.host.id}`} className={`pb-item sev-${p.severity}`}>
                <b>{p.host.name}</b><Ago p={p} /><span className="pb-what">{p.title}</span><Ack p={p} />
              </Link>
            )}</More>
            {!down && ok > 0 && <p className="pb-ok"><span aria-hidden="true">{Array.from({ length: Math.min(ok, 8) }, (_, i) => <i key={i} />)}</span>{ok} в порядке</p>}
          </Card>
        )
      })}
    </div>
    {calm.length > 0 && <p className="pb-calm"><i aria-hidden="true" />Без проблем: {calm.map((c) => c.title).join(', ')}</p>}
  </>)
}

// ---------- по видам ----------

function Kinds({ open, hosts, inet }) {
  const place = new Map(groups(hosts).flatMap((g) => g.items.map((h) => [h.id, isNode(h) ? 'Узел' : g.title])))
  const cards = KINDS.map((k) => ({ ...k, list: open.filter((p) => kindOf(p) === k.id).sort(byUrgency) }))
  const calm = cards.filter((k) => !k.list.length && (k.calm || (k.id === 'inet' && inet?.status === 'ok')))
  return (
    <div className="pb-grid">
      {cards.filter((k) => k.list.length).sort(byTone).map((k) => (
        <Card key={k.id} id={`pb-${k.id}`} title={k.title} list={k.list} count>
          <More list={k.list}>{(p) => {
            const v = percent(p)
            return (
              <Link key={p.id} to={p.host.kind === 'inet' ? '/internet' : `/hosts/${p.host.id}`} className={`pb-row sev-${p.severity}`}>
                <b>{p.host.name}</b>{v != null && <strong>{v}%</strong>}
                {v != null && <span className="meter-track" aria-hidden="true"><span className="meter-fill" style={{ width: `${Math.min(v, 100)}%` }} /></span>}
                <span className="pb-what">{p.title}</span>
                <span className="pb-foot"><span>{place.get(p.host.id)}</span><Ago p={p} /></span><Ack p={p} />
              </Link>
            )
          }}</More>
        </Card>
      ))}
      {calm.length > 0 && <section className="pb-card pb-good" aria-label="Без проблем">
        {calm.map((k) => <p key={k.id}><Icon name="check" size={18} /><b>{k.title}</b><span>{k.calm || 'Работает'}</span></p>)}
      </section>}
    </div>
  )
}

// ---------- сводка одной строкой ----------

function Channels({ channels }) {
  return useWanReadings(channels).map((c) => {
    const load = c.rx != null && c.download_mbps ? Math.round((c.rx * 8) / (c.download_mbps * 1e4)) : null
    return (
      <Link key={`${c.host} ${c.iface}`} to="/internet" title="Приём и передача сейчас, в скобках доля тарифа на приём">
        {wanTitle(c)} {c.rx == null && c.tx == null ? 'нет замера' : <b>↓ {bitrate(c.rx)}{load != null && ` (${load}%)`} ↑ {bitrate(c.tx)}</b>}
      </Link>
    )
  })
}

export function Summary({ online, active, stopped, inet, pct, young, badDays, show }) {
  const m = inet?.last_metrics || {}
  const dot = (ok) => <i className={ok ? 'ok' : 'bad'} aria-hidden="true" />
  return (
    <div className="pb-sum">
      <button type="button" onClick={() => show('all')}>{dot(online === active)}На связи <b>{online} из {active}</b>{stopped > 0 && `, выключено ${stopped}`}</button>
      <button type="button" onClick={() => show('past')}>Доступность за 30 дней <b>{young ? 'мало данных' : pctText(pct)}</b>{!young && badDays > 0 && `, с простоями ${badDays} ${plural(badDays, 'день', 'дня', 'дней')}`}</button>
      {inet && inet.status !== 'stopped' && <Link to="/internet">{dot(inet.status === 'ok')}Интернет <b>{inet.status === 'waiting' ? 'проверяется' : m.inet_up !== 1 ? 'не работает' : `работает, ${ms(m.rtt5)}`}</b></Link>}
      {inet?.wan_channels?.length > 0 && <Channels channels={inet.wan_channels} />}
    </div>
  )
}

const VIEWS = [['place', 'Где'], ['kind', 'Что']]
export function readBoard() { try { return localStorage.getItem('sentra.board') === 'kind' ? 'kind' : 'place' } catch { return 'place' } }

export function BoardSwitch({ value, set }) {
  const pick = (v) => { set(v); try { localStorage.setItem('sentra.board', v) } catch { /* приватный режим */ } }
  return (
    <div className="toolbar" role="group" aria-label="Как разложить проблемы">
      {VIEWS.map(([v, t]) => <button key={v} type="button" className={value === v ? 'seg active' : 'seg'} aria-pressed={value === v} onClick={() => pick(v)}>{t}</button>)}
    </div>
  )
}

export default function ProblemBoard({ view, ...data }) {
  return <div className="pb">{view === 'kind' ? <Kinds {...data} /> : <Places {...data} />}</div>
}
