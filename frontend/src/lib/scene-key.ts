export type StageKey = 'morning' | 'midday' | 'dusk' | 'night'

export const liveSceneSource = (scene: StageKey) => `/scenes/live/${scene}.webp`

export function sceneKeyByName(scene: { Name: string; DefaultName?: string }): StageKey | null {
  const name = (scene.DefaultName ?? scene.Name).toLowerCase()
  if (/早晨|morning/.test(name)) return 'morning'
  if (/中午|正午|midday/.test(name)) return 'midday'
  if (/傍晚|黄昏|dusk|evening|sunset/.test(name)) return 'dusk'
  if (/夜间|夜晚|night/.test(name)) return 'night'
  if (/日常|day|白天/.test(name)) return 'midday'
  return null
}
