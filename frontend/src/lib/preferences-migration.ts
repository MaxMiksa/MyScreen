// Keep existing choices and weather cache when switching storage namespaces.
export const PREFERENCES_MIGRATED_KEY = 'myscreen.' + 'legacy-preferences-migrated-v1'

export function migratePreferences(storage: Storage) {
  if (storage.getItem(PREFERENCES_MIGRATED_KEY) === '1') return
  let complete = true
  for (const suffix of ['background-style', 'stage-style', 'scene-bar-style', 'air-opacity', 'sky-settings-v1', 'weather', 'weather-current-v2']) {
    try {
      const oldKey = 'monitors-focus.' + suffix
      const newKey = 'myscreen.' + suffix
      const value = storage.getItem(oldKey)
      if (value === null) continue
      if (storage.getItem(newKey) === null) storage.setItem(newKey, value)
      storage.removeItem(oldKey)
    } catch {
      // Storage can be unavailable. Never remove a value before copying it.
      complete = false
    }
  }
  if (complete) storage.setItem(PREFERENCES_MIGRATED_KEY, '1')
}
