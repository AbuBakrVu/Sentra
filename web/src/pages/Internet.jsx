import { useEffect, useRef, useState } from 'react'
import { api } from '../api.js'
import Chart from '../Chart.jsx'
import AvailabilityBar, { pctText, pctTone } from '../Availability.jsx'
import { plural } from '../format.js'
import { duration, when } from './Problems.jsx'
import Fresh from '../Fresh.jsx'
import { marksFor } from '../marks.js'
import { SizePicker } from '../scale.jsx'

const rangeList = [['1h', '1 час'], ['6h', '6 часов'], ['24h', 'Сутки'], ['7d', 'Неделя'], ['30d', 'Месяц']]
const dayList = [[7, '7 дней'], [30, '30 дней'], [90, '90 дней']]

export const inetStatusText = {
  ok: 'Работает',
  warning: 'Работает с перебоями',
  critical: 'Недоступен',
  offline: 'Недоступен',
  waiting: 'Проверяем',
  stopped: 'Проверка выключена',
}

const causeText = {
  provider: 'Канал провайдера: роутер отвечал, внешние адреса нет',
  unknown: 'Не определена: адрес роутера не был указан',
  local: 'Локальная сеть: не отвечал роутер',
}

export const ms = (v) => (v == null ? '—' : `${v < 10 ? v.toLocaleString('ru-RU', { maximumFractionDigits: 1 }) : Math.round(v)} мс`)
export const lossText = (v) => (v == null ? '—' : `${v.toLocaleString('ru-RU', { maximumFractionDigits: 1 })}%`)

export function wanTitle(channel, deviceName = channel.device_name) {
  return channel.name || [deviceName, channel.iface].filter(Boolean).join(' · ')
}

function span(sec) {
  if (!sec) return '0 мин'
  return duration(0, sec)
}

