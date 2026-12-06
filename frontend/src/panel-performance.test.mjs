import assert from 'node:assert/strict'
import { test } from 'node:test'
import { afterPaint, latestAnimationFrame } from './lib/animation-frame.ts'
import { migratePreferences, PREFERENCES_MIGRATED_KEY } from './lib/preferences-migration.ts'
import { previewSkyPreferences, readSkyPreferences, SKY_KEY, writeSkyPreferences } from './lib/sky-preference.ts'

test('legacy preferences are retried after a failure and then skip all seven keys', () => {
  const oldKey = 'monitors-focus.sky-settings-v1'
  const reads = []
  const values = new Map([[oldKey, '{}'], ['monitors-focus.stage-style', 'classic'], ['myscreen.stage-style', 'live']])
  let blocked = true
  const storage = {
    getItem(key) { reads.push(key); return values.get(key) ?? null },
    setItem(key, value) {
      if (key === SKY_KEY && blocked) throw new Error('storage unavailable')
      values.set(key, value)
    },
    removeItem(key) { values.delete(key) },
  }
  migratePreferences(storage)
  assert.equal(values.get(oldKey), '{}')
  assert.equal(values.has(PREFERENCES_MIGRATED_KEY), false)
  assert.equal(values.get('myscreen.stage-style'), 'live')
  blocked = false
  migratePreferences(storage)
  assert.equal(values.has(oldKey), false)
  assert.equal(values.get(SKY_KEY), '{}')
  reads.length = 0
  migratePreferences(storage)
  assert.deepEqual(reads, [PREFERENCES_MIGRATED_KEY])
})

test('frame batching retains the last sample and can finish or cancel before paint', t => {
  let next = 0
  const frames = new Map()
  globalThis.requestAnimationFrame = run => { frames.set(++next, run); return next }
  globalThis.cancelAnimationFrame = id => frames.delete(id)
  t.after(() => { delete globalThis.requestAnimationFrame; delete globalThis.cancelAnimationFrame })
  const paint = () => {
    for (const [id, run] of [...frames]) if (frames.delete(id)) run()
  }
  const samples = []
  const update = latestAnimationFrame(value => samples.push(value))
  update.push(17); update.push(18)
  assert.equal(frames.size, 1)
  paint()
  assert.deepEqual(samples, [18])
  update.push(19); update.flush()
  update.push(20); update.cancel()
  paint()
  assert.deepEqual(samples, [18, 19])
  afterPaint(() => samples.push('ready'))
  paint()
  assert.equal(samples.at(-1), 19)
  paint()
  assert.equal(samples.at(-1), 'ready')
  const cancel = afterPaint(() => assert.fail('ran after disposal'))
  paint(); cancel(); paint()
})

test('sky preview is visible before persistence and returns to disk-backed reads', t => {
  const values = new Map()
  globalThis.localStorage = { getItem: key => values.get(key) ?? null, setItem: (key, value) => values.set(key, value) }
  globalThis.window = new EventTarget()
  t.after(() => { delete globalThis.localStorage; delete globalThis.window })
  const initial = readSkyPreferences()
  const next = { ...initial, night: { ...initial.night, stars: { ...initial.night.stars, brightness: 45 } } }
  previewSkyPreferences(next)
  assert.equal(readSkyPreferences(), next)
  assert.equal(values.has(SKY_KEY), false)
  writeSkyPreferences(next)
  assert.equal(JSON.parse(values.get(SKY_KEY)).night.stars.brightness, 45)
  assert.equal(readSkyPreferences().night.stars.brightness, 45)
  values.delete(SKY_KEY)
  assert.equal(readSkyPreferences().night.stars.brightness, initial.night.stars.brightness)
})
