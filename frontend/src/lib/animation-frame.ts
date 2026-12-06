// Keep the latest input until the next paint; terminal events can drain it
// synchronously without depending on rAF (which may pause in a hidden WebView).
export function latestAnimationFrame<T>(apply: (value: T) => void) {
  let pending: { value: T } | undefined
  let frame: number | undefined
  const cancel = () => {
    if (frame !== undefined) cancelAnimationFrame(frame)
    frame = undefined
    pending = undefined
  }
  const flush = () => {
    const next = pending
    cancel()
    if (next) apply(next.value)
  }
  return {
    push(value: T) {
      pending = { value }
      frame ??= requestAnimationFrame(flush)
    },
    flush,
    cancel,
  }
}

export function afterPaint(callback: () => void) {
  let frame = requestAnimationFrame(() => {
    frame = requestAnimationFrame(callback)
  })
  return () => cancelAnimationFrame(frame)
}
