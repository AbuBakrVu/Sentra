import { useEffect, useState } from 'react'

// Размер плиток и графиков. Выбор запоминается в браузере и сразу
// действует на всех открытых страницах: атрибуты на <html> читает CSS,
// а графики, которым нужна высота в пикселях, слушают событие.

const KEYS = { tiles: 'sentra.size.tiles', charts: 'sentra.size.charts' }
const EVENT = 'sentra:size'
export const SIZES = [['s', 'Мелкие'], ['m', 'Средние'], ['l', 'Крупные']]
export const chartHeight = { s: 140, m: 200, l: 320 }

function read(kind) {
  try {
    const v = localStorage.getItem(KEYS[kind])
    return SIZES.some(([k]) => k === v) ? v : 'm'
  } catch { return 'm' }
}

export function applySizes() {
  for (const kind of Object.keys(KEYS)) document.documentElement.dataset[kind] = read(kind)
}

export function useSize(kind) {
  const [size, setSize] = useState(() => read(kind))
  useEffect(() => {
    const on = () => setSize(read(kind))
    window.addEventListener(EVENT, on)
    window.addEventListener('storage', on)
    return () => { window.removeEventListener(EVENT, on); window.removeEventListener('storage', on) }
  }, [kind])
  const pick = (v) => {
    try { localStorage.setItem(KEYS[kind], v) } catch { /* приватный режим */ }
    document.documentElement.dataset[kind] = v
    setSize(v)
    window.dispatchEvent(new Event(EVENT))
  }
  return [size, pick]
}

export function SizePicker({ kind, label }) {
  const [size, pick] = useSize(kind)
  return (
    <div className="toolbar" role="group" aria-label={label}>
      {SIZES.map(([k, title]) => (
        <button key={k} type="button" className={size === k ? 'seg active' : 'seg'} aria-pressed={size === k} onClick={() => pick(k)}>{title}</button>
      ))}
    </div>
  )
}
