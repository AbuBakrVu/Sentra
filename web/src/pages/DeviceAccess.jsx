import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../api.js'
import { ago } from '../format.js'
import { CodeInput, TwoFactorSetup } from './TwoFactor.jsx'

const SHOW_FOR = 60 // секунд логин и пароль видны на экране

// Описание, которое ввёл человек. Читают все, меняют инженер и администратор.
export function DeviceNote({ id, note = '', canManage, saved }) {
  const [text, setText] = useState(null) // null — не редактируем
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function submit(e) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try { saved((await api.setNote(id, text)).note); setText(null) } catch (err) { setError(err.message) }
    setBusy(false)
  }
  if (!note && !canManage) return null
  return (
    <section className="host-av dev-note" aria-labelledby="note-h">
      <div className="host-av-head">
        <h2 id="note-h">Описание</h2>
        {canManage && text === null && <button type="button" className="btn small-btn" onClick={() => setText(note)}>{note ? 'Изменить' : 'Добавить описание'}</button>}
      </div>
      {text === null ? <p className={note ? 'dev-text' : 'muted small'}>{note || 'Где стоит, за что отвечает, к кому обращаться. Описание видят все пользователи, пароли сюда не пишите.'}</p> : (
        <form className="form" onSubmit={submit}>
          <label><span className="sr-only">Описание</span>
            <textarea rows={4} maxLength={2000} autoFocus value={text} onChange={(e) => setText(e.target.value)} />
            <span className="hint">Видят все пользователи Sentra. До 2000 символов.</span></label>
          {error && <p className="banner critical" role="alert">{error}</p>}
          <div className="dev-acts"><button className="btn primary" type="submit" disabled={busy}>Сохранить</button>
            <button className="btn" type="button" onClick={() => { setText(null); setError('') }}>Отмена</button></div>
        </form>
      )}
    </section>
  )
}

// Логин и пароль устройства. Сервер отдаёт их только после кода из приложения.
export function DeviceCredentials({ id }) {
  const [info, setInfo] = useState(null)
  const [mode, setMode] = useState('') // edit, code, setup
  const [open, setOpen] = useState(null)
  const [error, setError] = useState('')
  const load = useCallback(() => api.credentials(id).then(setInfo).catch((e) => setError(e.message)), [id])
  useEffect(() => { load() }, [load])
  const hide = useCallback(() => setOpen(null), [])
  const go = (m) => { setMode(m); setOpen(null); setError('') }

  async function remove() {
    if (!window.confirm('Удалить сохранённые логин и пароль? На самом устройстве ничего не изменится.')) return
    go('')
    try { await api.deleteCredentials(id); await load() } catch (e) { setError(e.message) }
  }

  return (
    <section className="host-av dev-cred" aria-labelledby="cred-h">
      <div className="host-av-head">
        <h2 id="cred-h">Логин и пароль</h2>
        {info && !mode && !open && <div className="dev-acts">
          {info.saved && <button type="button" className="btn small-btn primary" onClick={() => go(info.two_factor ? 'code' : 'setup')}>Показать</button>}
          <button type="button" className="btn small-btn" onClick={() => go('edit')}>{info.saved ? 'Заменить' : 'Добавить'}</button>
          {info.saved && <button type="button" className="btn small-btn danger-btn" onClick={remove}>Удалить</button>}
        </div>}
      </div>
      {error && <p className="banner critical" role="alert">{error}</p>}
      {info && !mode && !open && <p className="muted small">{info.saved
        ? `Сохранены в зашифрованном виде: ${info.updated_by}, ${ago(info.updated_at)}. Чтобы открыть, нужен код двухфакторной проверки.`
        : 'Не сохранены. Их увидят только инженер и администратор, после кода двухфакторной проверки.'}</p>}
      {mode === 'edit' && <EditCredentials id={id} saved={info?.saved} close={() => go('')} done={() => { go(''); load() }} />}
      {mode === 'setup' && <TwoFactorSetup close={() => go('')} done={() => { load(); go('code') }}
        intro="Логин и пароль открываются по коду из приложения на телефоне. Включите двухфакторную проверку, это нужно один раз." />}
      {mode === 'code' && <Reveal id={id} close={() => go('')} done={(c) => { go(''); setOpen(c) }} off={() => go('setup')} />}
      {open && <Opened cred={open} hide={hide} />}
    </section>
  )
}

function Reveal({ id, close, done, off }) {
  const [code, setCode] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function submit(e) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try { done(await api.revealCredentials(id, code)) } catch (err) {
      if (err.code === '2fa_off') return off()
      setError(err.message)
      setCode('')
      setBusy(false)
    }
  }
  return (
    <form className="form" onSubmit={submit}>
      <CodeInput value={code} onChange={setCode} />
      {error && <p className="banner critical" role="alert">{error}</p>}
      <div className="dev-acts"><button className="btn primary" type="submit" disabled={busy || code.length !== 6}>Открыть</button>
        <button className="btn" type="button" onClick={close}>Отмена</button></div>
    </form>
  )
}

function Opened({ cred, hide }) {
  const [left, setLeft] = useState(SHOW_FOR)
  useEffect(() => {
    const until = Date.now() + SHOW_FOR * 1000 // вкладка могла быть в фоне, поэтому считаем по часам
    const t = setInterval(() => {
      const s = Math.ceil((until - Date.now()) / 1000)
      if (s <= 0) hide()
      else setLeft(s)
    }, 500)
    return () => clearInterval(t)
  }, [hide])
  return (<>
    <dl className="dev-open">
      {cred.login && <Secret label="Логин" value={cred.login} />}
      <Secret label="Пароль" value={cred.password} />
    </dl>
    <p className="muted small">Скроются через {left} с. <button type="button" className="link-btn" onClick={hide}>Скрыть сейчас</button></p>
  </>)
}

function Secret({ label, value }) {
  const [done, setDone] = useState('')
  const ref = useRef(null)
  async function copy() {
    try { await navigator.clipboard.writeText(value); setDone('Скопировано') } catch {
      window.getSelection()?.selectAllChildren(ref.current) // буфер недоступен: выделяем, дальше Ctrl+C
      setDone('Нажмите Ctrl+C')
    }
  }
  return <div><dt>{label}</dt><dd><code ref={ref}>{value}</code>
    <button type="button" className="btn small-btn" aria-label={`Скопировать: ${label.toLowerCase()}`} onClick={copy}>{done || 'Скопировать'}</button></dd></div>
}

function EditCredentials({ id, saved, close, done }) {
  const [login, setLogin] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function submit(e) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try { await api.saveCredentials(id, login, password); done() } catch (err) { setError(err.message); setBusy(false) }
  }
  return (
    <form className="form" onSubmit={submit} autoComplete="off">
      {saved && <p className="muted small">Новые логин и пароль заменят сохранённые.</p>}
      <label>Логин<input value={login} onChange={(e) => setLogin(e.target.value)} maxLength={128} autoFocus autoComplete="off" autoCapitalize="none" spellCheck={false} />
        <span className="hint">Оставьте пустым, если устройство спрашивает только пароль.</span></label>
      <label>Пароль<input type="password" value={password} onChange={(e) => setPassword(e.target.value)} maxLength={256} autoComplete="new-password" required /></label>
      {error && <p className="banner critical" role="alert">{error}</p>}
      <div className="dev-acts"><button className="btn primary" type="submit" disabled={busy}>Сохранить</button>
        <button className="btn" type="button" onClick={close}>Отмена</button></div>
    </form>
  )
}
