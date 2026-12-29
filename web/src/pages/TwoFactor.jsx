import { useEffect, useMemo, useState } from 'react'
import { renderSVG } from 'uqr'
import { api } from '../api.js'

export function CodeInput({ value, onChange, autoFocus = true }) {
  return (
    <label>Код из приложения
      <input className="code-input" value={value} onChange={(e) => onChange(e.target.value.replace(/\D/g, '').slice(0, 6))}
        inputMode="numeric" autoComplete="one-time-code" placeholder="000000" autoFocus={autoFocus} required />
      <span className="hint">6 цифр из приложения на телефоне. Каждый код подходит один раз.</span></label>
  )
}

// Привязка телефона: пароль от Sentra, затем QR-код и первый код из приложения.
export function TwoFactorSetup({ intro, close, done }) {
  const [password, setPassword] = useState('')
  const [setup, setSetup] = useState(null)
  const [code, setCode] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const qr = useMemo(() => setup && `data:image/svg+xml;utf8,${encodeURIComponent(renderSVG(setup.uri, { border: 2 }))}`, [setup])
  async function submit(e) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      if (!setup) { setSetup(await api.twoFactorSetup(password)); setPassword('') } else { await api.twoFactorConfirm(code); done(); return }
    } catch (err) { setError(err.message); setCode('') }
    setBusy(false)
  }
  return (
    <form className="form" onSubmit={submit}>
      {!setup ? <>
        {intro && <p className="small">{intro}</p>}
        <label>Ваш пароль от Sentra<input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" autoFocus required /></label>
      </> : <>
        <p className="small">Отсканируйте QR-код приложением для кодов: Google Authenticator, Яндекс Ключ, Microsoft Authenticator или другим.</p>
        <img className="qr" src={qr} width="200" height="200" alt="QR-код для приложения" />
        <p className="small">Не получается отсканировать? Введите ключ вручную: <code className="key">{setup.secret.match(/.{1,4}/g).join(' ')}</code></p>
        <CodeInput value={code} onChange={setCode} />
      </>}
      {error && <p className="banner critical" role="alert">{error}</p>}
      <div className="dev-acts"><button className="btn primary" type="submit" disabled={busy || (setup && code.length !== 6)}>{setup ? 'Включить' : 'Продолжить'}</button>
        <button className="btn" type="button" onClick={close}>Отмена</button></div>
    </form>
  )
}

export function TwoFactorSettings() {
  const [on, setOn] = useState(null)
  const [mode, setMode] = useState('') // on, off
  const [msg, setMsg] = useState(null)
  const load = () => api.twoFactor().then((r) => setOn(r.enabled)).catch((e) => setMsg({ tone: 'critical', text: e.message }))
  useEffect(() => { load() }, [])
  const finish = (enabled, text) => { setOn(enabled); setMode(''); setMsg({ tone: 'ok', text }) }
  return (
    <section className="set-theme" aria-labelledby="tfa-h">
      <h2 id="tfa-h">Двухфакторная проверка</h2>
      {msg && <p className={`banner ${msg.tone}`} role="status">{msg.text}</p>}
      {on !== null && !mode && <>
        <p className="small">{on ? 'Включена. Sentra спрашивает код из приложения, когда вы открываете логин и пароль устройства.'
          : 'Выключена. Без неё нельзя открыть сохранённые логины и пароли устройств.'}</p>
        <button type="button" className={on ? 'btn' : 'btn primary'} onClick={() => { setMode(on ? 'off' : 'on'); setMsg(null) }}>{on ? 'Выключить' : 'Включить'}</button>
      </>}
      {mode === 'on' && <TwoFactorSetup close={() => setMode('')} done={() => finish(true, 'Двухфакторная проверка включена.')} />}
      {mode === 'off' && <TurnOff close={() => setMode('')} done={() => finish(false, 'Двухфакторная проверка выключена.')} />}
    </section>
  )
}

function TurnOff({ close, done }) {
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function submit(e) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try { await api.twoFactorDisable(password, code); done() } catch (err) { setError(err.message); setCode(''); setBusy(false) }
  }
  return (
    <form className="form" onSubmit={submit}>
      <label>Ваш пароль от Sentra<input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" autoFocus required /></label>
      <CodeInput value={code} onChange={setCode} autoFocus={false} />
      <p className="muted small">Потеряли телефон? Другой администратор может сбросить проверку в разделе «Пользователи».</p>
      {error && <p className="banner critical" role="alert">{error}</p>}
      <div className="dev-acts"><button className="btn danger-btn" type="submit" disabled={busy || code.length !== 6}>Выключить</button>
        <button className="btn" type="button" onClick={close}>Отмена</button></div>
    </form>
  )
}
