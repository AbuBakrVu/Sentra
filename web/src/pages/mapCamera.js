import { useCallback, useEffect, useState } from 'react'

// Масштаб и сдвиг карты. Колесо приближает к указателю.
export function useMapCamera(box) {
  const [cam, setCam] = useState({ x: 0, y: 0, k: 1 })
  const zoom = useCallback((f, cx, cy) => setCam((c) => {
    const r = box.current.getBoundingClientRect()
    const px = cx ?? r.width / 2, py = cy ?? r.height / 2
    const k = Math.min(2.5, Math.max(0.08, c.k * f))
    return { k, x: px - (px - c.x) * k / c.k, y: py - (py - c.y) * k / c.k }
  }), [box])
  useEffect(() => {
    const el = box.current
    const wheel = (e) => {
      if (e.target.closest('.nm-panel')) return
      e.preventDefault()
      const r = el.getBoundingClientRect()
      zoom(Math.exp(-e.deltaY * (e.ctrlKey ? 0.01 : 0.0015)), e.clientX - r.left, e.clientY - r.top)
    }
    el.addEventListener('wheel', wheel, { passive: false })
    return () => el.removeEventListener('wheel', wheel)
  }, [box, zoom])
  return { cam, setCam, zoom }
}
