import { useEffect, useLayoutEffect, useRef } from 'react'
import type { StageKey } from '@/components/scene-panel'
import type { RainEdges, RainRuntime } from '@/lib/wind-rain-runtime'
import { rainMoodOpacity } from '@/lib/rain-appearance'
import { morphLength, morphRadius, useSettingsMorph } from './settings-morph-context'
import type { RainEdge } from '@/lib/wind-rain-runtime'

export function RainAtmosphere({ rain, scene }: { rain: number; scene: StageKey }) {
  if (rain <= 0) return null
  return <div className="weather-rain-atmosphere" data-night={scene === 'night'} aria-hidden="true" style={{ opacity: rainMoodOpacity(rain, scene === 'night') }} />
}

export function WeatherRainOverlay({ rain, settingsOpen, background = 'live' }: { rain: number; settingsOpen: boolean; background?: 'live' | 'classic' }) {
  const host = useRef<HTMLDivElement>(null)
  const runtime = useRef<RainRuntime | null>(null)
  const syncEdges = useRef<(() => void) | null>(null)
  const current = useRef({ rain, settingsOpen, background })
  const { bounds, progress } = useSettingsMorph()
  useLayoutEffect(() => {
    current.current = { rain, settingsOpen, background }
    runtime.current?.setAmount(rain)
  }, [rain, settingsOpen, background])
  useLayoutEffect(() => { syncEdges.current?.() }, [settingsOpen, background])
  useEffect(() => {
    const element = host.current
    const hint = element?.parentElement?.querySelector<HTMLElement>('.scene-expand-hint')
    if (!element) return
    let disposed = false
    const edges: RainEdges = []
    const surface = { left: 0, right: 0, top: 0 }
    let hintEdge: RainEdge | undefined
    const update = () => {
      edges.length = 0; edges.settingsOpen = current.current.settingsOpen
      edges.background = current.current.background
      // Both the rain slot and the morph surface use the scene shell's origin.
      // Compute the moving edge from the same Motion values as the glass.
      const box = bounds.get(), p = progress.get()
      const { from, to } = box
      const width = morphLength(from.width, to.width, p), height = morphLength(from.height, to.height, p)
      if (width >= 4 && height >= 4) {
        const x = morphLength(from.x, to.x, p), radius = Math.min(height / 2, morphRadius(box, p))
        surface.left = x + radius; surface.right = x + width - radius
        surface.top = morphLength(from.y, to.y, p)
        edges.push(surface)
      }
      if (hintEdge && !edges.settingsOpen) edges.push(hintEdge)
      runtime.current?.setEdges(edges)
    }
    const measureHint = () => {
      if (!hint) return
      const origin = element.getBoundingClientRect()
      const rect = hint.getBoundingClientRect(), radius = rect.width * .4
      hintEdge = rect.width < 4 || rect.height < 4 ? undefined : {
        left: rect.left + radius - origin.left, right: rect.right - radius - origin.left, top: rect.top - origin.top,
      }
      update()
    }
    const observer = new ResizeObserver(measureHint)
    observer.observe(element)
    if (hint) observer.observe(hint, { box: 'border-box' })
    const stopBounds = bounds.on('change', update), stopProgress = progress.on('change', update)
    syncEdges.current = update
    void import('@/lib/wind-rain-runtime.js').then(({ createWindRain }) => {
      if (disposed || document.hidden) return
      const effect = createWindRain(element, () => {})
      runtime.current = effect
      update()
      effect.setAmount(current.current.rain)
      effect.setPaused(false)
    }).catch(error => console.warn('雨景初始化失败', error))
    return () => {
      disposed = true
      syncEdges.current = null
      observer.disconnect(); stopBounds(); stopProgress()
      runtime.current?.dispose(); runtime.current = null
      // The runtime owns a canvas, while React retains its host for later rain.
      element.replaceChildren()
    }
  }, [bounds, progress])
  return <div ref={host} className="weather-rain-overlay" aria-hidden="true" />
}
