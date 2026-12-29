import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import Icon from './Icons.jsx'
import { api } from './api.js'
import { can, roleName } from './roles.js'
import { ThemeButton } from './theme.jsx'
import Overview from './pages/Overview.jsx'
import HostPage from './pages/HostPage.jsx'
import AddEquipment from './pages/AddEquipment.jsx'
import Settings from './pages/Settings.jsx'
import Users from './pages/Users.jsx'
import Login from './pages/Login.jsx'
import Problems from './pages/Problems.jsx'
import Internet from './pages/Internet.jsx'
import NetMap from './pages/NetMap.jsx'
import Wall from './pages/Wall.jsx'
import Brief from './pages/Brief.jsx'

// вместе с терминалом загружается крупная библиотека, остальным страницам она не нужна
const Terminal = lazy(() => import('./pages/Terminal.jsx'))

// Минимальный роутер на History API: экранов немного.
export function navigate(to, { replace = false } = {}) {
  window.history[replace ? 'replaceState' : 'pushState']({}, '', to)
  window.dispatchEvent(new Event('sentra:nav'))
  window.scrollTo(0, 0)
}

export function Link({ to, children, onClick, ...rest }) {
  return (
    <a href={to} {...rest} onClick={(e) => {
      if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return
      e.preventDefault()
      navigate(to)
      onClick?.(e)
    }}>{children}</a>
  )
}

function usePath() {
  const [path, setPath] = useState(window.location.pathname)
  useEffect(() => {
    const on = () => setPath(window.location.pathname)
    window.addEventListener('popstate', on)
    window.addEventListener('sentra:nav', on)
    return () => { window.removeEventListener('popstate', on); window.removeEventListener('sentra:nav', on) }
  }, [])
  return path
}

export default function App() {
  const [user, setUser] = useState(undefined) // undefined — проверяем сессию
  const path = usePath()

  useEffect(() => {
    api.me().then(setUser).catch(() => setUser(null))
    const out = () => setUser(null)
    window.addEventListener('sentra:logout', out)
    // роль могли сменить, пока страница была открыта
    const fresh = () => api.me().then((u) => setUser((old) => (old && old.role === u.role ? old : u))).catch(() => {})
    window.addEventListener('focus', fresh)
    return () => { window.removeEventListener('sentra:logout', out); window.removeEventListener('focus', fresh) }
  }, [])

  const logout = useCallback(async () => {
    try { await api.logout() } catch { /* всё равно выходим */ }
    setUser(null)
    navigate('/')
  }, [])

  if (user === undefined) return null
  if (!user) return <Login onLogin={setUser} />
  if (path === '/wall') return <Wall />

  const term = path.match(/^\/terminal\/([^/]+)$/)
  if (term && can(user, 'engineer')) return <Suspense fallback={null}><Terminal id={decodeURIComponent(term[1])} /></Suspense>

  let page
  const host = path.match(/^\/hosts\/([a-z0-9_-]+)$/)
  const canManage = can(user, 'engineer')
  const isAdmin = can(user, 'admin')
  const adding = path === '/add' || path.startsWith('/add/')
  const catalog = canManage && adding
  if ((!isAdmin && path === '/users') || (!canManage && adding)) {
    page = <p className="banner critical" role="alert">{adding ? 'Подключать устройства могут инженер и администратор.' : 'Этот раздел доступен администратору.'}</p>
  } else if (term) page = <p className="banner critical" role="alert">Консоль устройств доступна инженеру и администратору.</p>
  else if (path === '/internet' || host?.[1] === 'internet') page = <Internet canManage={canManage} />
  else if (host) page = <HostPage key={host[1]} id={host[1]} canManage={canManage} canAck={can(user, 'operator')} />
  else if (catalog) page = <AddEquipment path={path} />
  else if (path === '/settings') page = <Settings canManage={canManage} />
  else if (path === '/users') page = <Users me={user} />
  else if (path === '/problems') page = <Problems canAck={can(user, 'operator')} />
  else if (path === '/map') page = <NetMap canManage={canManage} isAdmin={isAdmin} />
  else if (path === '/brief') page = <Brief />
  else page = <Overview canManage={canManage} />

  return (
    <div className="shell">
      {catalog ? <EquipmentNav /> : <TopNav path={path} user={user} logout={logout} canManage={canManage} />}
      <main className={catalog ? 'main equipment-main' : path === '/map' ? 'main map-main' : 'main'}>{page}</main>
    </div>
  )
}

