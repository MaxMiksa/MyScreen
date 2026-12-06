import { createContext, useContext } from 'react'
import type { MotionValue } from 'motion/react'

export type MorphRect = { x: number; y: number; width: number; height: number }
export type MorphBounds = { from: MorphRect; to: MorphRect }
export const morphLength = (from: number, to: number, progress: number) => from * (1 - progress) + to * progress
export const morphRadius = ({ from }: MorphBounds, progress: number) => morphLength(from.height / 2, 28, progress)
export const SettingsMorphContext = createContext<{
  progress: MotionValue<number>
  bounds: MotionValue<MorphBounds>
  capsuleOpacity: MotionValue<number>
  settingsOpacity: MotionValue<number>
  clipPath: MotionValue<string>
} | null>(null)

export function useSettingsMorph() {
  const value = useContext(SettingsMorphContext)
  if (!value) throw new Error('SettingsMorph provider missing')
  return value
}
