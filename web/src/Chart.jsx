import { useEffect, useRef, useState } from 'react'
import uPlot from 'uplot'
import 'uplot/dist/uPlot.min.css'
import { api } from './api.js'
import { chartHeight, useSize } from './scale.jsx'
import { bitrate, pct } from './format.js'
import { useTheme } from './theme.jsx'

// Цвета рядов: различимы между собой и не совпадают со статусными.
// Для тёмной темы — свои ступени тех же цветов: светлые на тёмном фоне сливаются.
const looks = {
  light: { palette: ['#2E7A50', '#3F6FB8', '#C2772A', '#8A5BB8', '#1E9AA0', '#B8476A', '#6A6D67', '#7C8B2E'],
    axis: '#6A6D67', grid: '#E6E6E1', fill: '14', tint: { warning: '168, 111, 0', critical: '194, 57, 47' } },
  dark: { palette: ['#3FA06D', '#5F8BDD', '#C97B2E', '#A273D8', '#2BB0B3', '#C94F7C', '#8D9690', '#97A63F'],
    axis: '#ABAFB8', grid: '#33363D', fill: '26', tint: { warning: '245, 184, 61', critical: '255, 107, 110' } },
}

function fmt(unit, v) {
  if (v == null) return '—'
  if (unit === '%') return pct(v)
  if (unit === 'B/s') return bitrate(v)
  if (unit === 'ms') return `${v.toLocaleString('ru-RU', { maximumFractionDigits: v < 10 ? 1 : 0 })} мс`
  return v.toLocaleString('ru-RU', { maximumFractionDigits: 2 })
}

export default function Chart({ hostId, metric, range, title, refreshKey, marks, iface }) {
  const box = useRef(null)
  const plot = useRef(null)
  const [size] = useSize('charts')
  const { theme } = useTheme()
  const height = chartHeight[size]
  const hRef = useRef(height)
  hRef.current = height
  useEffect(() => {
    if (plot.current && box.current) plot.current.setSize({ width: box.current.clientWidth, height })
  }, [height])
  const mk = useRef(marks)
  mk.current = marks
  useEffect(() => { plot.current?.redraw(false) }, [marks])
  const [state, setState] = useState({ loading: true, error: null, empty: false, t0: 0, t1: 0 })

  useEffect(() => {
    let alive = true
    const { palette, axis, grid, fill, tint } = looks[theme]
    api.chart(hostId, metric, range, iface).then((d) => {
      if (!alive) return
      plot.current?.destroy()
      plot.current = null
      const hasData = d.series.some((s) => s.values.some((v) => v != null))
      setState({ loading: false, error: null, empty: !hasData, t0: d.timestamps[0], t1: d.timestamps[d.timestamps.length - 1] })
      if (!hasData || !box.current) return
      const unit = d.unit
      const opts = {
        width: box.current.clientWidth,
        height: hRef.current,
        cursor: { points: { size: 6 } },
        legend: { live: true },
        hooks: {
          // заливка: когда по этому показателю была проблема
          drawClear: [(u) => {
            const spans = mk.current?.spans
            if (!spans?.length) return
            const { ctx, bbox } = u
            ctx.save()
            for (const s of spans) {
              const x0 = Math.max(bbox.left, u.valToPos(s.a, 'x', true))
              const x1 = Math.min(bbox.left + bbox.width, u.valToPos(s.b, 'x', true))
              if (x1 < bbox.left || x0 > bbox.left + bbox.width) continue
              ctx.fillStyle = `rgba(${tint[s.tone]}, 0.12)`
              ctx.fillRect(x0, bbox.top, Math.max(2 * devicePixelRatio, x1 - x0), bbox.height)
            }
            ctx.restore()
          }],
          // пунктир: пороги, с которых начинаются предупреждение и авария
          draw: [(u) => {
            const lines = mk.current?.lines
            if (!lines?.length) return
            const { ctx, bbox } = u
            ctx.save()
            ctx.lineWidth = devicePixelRatio
            ctx.setLineDash([5 * devicePixelRatio, 4 * devicePixelRatio])
            for (const l of lines) {
              const y = Math.round(u.valToPos(l.v, 'y', true))
              if (!(y > bbox.top && y < bbox.top + bbox.height)) continue
              ctx.strokeStyle = `rgba(${tint[l.tone]}, 0.75)`
              ctx.beginPath(); ctx.moveTo(bbox.left, y); ctx.lineTo(bbox.left + bbox.width, y); ctx.stroke()
            }
            ctx.restore()
          }],
        },
        scales: {
          x: { time: true },
          y: unit === '%' ? { range: (u, min, max) => [0, Math.max(100, max)] } : { range: (u, min, max) => [0, max > 0 ? max * 1.15 : 1] },
        },
        axes: [
          { stroke: axis, grid: { stroke: grid }, ticks: { stroke: grid }, font: '12px Onest, system-ui',
            values: (u, splits) => {
              const span = u.scales.x.max - u.scales.x.min
              return splits.map((ts) => new Date(ts * 1000).toLocaleString('ru-RU', span > 2 * 86400
                ? { day: 'numeric', month: 'short' }
                : { hour: '2-digit', minute: '2-digit' }))
            } },
          { stroke: axis, grid: { stroke: grid }, ticks: { show: false }, size: unit === 'B/s' ? 84 : unit === 'ms' ? 64 : 52,
            font: '12px Onest, system-ui', values: (u, vals) => vals.map((v) => fmt(unit, v)) },
        ],
        series: [
          { label: 'Время', value: (u, ts) => (ts == null ? '' : new Date(ts * 1000).toLocaleString('ru-RU', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })) },
          ...d.series.map((s, i) => ({
            label: s.label,
            stroke: palette[i % palette.length],
            width: 1.75,
            fill: d.series.length === 1 ? palette[0] + fill : undefined,
            spanGaps: false,
            value: (u, v) => fmt(unit, v),
          })),
        ],
      }
      plot.current = new uPlot(opts, [d.timestamps, ...d.series.map((s) => s.values)], box.current)
    }).catch((e) => alive && setState({ loading: false, error: e.message, empty: false, t0: 0, t1: 0 }))
    return () => { alive = false }
  }, [hostId, metric, range, refreshKey, iface, theme])

  useEffect(() => {
    if (!box.current) return
    const ro = new ResizeObserver(() => {
      if (plot.current && box.current) plot.current.setSize({ width: box.current.clientWidth, height: hRef.current })
    })
    ro.observe(box.current)
    return () => { ro.disconnect(); plot.current?.destroy(); plot.current = null }
  }, [])

  // заливка попала в выбранный период?
  const shaded = !!marks?.spans.some((s) => s.b >= state.t0 && s.a <= state.t1)

  return (
    <section className="chart">
      <h3>{title}</h3>
      {state.error && <p className="chart-note error">{state.error}</p>}
      {state.empty && <p className="chart-note">За выбранный период данных нет. Первые точки появятся через минуту после подключения.</p>}
      <div ref={box} className="chart-canvas" />
      {marks && !state.empty && !state.error && (marks.lines.length > 0 || shaded) && (
        <p className="chart-key">{marks.lines.length > 0 && <span><i className="k-line" />пороги предупреждения и аварии</span>}{shaded && <span><i className="k-span" />время, когда была проблема</span>}</p>
      )}
    </section>
  )
}