function useOpenCount() {
  const [n, setN] = useState(0)
  useEffect(() => {
    let alive = true
    const load = () => api.problems('open').then((l) => alive && setN(l.length)).catch(() => {})
    load()
    const t = setInterval(load, 30000)
    return () => { alive = false; clearInterval(t) }
  }, [])
  return n
}

const sections = [
  ['/', 'grid', 'Обзор'],
  ['/problems', 'alert', 'Проблемы'],
  ['/map', 'network', 'Карта сети'],
  ['/internet', 'globe', 'Интернет'],
  ['/settings', 'gear', 'Настройки'],
]

// Выпадающее меню: закрывается по клику мимо и по Esc.
function usePop(sel) {
  const [open, setOpen] = useState(false)
  useEffect(() => {
    if (!open) return
    const close = (e) => { if (!e.target.closest?.(sel)) setOpen(false) }
    const esc = (e) => e.key === 'Escape' && setOpen(false)
    document.addEventListener('click', close)
    document.addEventListener('keydown', esc)
    return () => { document.removeEventListener('click', close); document.removeEventListener('keydown', esc) }
  }, [open, sel])
  return [open, setOpen]
}

function Brand() {
  return (
    <Link to="/" className="brand" aria-label="Sentra, обзор">
      <svg width="22" height="22" viewBox="0 0 32 32" aria-hidden="true"><circle cx="16" cy="16" r="11" fill="none" stroke="currentColor" strokeWidth="3.5" /><circle cx="16" cy="16" r="4" fill="currentColor" /></svg>
      Sentra
    </Link>
  )
}

function EquipmentNav() {
  return (
    <header className="topnav equipment-nav">
      <Brand />
      <button type="button" className="btn primary" onClick={() => document.getElementById('equipment-search')?.focus()}>
        <Icon name="plus" size={14} />Добавить
      </button>
    </header>
  )
}

// Верхнее меню: активный раздел подписан, остальные — иконки с подсказкой.
function TopNav({ path, user, logout, canManage }) {
  const open = useOpenCount()
  const [menu, setMenu] = usePop('.me-user')
  // счётчик виден и тогда, когда открыта другая вкладка
  useEffect(() => { document.title = open > 0 ? `(${open}) Sentra` : 'Sentra' }, [open])
  const inet = path === '/internet' || path === '/hosts/internet'
  const isOn = (to) => (to === '/internet' ? inet : to === '/' ? path === '/' || (path.startsWith('/hosts/') && !inet) : path === to)
  return (
    <header className="topnav">
      <Brand />
      <nav className="pillnav" aria-label="Разделы">
        {sections.map(([to, icon, label]) => {
          const on = isOn(to)
          return (
            <Link key={to} to={to} className={on ? 'pn active' : 'pn'} aria-current={on ? 'page' : undefined}>
              <Icon name={icon} size={19} /><span>{label}</span>
              {to === '/problems' && open > 0 && <i className="pn-count" aria-label={`открытых: ${open}`}>{open}</i>}
            </Link>
          )
        })}
      </nav>
      <div className="tn-right">
        <HostSearch />
        {canManage && (
          <Link to="/add" className="btn primary pill add-catalog" aria-label="Добавить">
            <Icon name="plus" size={18} /><span>Добавить</span>
          </Link>
        )}
        <ThemeButton />
        <div className="me me-user">
          <button className="avatar" aria-haspopup="menu" aria-expanded={menu} aria-label={`Пользователь ${user.login}`} onClick={() => setMenu((v) => !v)}>
            {user.login.slice(0, 1).toUpperCase()}
          </button>
          {menu && (
            <div className="me-pop" role="menu">
              <p><b>{user.login}</b><small>{roleName(user.role)}</small></p>
              <Link to="/wall" role="menuitem" onClick={() => setMenu(false)}><Icon name="grid" size={18} />Экран на стену</Link>
              <Link to="/brief" role="menuitem" onClick={() => setMenu(false)}><Icon name="check" size={18} />Сводка для директора</Link>
              <Link to="/settings" role="menuitem" onClick={() => setMenu(false)}><Icon name="gear" size={18} />Настройки</Link>
              {can(user, 'admin') && <Link to="/users" role="menuitem" onClick={() => setMenu(false)}><Icon name="plus" size={18} />Пользователи</Link>}
              <button role="menuitem" onClick={logout}><Icon name="logout" size={18} />Выйти</button>
            </div>
          )}
        </div>
      </div>
    </header>
  )
}

