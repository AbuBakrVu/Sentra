import { useEffect, useState } from 'react'
import { api } from '../api.js'
import { bitrate, bytes } from '../format.js'

const serviceStates = ['Не найдена', 'Остановлена', 'Запускается', 'Останавливается', 'Работает', 'Возобновляется', 'Приостанавливается', 'Приостановлена']
const diskStates = ['Нет данных', 'Исправен', 'Предупреждение', 'Неисправен']
const eventLevels = { 1: 'Критическое', 2: 'Ошибка', 3: 'Предупреждение' }
const precision = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 2 })
const number = (n, unit = '') => n == null ? '—' : `${precision.format(n)}${unit}`
const speed = (n) => n == null ? '—' : `${bytes(n)}/с`

export default function WindowsDetails({ id, metrics, tick, canManage }) {
  const [events, setEvents] = useState(null)
  const [error, setError] = useState('')
  useEffect(() => {
    if (!canManage) return
    let alive = true
    api.windowsEvents(id).then((data) => {
      if (alive) { setEvents(data); setError('') }
    }).catch((err) => { if (alive) setError(err.message) })
    return () => { alive = false }
  }, [id, canManage, tick])

  return (
    <>
      <WindowsTable title="Службы Windows" columns={['Имя', 'Состояние']} rows={Object.entries(metrics.windows_services || {}).map(([name, state]) => [name, name, serviceStates[state] || 'Неизвестно'])} />
      <WindowsTable title="Физические диски" columns={['Диск', 'Шина', 'Состояние', 'Температура', 'Износ', 'Ошибки чтения / записи']} empty="Windows пока не передала данные о накопителях." rows={Object.entries(metrics.windows_physical_disks || {}).map(([key, d]) => [
        key, d.name || key, d.bus || '—', diskStates[d.windows_disk_health] || 'Нет данных',
        number(d.windows_disk_temperature_celsius, ' °C'), number(d.windows_disk_wear_percent, '%'),
        `${number(d.windows_disk_uncorrected_read_errors)} / ${number(d.windows_disk_uncorrected_write_errors)}`,
      ])} />
      <WindowsTable title="Загрузка дисков" columns={['Том', 'Чтение', 'Запись', 'Задержка чтения', 'Задержка записи']} rows={Object.entries(metrics.windows_disk_io || {}).map(([name, d]) => [
        name, name, speed(d.windows_disk_read_bytes_per_sec), speed(d.windows_disk_write_bytes_per_sec),
        number(d.windows_disk_read_latency_ms, ' мс'), number(d.windows_disk_write_latency_ms, ' мс'),
      ])} />
      <WindowsTable title="Сетевые интерфейсы" columns={['Интерфейс', 'Приём', 'Передача', 'Ошибок/с']} rows={Object.entries(metrics.windows_network || {}).map(([name, n]) => [
        name, name, bitrate(n.net_rx_bytes_per_sec), bitrate(n.net_tx_bytes_per_sec), number(n.net_errors_per_sec),
      ])} />
      {canManage && <WindowsTable title="События Windows" columns={['Время', 'Журнал', 'Уровень', 'Код', 'Источник', 'Сообщение']} empty={error || (events ? 'Нет полученных событий.' : 'Загружаем события…')} rows={(events || []).map((e) => [
        `${e.channel}:${e.record_id}:${e.ts}`, new Date(e.ts).toLocaleString('ru-RU'), e.channel,
        eventLevels[e.level] || '—', e.event_id, e.provider, e.message ? <details><summary>Открыть</summary>{e.message}</details> : '—',
      ])} />}
    </>
  )
}

function WindowsTable({ title, columns, rows, empty }) {
  if (!rows.length && !empty) return null
  return (
    <section className="storages">
      <h2>{title}</h2>
      {rows.length === 0 ? <p className="muted small">{empty}</p> : (
        <div className="tbl-box">
          <table>
            <thead><tr>{columns.map((column) => <th scope="col" key={column}>{column}</th>)}</tr></thead>
            <tbody>{rows.map(([key, ...cells]) => <tr key={key}>{cells.map((value, i) => <td key={columns[i]} data-label={columns[i]}>{value}</td>)}</tr>)}</tbody>
          </table>
        </div>
      )}
    </section>
  )
}