export default function Internet({ canManage }) {
  const [d, setD] = useState(null)
  const [rep, setRep] = useState(null)
  const [error, setError] = useState(null)
  const [days, setDays] = useState(30)
  const [range, setRange] = useState(() => sessionStorage.getItem('sentra.range') || '1h')
  const [tick, setTick] = useState(0)
  const [probs, setProbs] = useState([])
  const [setup, setSetup] = useState(false)

  useEffect(() => {
    let alive = true
    const load = () => {
      api.inet().then((x) => alive && (setD(x), setError(null))).catch((e) => alive && setError(e.message))
      api.inetOutages(days).then((x) => alive && setRep(x)).catch(() => {})
      api.problems('all', 30, 'internet').then((l) => alive && setProbs(l)).catch(() => {})
    }
    load()
    const t = setInterval(() => { load(); setTick((n) => n + 1) }, 30000)
    return () => { alive = false; clearInterval(t) }
  }, [days])

  const pickRange = (r) => { setRange(r); try { sessionStorage.setItem('sentra.range', r) } catch { /* приватный режим */ } }

  if (error && !d) return <p className="banner critical">{error}</p>
  if (!d) return <p className="muted">Загружаем…</p>

  const h = d.host
  const channels = d.config.wan_channels || []
  const on = d.config.enabled && h && h.status !== 'stopped'
  const m = h?.last_metrics || {}
  const live = on && h.status !== 'waiting'
  const up = m.inet_up === 1
  const targets = m.targets || []

  return (
    <>
      <div className={`host-head tone-${on ? h.status : 'waiting'}`}>
        <h1 className="headline">Интернет</h1>
        <p className="lead">
          <span className={`badge s-${on ? h.status : 'stopped'}`}>{inetStatusText[on ? h.status : 'stopped']}</span>
          {on && h.issues.length > 0 && <span> {h.issues.join(', ')}</span>}
          {on && h.status === 'ok' && <span> Коробка каждые 30 секунд проверяет {d.config.router ? 'роутер и ' : ''}внешние адреса.</span>}
          {on && h.status === 'waiting' && <span> Первая проверка займёт до минуты.</span>}
          {!on && canManage && <span> Включите её в настройках ниже.</span>}
          {on && h.last_seen > 0 && <Fresh at={h.last_seen * 1000} label="Проверено" stale={90} />}
        </p>
      </div>

      {canManage && on && !d.config.router && (
        <p className="banner info">Укажите адрес роутера: тогда при сбое будет видно, виноват провайдер или сеть в офисе, и это попадёт в отчёт. <button type="button" className="link-btn" onClick={() => { setSetup(true); setTimeout(() => document.getElementById('inet-setup')?.scrollIntoView({ behavior: 'smooth' }), 50) }}>Открыть настройки</button></p>
      )}

      {on && (
        <>
          <div className="stats">
            <div className="stat">
              <h2>Сейчас</h2>
              <div className={`stat-val ${live && !up ? 'bad' : ''}`}>{!live ? '—' : up ? 'Работает' : 'Нет связи'}</div>
              <p>{d.method === 'tcp' ? 'проверка TCP-соединением: ping в этой системе недоступен' : 'проверка командой ping'}</p>
            </div>
            <div className="stat">
              <h2>Потери пакетов</h2>
              <div className={`stat-val ${m.loss5 > 15 ? 'bad' : m.loss5 > 3 ? 'lo' : ''}`}>{live && up ? lossText(m.loss5) : '—'}</div>
              <p>среднее за 5 минут, норма до 3%</p>
            </div>
            <div className="stat">
              <h2>Задержка</h2>
              <div className={`stat-val ${m.rtt5 > 400 ? 'bad' : m.rtt5 > 150 ? 'lo' : ''}`}>{live && up ? ms(m.rtt5) : '—'}</div>
              <p>среднее за 5 минут, норма до 150 мс</p>
            </div>
            <div className="stat">
              <h2>Перерывы за {days} {plural(days, 'день', 'дня', 'дней')}</h2>
              <div className={`stat-val ${rep?.outages.length ? 'lo' : ''}`}>{rep ? rep.outages.length : '—'}</div>
              <p>{rep?.outages.length ? `всего без интернета ${span(rep.down_seconds)}` : 'интернет не пропадал'}</p>
            </div>
          </div>

          {targets.length > 0 && (
            <section className="storages" aria-labelledby="tg-h">
              <h2 id="tg-h">Что проверяем</h2>
              <div className="tbl-box">
                <table>
                  <thead><tr><th>Адрес</th><th>Что это</th><th>Сейчас</th><th className="num">Потери</th><th className="num">Задержка</th></tr></thead>
                  <tbody>
                    {targets.map((t) => (
                      <tr key={t.name} className={t.up ? '' : 'row-critical'}>
                        <td><span className={`dot s-${t.up ? 'ok' : 'critical'}`} aria-hidden="true" /><b>{t.name}</b> <span className="muted">{t.addr}</span></td>
                        <td className="muted" data-label="Что это">{t.role === 'router' ? 'роутер в офисе' : 'адрес в интернете'}</td>
                        <td data-label="Сейчас">{t.up ? 'отвечает' : 'не отвечает'}{t.up && t.via === 'tcp' && d.method !== 'tcp' && <span className="muted"> (на ping молчит, проверен по TCP)</span>}</td>
                        <td className="num" data-label="Потери">{t.up && t.via === 'icmp' ? lossText(t.loss) : '—'}</td>
                        <td className="num" data-label="Задержка">{ms(t.rtt)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>
          )}

          <section className="host-av" aria-labelledby="iav-h">
            <div className="host-av-head"><h2 id="iav-h">Доступность за 30 дней</h2></div>
            <AvailabilityBar av={h.availability} />
          </section>

        </>
      )}
      {(on || channels.length > 0) && <>
          <div className="chart-tools">
            <div className="toolbar" role="group" aria-label="Период графиков">
              {rangeList.map(([r, label]) => (
                <button key={r} className={range === r ? 'seg active' : 'seg'} onClick={() => pickRange(r)}>{label}</button>
              ))}
            </div>
            <SizePicker kind="charts" label="Размер графиков" />
          </div>
          {channels.length > 0 && (
            <section aria-labelledby="wan-h" className="storages">
              <h2 id="wan-h">Интернет-трафик</h2>
              <div className="charts">
                {channels.map((channel) => {
                  const reading = h?.wan_channels?.find((item) => item.host === channel.host && item.iface === channel.iface)
                  return <Chart key={JSON.stringify([channel.host, channel.iface])}
                    hostId={channel.host} iface={channel.iface} metric="net" range={range} refreshKey={tick}
                    title={wanTitle(channel, reading?.device_name)} />
                })}
              </div>
            </section>
          )}
          {on && <div className="charts">
            <Chart hostId="internet" metric="inet_rtt" range={range} refreshKey={tick} title="Задержка" marks={marksFor('inet_rtt', probs)} />
            <Chart hostId="internet" metric="inet_loss" range={range} refreshKey={tick} title="Потери пакетов" marks={marksFor('inet_loss', probs)} />
          </div>}
      </>}

      {on && channels.length > 1 && <p className="muted small">Проверка доступности и журнал перерывов относятся к маршруту выхода Sentra в интернет.</p>}
      {rep && (on || rep.outages.length > 0) && (
        <section className="inet-outages" aria-labelledby="out-h">
          <div className="dev-head">
            <h2 id="out-h">Журнал перерывов</h2>
            <div className="toolbar" role="group" aria-label="Период журнала">
              {dayList.map(([n, label]) => (
                <button key={n} className={days === n ? 'seg active' : 'seg'} onClick={() => { setRep(null); setDays(n) }}>{label}</button>
              ))}
            </div>
            <a className="btn" href={`/api/inet/report.csv?days=${days}`} download>Скачать отчёт для провайдера</a>
          </div>
          {rep.outages.length === 0 ? (
            <p className="muted">За этот период интернет не пропадал. Перерыв попадает в журнал, если две проверки подряд не получили ответа, то есть длится от 30 секунд.</p>
          ) : (
            <>
              <p className="inet-sum">
                Без интернета <b>{span(rep.down_seconds)}</b>
                {rep.provider_seconds > 0 && <>, из них <b>{span(rep.provider_seconds)}</b> роутер отвечал, а внешние адреса нет</>}
                {rep.local_seconds > 0 && <>, <b>{span(rep.local_seconds)}</b> не отвечал сам роутер</>}
                . {rep.young ? 'Процент доступности появится через сутки наблюдения.' : <>Доступность <b className={`pct ${pctTone(rep.pct)}`}>{pctText(rep.pct)}</b>.</>}
              </p>
              <div className="tbl-box">
                <table className="prob-table">
                  <thead><tr><th>Началось</th><th>Закончилось</th><th>Длилось</th><th>Причина</th></tr></thead>
                  <tbody>
                    {rep.outages.map((o) => (
                      <tr key={o.id} className={o.closed_at ? '' : 'open-2'}>
                        <td className="nowrap">{when(o.opened_at)}</td>
                        <td className="nowrap" data-label="Закончилось">{o.closed_at ? when(o.closed_at) : 'продолжается'}</td>
                        <td className="nowrap" data-label="Длилось">{duration(o.opened_at, o.closed_at)}</td>
                        <td className="wrap" data-label="Причина">{causeText[o.cause]}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </>
          )}
          <p className="muted small">Отчёт открывается в Excel. Время, когда сама коробка была выключена, в журнал не попадает: в эти минуты проверок не было.</p>
        </section>
      )}

      {canManage && (
        <details className="help inet-setup" id="inet-setup" open={setup || !on} onToggle={(e) => setSetup(e.currentTarget.open)}>
          <summary>Настройки проверки</summary>
          <InetSettings config={d.config} onSaved={(config) => { setD({ ...d, config }); api.inet().then(setD).catch(() => {}) }} />
        </details>
      )}
    </>
  )
}

export function InternetSetup() {
  const [config, setConfig] = useState(null)
  const [error, setError] = useState('')

  useEffect(() => {
    let active = true
    api.inet().then((data) => { if (active) setConfig(data.config) })
      .catch((err) => { if (active) setError(err.message) })
    return () => { active = false }
  }, [])

  return (
    <ol className="steps equipment-setup-columns">
      <li>
        <h2>Укажите, что проверять</h2>
        <p>Добавьте адрес офисного роутера и внешние адреса. По ответам роутера Sentra сможет отличить сбой в офисной сети от сбоя у провайдера.</p>
      </li>
      <li>
        <h2>Настройте проверку</h2>
        {error && <p className="banner critical" role="alert">{error}</p>}
        {config ? <InetSettings config={config} /> : !error && <p className="muted" role="status">Загружаем настройки…</p>}
      </li>
    </ol>
  )
}

function InetSettings({ config, onSaved }) {
  const [enabled, setEnabled] = useState(config.enabled)
  const [router, setRouter] = useState(config.router || '')
  const [targets, setTargets] = useState(config.targets)
  const [msg, setMsg] = useState(null)
  const [busy, setBusy] = useState(false)

  const [devices, setDevices] = useState([])
  const [deviceError, setDeviceError] = useState('')
  const [channels, setChannels] = useState(() => (config.wan_channels || []).map((channel, key) => ({ ...channel, key })))
  const nextChannelKey = useRef(channels.length)
  const editChannel = (key, changes) => {
    setChannels((current) => current.map((channel) => channel.key === key ? { ...channel, ...changes } : channel))
  }

  useEffect(() => {
    let alive = true
    api.hosts().then((items) => { if (alive) setDevices(items.filter((h) => h.kind === 'snmp')) })
      .catch((err) => { if (alive) setDeviceError(err.message) })
    return () => { alive = false }
  }, [])
  const edit = (i, k, v) => setTargets(targets.map((t, j) => (j === i ? { ...t, [k]: v } : t)))

  async function submit(e) {
    e.preventDefault()
    setBusy(true); setMsg(null)
    try {
      const wan_channels = channels.map(({ name, host, iface, download_mbps, upload_mbps }) => ({
        name, host, iface, download_mbps: Number(download_mbps), upload_mbps: Number(upload_mbps),
      }))
      const r = await api.inetSave({ enabled, router, targets, wan_channels })
      setTargets(r.config.targets)
      setMsg({ tone: 'ok', text: 'Настройки сохранены.' })
      onSaved?.(r.config)
    } catch (err) { setMsg({ tone: 'critical', text: err.message }) }
    setBusy(false)
  }

  return (
    <form className="form wide-form inet-form" onSubmit={submit}>
      <label className="check"><input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />Проверять интернет-канал</label>
      <label>Адрес роутера в офисе
        <input value={router} onChange={(e) => setRouter(e.target.value)} placeholder="например 192.168.1.1" maxLength={253} inputMode="url" autoComplete="off" />
        <span className="hint">Необязательно. С ним видно, где сбой: у провайдера или внутри офиса.</span>
      </label>
      <fieldset className="tgts">
        <legend>Внешние адреса</legend>
        {targets.map((t, i) => (
          <div className="tgt-row" key={i}>
            <input aria-label="Название" value={t.name} onChange={(e) => edit(i, 'name', e.target.value)} placeholder="Название" maxLength={30} />
            <input aria-label="Адрес" value={t.addr} onChange={(e) => edit(i, 'addr', e.target.value)} placeholder="IP или имя сайта" maxLength={253} required autoComplete="off" />
            <button type="button" className="btn small-btn" disabled={targets.length === 1} onClick={() => setTargets(targets.filter((_, j) => j !== i))}>Убрать</button>
          </div>
        ))}
        {targets.length < 5 && <button type="button" className="link-btn" onClick={() => setTargets([...targets, { name: '', addr: '' }])}>Добавить адрес</button>}
        <span className="hint">Интернет считается недоступным, только когда не отвечает ни один из них. Один заблокированный адрес картину не портит.</span>
      </fieldset>
      <fieldset className="tgts">
        <legend>Интернет-трафик</legend>
        {deviceError && <p className="muted" role="alert">{deviceError}</p>}
        {channels.map((channel, i) => (
          <WANFields key={channel.key} channel={channel} number={i + 1} devices={devices}
            edit={(changes) => editChannel(channel.key, changes)}
            remove={() => setChannels((current) => current.filter((item) => item.key !== channel.key))} />
        ))}
        {channels.length < 3 && <button type="button" className="link-btn" onClick={() => {
          const key = nextChannelKey.current++
          setChannels((current) => [...current, { key, name: '', host: '', iface: '', download_mbps: '', upload_mbps: '' }])
        }}>Добавить канал</button>}
        {channels.length > 0 && <span className="hint">Укажите скорости по договору, чтобы видеть процент загрузки на обзоре.</span>}
      </fieldset>
      {msg && <p className={`banner ${msg.tone}`}>{msg.text}</p>}
      <button className="btn primary" type="submit" disabled={busy}>Сохранить</button>
    </form>
  )
}

function WANFields({ channel, number, devices, edit, remove }) {
  const device = devices.find((h) => h.id === channel.host)
  const ports = device?.meta?.ifaces || []
  const portKey = (port) => port.traffic_label || port.name
  return (
    <fieldset className="tgts inet-wan-fields">
      <legend>Канал {number}</legend>
      <label>Название канала
        <input maxLength={40} value={channel.name || ''} onChange={(e) => edit({ name: e.target.value })} />
      </label>
      <label>Шлюз SNMP
        <select required value={channel.host} onChange={(e) => edit({ host: e.target.value, iface: '' })}>
          <option value="">Выберите устройство</option>
          {channel.host && !device && <option value={channel.host}>{channel.host}</option>}
          {devices.map((h) => <option key={h.id} value={h.id}>{h.name}</option>)}
        </select>
      </label>
      {channel.host && <label>WAN-интерфейс
        <select required value={channel.iface} onChange={(e) => edit({ iface: e.target.value })}>
          <option value="">Выберите интерфейс</option>
          {channel.iface && !ports.some((p) => portKey(p) === channel.iface) &&
            <option value={channel.iface}>{channel.iface} (нет данных)</option>}
          {ports.map((p) => <option key={portKey(p)} value={portKey(p)}>{portKey(p)}{p.alias && p.alias !== p.name ? ' · ' + p.alias : ''}</option>)}
        </select>
      </label>}
      <label>Приём по тарифу, Мбит/с
        <input type="number" min="0" step="any" value={channel.download_mbps || ''} onChange={(e) => edit({ download_mbps: e.target.value })} />
      </label>
      <label>Передача по тарифу, Мбит/с
        <input type="number" min="0" step="any" value={channel.upload_mbps || ''} onChange={(e) => edit({ upload_mbps: e.target.value })} />
      </label>
      <button type="button" className="link-btn" onClick={remove}>Убрать канал</button>
    </fieldset>
  )
}
