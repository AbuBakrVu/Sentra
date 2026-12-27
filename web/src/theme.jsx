import { useEffect, useState } from 'react'
import Icon from './Icons.jsx'

// Тема: светлая, тёмная или как в системе. Выбор хранится в браузере.
// Первый раз её ставит короткий скрипт в index.html, до загрузки стилей и
// приложения, чтобы страница не мигала светлым.

const KEY = 'sentra.theme'
const EVENT = 'sentra:theme'
const system = window.matchMedia('(prefers-color-scheme: dark)')
export const THEMES = [['light', 'Светлая'], ['dark', 'Тёмная'], ['auto', 'Как в системе']]

function saved() {
  try {
    const v = localStorage.getItem(KEY)
    return v === 'light' || v === 'dark' ? v : 'auto'
  } catch { return 'auto' }
}
let mode = saved()
const resolve = () => (mode === 'auto' ? (system.matches ? 'dark' : 'light') : mode)

function apply() {
  document.documentElement.dataset.theme = resolve()
  window.dispatchEvent(new Event(EVENT))
}
system.addEventListener('change', apply)
window.addEventListener('storage', (e) => { if (e.key === KEY || e.key === null) { mode = saved(); apply() } })

export function setTheme(v) {
  mode = v
  try { v === 'auto' ? localStorage.removeItem(KEY) : localStorage.setItem(KEY, v) } catch { /* приватный режим */ }
  apply()
}

// { mode — что выбрал человек, theme — что на экране: light или dark }
export function useTheme() {
  const [state, set] = useState(() => ({ mode, theme: resolve() }))
  useEffect(() => {
    const on = () => set({ mode, theme: resolve() })
    on()
    window.addEventListener(EVENT, on)
    return () => window.removeEventListener(EVENT, on)
  }, [])
  return state
}

export function ThemeButton() {
  const { theme } = useTheme()
  const next = theme === 'dark' ? 'light' : 'dark'
  const label = next === 'dark' ? 'Включить тёмную тему' : 'Включить светлую тему'
  return <button type="button" className="icon-btn theme-btn" aria-label={label} title={label} onClick={() => setTheme(next)}><Icon name={next === 'dark' ? 'moon' : 'sun'} size={19} /></button>
}

export function ThemePicker() {
  const { mode: current } = useTheme()
  return (
    <div className="toolbar" role="group" aria-label="Тема">
      {THEMES.map(([k, t]) => <button key={k} type="button" className={current === k ? 'seg active' : 'seg'} aria-pressed={current === k} onClick={() => setTheme(k)}>{t}</button>)}
    </div>
  )
}
