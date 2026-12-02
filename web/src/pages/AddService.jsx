import { useState } from 'react'
import { Link, navigate } from '../App.jsx'
import { api } from '../api.js'

export default function AddService({ inDialog }) {
  const [protocol, setProtocol] = useState('http')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const isHTTP = protocol === 'http'

  async function submit(event) {
    event.preventDefault()
    if (busy) return
    const data = new FormData(event.currentTarget)
    setBusy(true)
    setError('')
    try {
      const service = await api.addService({
        name: data.get('name').trim(),
        protocol,
        target: data.get('target').trim(),
        interval: Number(data.get('interval')),
      })
      navigate('/hosts/' + service.id)
    } catch (err) {
      setError(err.message)
      setBusy(false)
    }
  }

  return <div className="narrow">
    {!inDialog && <><Link className="back" to="/">Все устройства</Link><h1 className="headline">Добавить службу</h1></>}
    <form className="form wide-form" onSubmit={submit}>
      <label>Название службы<input name="name" required maxLength={100} placeholder="Портал, база данных…" /></label>
      <label>Тип проверки
        <select value={protocol} onChange={(event) => setProtocol(event.target.value)} disabled={busy}>
          <option value="http">HTTP / HTTPS</option>
          <option value="tcp">TCP-порт</option>
        </select>
      </label>
      <label>{isHTTP ? 'URL службы' : 'Адрес и порт'}
        <input key={protocol} name="target" required maxLength={2048} autoComplete="off" spellCheck={false}
          placeholder={isHTTP ? 'https://example.com/health' : '192.168.1.10:443'} />
        <span className="hint">{isHTTP ? 'Доступность по HTTP: код ответа 2xx или 3xx.' : 'Доступность по TCP: успешное подключение к указанному порту.'}</span>
      </label>
      <label>Интервал проверки
        <select name="interval" defaultValue="30">
          <option value="10">10 секунд</option>
          <option value="30">30 секунд</option>
          <option value="60">1 минута</option>
          <option value="300">5 минут</option>
          <option value="600">10 минут</option>
        </select>
      </label>
      {error && <p className="banner critical" role="alert">{error}</p>}
      <button className="btn primary" type="submit" disabled={busy}>{busy ? 'Добавляем…' : 'Добавить службу'}</button>
    </form>
  </div>
}
