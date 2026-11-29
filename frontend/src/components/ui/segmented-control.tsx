import { useId, useRef } from 'react'
import { motion } from 'motion/react'
import { cn } from '@/lib/utils'

export interface SegmentedOption<T extends string> {
  value: T
  label: string
}

interface SegmentedControlProps<T extends string> {
  value: T
  onValueChange: (value: T) => void
  options: readonly SegmentedOption<T>[]
  label: string
  className?: string
}

/** Pill segmented control whose active indicator slides smoothly between options. */
export function SegmentedControl<T extends string>({ value, onValueChange, options, label, className }: SegmentedControlProps<T>) {
  const thumbId = useId()
  const groupRef = useRef<HTMLDivElement>(null)

  return (
    <div
      ref={groupRef}
      className={cn('segmented-control', className)}
      role="radiogroup"
      aria-label={label}
      onKeyDown={e => {
        const step = e.key === 'ArrowRight' || e.key === 'ArrowDown' ? 1 : e.key === 'ArrowLeft' || e.key === 'ArrowUp' ? -1 : 0
        if (!step || options.length === 0) return
        e.preventDefault()
        const index = Math.max(0, options.findIndex(o => o.value === value))
        const nextIndex = (index + step + options.length) % options.length
        onValueChange(options[nextIndex].value)
        groupRef.current?.querySelectorAll<HTMLButtonElement>('[role=radio]')[nextIndex]?.focus()
      }}
    >
      {options.map(option => {
        const checked = option.value === value
        return (
          <button
            key={option.value}
            type="button"
            role="radio"
            aria-checked={checked}
            tabIndex={checked ? 0 : -1}
            onClick={() => onValueChange(option.value)}
          >
            {checked && (
              <motion.span
                className="segmented-control-thumb"
                layoutId={`segmented-thumb-${thumbId}`}
                transition={{ type: 'spring', stiffness: 460, damping: 36, mass: 0.7 }}
              />
            )}
            <span className="segmented-control-label">{option.label}</span>
          </button>
        )
      })}
    </div>
  )
}