// Поиск по устройствам в шапке, Ctrl+K или ⌘K.
function HostSearch() {
  const [q, setQ] = useState('')
  const [list, setList] = useState(null)
  const [open, setOpen] = useState(false)
  const [sel, setSel] = useState(0)
  const ref = useRef(null)

  useEffect(() => {
    const on = (e) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); ref.current?.focus() }
    }
    window.addEventListener('keydown', on)
    return () => window.removeEventListener('keydown', on)
  }, [])

  const load = () => { if (!list) api.hosts().then(setList).catch(() => setList([])) }
  const needle = q.trim().toLowerCase()
  const found = !needle || !list ? [] : list.filter((h) =>
    [h.name, h.meta?.addr, h.meta?.ip, h.inventory?.hostname, ...(h.inventory?.ips || []), h.meta?.node,
      h.agent?.name, h.agent?.inventory?.hostname, ...(h.agent?.inventory?.ips || [])]
      .filter(Boolean).some((x) => String(x).toLowerCase().includes(needle))).slice(0, 8)

  const go = (h) => { setQ(''); setOpen(false); setList(null); ref.current?.blur(); navigate(`/hosts/${h.id}`) }
  const mac = /Mac|iPhone|iPad/.test(navigator.platform)

  return (
    <div className="search" onClick={() => ref.current?.focus()}>
      <Icon name="search" size={18} />
      <label className="sr-only" htmlFor="host-search">Поиск устройства</label>
      <input id="host-search" ref={ref} value={q} placeholder="Поиск…" autoComplete="off"
        onFocus={() => { load(); setOpen(true) }} onBlur={() => setTimeout(() => setOpen(false), 150)}
        onChange={(e) => { setQ(e.target.value); setSel(0); setOpen(true) }}
        onKeyDown={(e) => {
          if (e.key === 'ArrowDown') { e.preventDefault(); setSel((s) => Math.min(s + 1, found.length - 1)) }
          if (e.key === 'ArrowUp') { e.preventDefault(); setSel((s) => Math.max(s - 1, 0)) }
          if (e.key === 'Enter' && found[sel]) go(found[sel])
          if (e.key === 'Escape') { setQ(''); ref.current?.blur() }
        }} />
      <kbd>{mac ? '⌘K' : 'Ctrl K'}</kbd>
      {open && needle && list && (
        <div className="search-pop" role="listbox">
          {found.length === 0 ? <p className="muted">Ничего не нашлось</p> : found.map((h, i) => (
            <button key={h.id} role="option" aria-selected={i === sel} className={i === sel ? 'sel' : ''} onMouseDown={(e) => e.preventDefault()} onClick={() => go(h)}>
              <span className={`dot s-${h.status}`} aria-hidden="true" />{h.name}<small>{h.inventory?.ips?.[0] || h.agent?.inventory?.ips?.[0] || h.meta?.node || ''}</small>
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
