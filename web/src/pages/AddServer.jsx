import { useEffect, useRef, useState } from 'react'
import { api } from '../api.js'
import { Link } from '../App.jsx'
import { useHosts } from './Overview.jsx'
import { AddTabs } from './AddProxmox.jsx'

export default function AddServer({ inDialog = false }) {
  const [enroll, setEnroll] = useState(null)
  const [error, setError] = useState(null)
  const [copied, setCopied] = useState(false)
  const [platform, setPlatform] = useState('linux')
  const [publicTLS, setPublicTLS] = useState(false)
  const startedAt = useRef(Math.floor(Date.now() / 1000))
  const { hosts } = useHosts(5000)

  async function create() {
    setError(null)
    try {
      setEnroll(await api.enroll())
      startedAt.current = Math.floor(Date.now() / 1000) - 5
    } catch (e) { setError(e.message) }
  }

  useEffect(() => { create() }, [])

  const windows = platform === 'windows'
  const quotePS = (value) => `'${String(value).replaceAll("'", "''")}'`
  const command = !enroll ? '' : windows
    ? `powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\\Install-SentraAgent.ps1 -Server ${quotePS(enroll.server)} -Token ${quotePS(enroll.windows_token)}${publicTLS ? '' : ` -Pin ${quotePS(enroll.pin)}`}`
    : enroll.linux

  async function copy() {
    try {
      await navigator.clipboard.writeText(command)
    } catch {
      // http-страница или старый браузер: выделяем текст, чтобы скопировать вручную
      const r = document.createRange()
      r.selectNodeContents(document.getElementById('cmd'))
      const sel = window.getSelection(); sel.removeAllRanges(); sel.addRange(r)
      document.execCommand('copy')
    }
    setCopied(true)
    setTimeout(() => setCopied(false), 2000)
  }

  const fresh = (hosts || []).filter((h) => h.created_at >= startedAt.current || (h.last_seen && h.created_at >= startedAt.current))
  const until = enroll ? new Date((windows ? enroll.windows_expires_at : enroll.expires_at) * 1000).toLocaleString('ru-RU', { day: 'numeric', month: 'long', hour: '2-digit', minute: '2-digit' }) : ''

  return (
    <div className="narrow">
      {!inDialog && <h1 className="headline">Подключить сервер</h1>}
      <p className="lead">Агент отправляет данные на Sentra по HTTPS.</p>
      {!inDialog && <AddTabs current="server" />}

      <div className="tabs" aria-label="Операционная система сервера">
        <button className={`btn ${windows ? '' : 'primary'}`} type="button" aria-pressed={!windows} onClick={() => { setPlatform('linux'); setCopied(false) }}>Linux</button>{' '}
        <button className={`btn ${windows ? 'primary' : ''}`} type="button" aria-pressed={windows} onClick={() => { setPlatform('windows'); setCopied(false) }}>Windows x64</button>
      </div>

      <ol className="steps">
        <li>
          <h2>{windows ? 'Скачайте агент и установщик в одну папку' : 'Скопируйте команду'}</h2>
          {windows && (
            <>
              <p><a href="/download/sentra-agent-windows-amd64.exe" download>Агент Windows x64</a>{' · '}<a href="/download/Install-SentraAgent.ps1" download>Установщик PowerShell</a></p>
              <label><input type="checkbox" checked={publicTLS} onChange={(event) => { setPublicTLS(event.target.checked); setCopied(false) }} /> Адрес агента использует сертификат публичного центра сертификации</label>
            </>
          )}
          {error && <p className="banner critical">{error}</p>}
          {enroll && (
            <>
              <div className="cmd">
                <code id="cmd">{command}</code>
                <button className="btn primary" onClick={copy}>{copied ? 'Скопировано' : 'Копировать'}</button>
              </div>
              <p className="muted small">Команда действует до {until}. {windows ? 'Токен можно использовать один раз.' : 'По ней можно подключить несколько серверов.'} <button className="link-btn" onClick={create}>Создать новую команду</button></p>
            </>
          )}
        </li>
        <li>
          <h2>Выполните её на сервере</h2>
          {windows
            ? <p>Откройте Windows PowerShell от администратора и выполните команду в папке со скачанными файлами. Установщик запустит службу <code>SentraAgent</code>.</p>
            : <p>Выполните команду на Linux с systemd под пользователем с правами sudo. Скрипт скачает агент, проверит сертификат и запустит службу <code>sentra-agent</code>.</p>}
        </li>
        <li>
          <h2>Дождитесь появления сервера</h2>
          {fresh.length === 0 ? (
            <p className="waiting"><span className="pulse" aria-hidden="true" />Ждём подключения. Список обновляется сам.</p>
          ) : (
            <ul className="fresh">
              {fresh.map((h) => (
                <li key={h.id}>
                  <Link to={`/hosts/${h.id}`}>{h.name}</Link>
                  <span className="muted">{h.last_seen ? ' подключён, данные идут' : ' зарегистрирован, ждём первые данные'}</span>
                </li>
              ))}
            </ul>
          )}
        </li>
      </ol>

      <details className="help">
        <summary>Если что-то пошло не так</summary>
        <ul>
          <li><b>public key does not match pinned public key</b>: сервер открыл не эту панель. Проверьте адрес в команде.</li>
          <li><b>Токен подключения недействителен</b>: команда устарела, создайте новую.</li>
          <li><b>Could not connect</b>: сервер не видит панель. Проверьте, что порт 443 панели доступен с сервера.</li>
          {windows
            ? <li>Журнал агента: <code>{'%ProgramFiles%\\Sentra\\Agent\\agent.log'}</code></li>
            : <li>Журнал агента: <code>journalctl -u sentra-agent -n 50</code></li>}
        </ul>
      </details>
    </div>
  )
}
