import { useLayoutEffect, useRef } from 'react'
import type { StageKey } from './scene-panel'
import { afterPaint } from '@/lib/animation-frame'

const order: StageKey[] = ['morning', 'midday', 'dusk', 'night']

// Only the requested image is decoded. Keep the original layer order and CSS
// easing, including partially faded layers when the user reverses direction.
export function ClassicSceneStage({ scene }: { scene: StageKey }) {
  const host = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const root = host.current!
    const layers = () => Array.from(root.querySelectorAll<HTMLImageElement>('img'))
    const find = layers().find(layer => layer.dataset.scene === scene)
    const image = find ?? new Image()
    let canceled = false
    let cancelActivate: (() => void) | undefined
    const activate = () => {
      if (canceled) return
      for (const layer of layers()) {
        const active = layer === image
        if (layer.dataset.active === String(active)) continue
        layer.dataset.active = String(active)
        if (!active) {
          // Let CSS start the fade before querying animations, not directly
          // after changing opacity in the same layout effect.
          afterPaint(() => {
            if (layer.dataset.active !== 'false' || !layer.isConnected) return
            const animations = layer.getAnimations()
            void Promise.allSettled(animations.map(animation => animation.finished)).then(() => {
              if (layer.dataset.active === 'false' && layer.getAnimations().length === 0) layer.remove()
            })
          })
        }
      }
    }
    if (find) activate()
    else {
      image.alt = ''
      image.className = 'scene-image'
      image.dataset.scene = scene
      image.dataset.active = String(!root.firstChild)
      const above = layers().find(layer => order.indexOf(layer.dataset.scene as StageKey) > order.indexOf(scene))
      root.insertBefore(image, above ?? null)
      image.src = '/scenes/' + scene + '.webp'
      void image.decode().then(() => {
        if (canceled) return
        // Let the incoming layer paint at its initial opacity.
        if (image.dataset.active === 'true') activate()
        else cancelActivate = afterPaint(activate)
      }, () => { if (!canceled) image.remove() })
    }
    return () => {
      canceled = true
      cancelActivate?.()
      if (image.dataset.active === 'false') {
        image.remove()
        image.removeAttribute('src')
      }
    }
  }, [scene])
  return <div ref={host} />
}
