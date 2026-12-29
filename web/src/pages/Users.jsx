import { useCallback, useEffect, useState } from 'react'
import { api } from '../api.js'
import { ago } from '../format.js'
import { ROLES, roleName } from '../roles.js'

export default function Users({ me }) {
  const [list, setList] = useState(null)
  const [error, setError] = useState('')
  const [done, setDone] = useState('')
  const [reset, setReset] = useState(null) // кому задаём новый пароль

  const load = useCallback(() => api.users().then(setList).catch((e) => setError(e.message)), [])
  useEffect(() => { load() }, [load])

  async function act(fn, text) {
    setError('')
    setDone('')
    try { await fn(); setDone(text) } catch (e) { setError(e.message) }
    load()
  }
  const setRole = (u, role) => {
    if (role === 'admin' && !window.confirm(`Сделать ${u.login} администратором? Он сможет всё, в том числе удалять других пользователей.`)) return
    act(() => api.updateUser(u.id, { role }), `${u.login}: роль изменена на «${roleName(role)}».`)
  }
  const resetTFA = (u) => {
    if (window.confirm(`Сбросить двухфакторную проверку для ${u.login}? Это нужно, если пользователь потерял телефон. Он настроит её заново.`)) act(() => api.resetTwoFactor(u.id), `${u.login}: двухфакторная проверка сброшена.`)
  }
  const remove = (u) => {
    if (window.confirm(`Удалить пользователя ${u.login}? Он сразу потеряет доступ к Sentra. Отменить удаление нельзя.`)) act(() => api.deleteUser(u.id), `Пользователь ${u.login} удалён.`)
  }

  return (
    <div className="users">
      <h1 className="headline">Пользователи</h1>
      {error && <p className="banner critical" role="alert">{error}</p>}
      {done && <p className="banner ok" role="status">{done}</p>}
      {list && (
        <div className="tbl-box"><table>
          <thead><tr><th>Логин</th><th>Роль</th><th>Последний вход</th><th><span className="sr-only">Действия</span></th></tr></thead>
          <tbody>{list.map((u) => {
            const self = u.id === me.id
            return <tr key={u.id}>
              <td><b>{u.login}</b>{self && <span className="muted"> это вы</span>}</td>
              <td data-label="Роль">{self ? roleName(u.role) : (
                <select aria-label={`Роль: ${u.login}`} value={u.role} onChange={(e) => setRole(u, e.target.value)}>
                  {ROLES.map(([k, t]) => <option key={k} value={k}>{t}</option>)}</select>)}</td>
              <td data-label="Последний вход">{u.last_login ? ago(u.last_login) : 'нет данных'}</td>
              <td className="users-act">{!self && <>
                <button type="button" className="link-btn" onClick={() => { setReset(u); setDone(''); setError('') }}>Новый пароль</button>
                {u.two_factor && <button type="button" className="link-btn" onClick={() => resetTFA(u)}>Сбросить 2FA</button>}
                <button type="button" className="link-btn is-crit" onClick={() => remove(u)}>Удалить</button></>}</td>
            </tr>
          })}</tbody></table></div>
      )}
      {reset && <ResetPassword key={reset.id} user={reset} close={() => setReset(null)}
        done={() => { setReset(null); setDone(`Новый пароль для ${reset.login} сохранён. Передайте его пользователю: на всех устройствах нужно войти заново.`) }} />}
      <div className="users-cols">
        <NewUser created={(u) => { setError(''); setDone(`Пользователь ${u.login} создан, роль «${roleName(u.role)}».`); load() }} />
        <section aria-labelledby="roles-h"><h2 id="roles-h">Что могут роли</h2>
          <dl>{ROLES.map(([k, t, d]) => <div key={k}><dt>{t}</dt><dd>{d}</dd></div>)}</dl>
          <p className="muted small">Все роли видят все устройства. Новая роль действует сразу.</p></section>
      </div>
    </div>
  )
}

function ResetPassword({ user, close, done }) {
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function submit(e) {
    e.preventDefault()
    setBusy(true)
    try { await api.updateUser(user.id, { password }); done() } catch (err) { setError(err.message); setBusy(false) }
  }
  return (
    <form className="card form users-reset" onSubmit={submit}>
      <h2>Новый пароль для {user.login}</h2>
      <label>Пароль<input type="password" autoFocus value={password} onChange={(e) => setPassword(e.target.value)} minLength={8} maxLength={128} autoComplete="new-password" required />
        <span className="hint">От 8 до 128 символов. Пользователь выйдет из Sentra на всех устройствах.</span></label>
      {error && <p className="banner critical" role="alert">{error}</p>}
      <div><button className="btn primary" type="submit" disabled={busy}>Сохранить</button> <button className="btn" type="button" onClick={close}>Отмена</button></div>
    </form>
  )
}

function NewUser({ created }) {
  const empty = { login: '', password: '', again: '', role: 'viewer' }
  const [form, setForm] = useState(empty)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const set = (k) => (e) => setForm((f) => ({ ...f, [k]: e.target.value }))
  async function submit(event) {
    event.preventDefault()
    if (form.password !== form.again) { setError('Пароли не совпадают.'); return }
    setError('')
    setBusy(true)
    try { created(await api.createUser(form.login.trim(), form.password, form.role)); setForm(empty) } catch (err) { setError(err.message) }
    setBusy(false)
  }
  return (
    <form className="form" onSubmit={submit}>
      <h2>Создать пользователя</h2>
      <label>Логин<input value={form.login} onChange={set('login')} maxLength={64} autoComplete="off" spellCheck={false} required /></label>
      <label>Роль<select value={form.role} onChange={set('role')}>{ROLES.map(([k, t]) => <option key={k} value={k}>{t}</option>)}</select></label>
      <label>Пароль<input type="password" value={form.password} onChange={set('password')} minLength={8} maxLength={128} autoComplete="new-password" aria-describedby="new-user-password-hint" required />
        <span className="hint" id="new-user-password-hint">От 8 до 128 символов</span></label>
      <label>Повторите пароль<input type="password" value={form.again} onChange={set('again')} maxLength={128} autoComplete="new-password" required /></label>
      {error && <p className="banner critical" role="alert">{error}</p>}
      <div><button className="btn primary" type="submit" disabled={busy}>{busy ? 'Создаём…' : 'Создать пользователя'}</button></div>
    </form>
  )
}
