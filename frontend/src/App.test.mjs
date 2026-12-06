import assert from 'node:assert/strict'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'

// Load the real App module through Vite so its TSX and imports match the build.
globalThis.location = new URL('http://localhost/')
globalThis.window = new EventTarget()
const vite = await createServer({
  root: fileURLToPath(new URL('..', import.meta.url)),
  server: { middlewareMode: true, ws: false, watch: null },
})
let createControlQueue
try {
  const app = await vite.ssrLoadModule('/src/App.tsx')
  createControlQueue = app.createControlQueue
} finally {
  await vite.close()
}

const brightness = (Value, Id = 'a') => ({ Action: 'brightness', Id, Value })

test('latest pending value drains after the in-flight failure; both failures reach callers', async () => {
  const queue = createControlQueue()
  const blocked = Promise.withResolvers()
  const calls = []
  const run = async ({ Value }) => {
    calls.push(Value)
    if (Value === 1) return blocked.promise
    throw new Error('latest failed')
  }
  const first = queue.enqueue(brightness(1), run)
  await Promise.resolve()
  const overwritten = queue.enqueue(brightness(2), run)
  for (let i = 3; i <= 100; i++) {
    assert.equal(queue.enqueue(brightness(i), run), overwritten)
  }
  assert.deepEqual(calls, [1])
  assert.equal(queue.isBusy(), true)
  const failures = Promise.all([
    assert.rejects(first, /in-flight failed/),
    assert.rejects(overwritten, /latest failed/),
  ])
  blocked.reject(new Error('in-flight failed'))
  await failures
  assert.deepEqual(calls, [1, 100])
  assert.equal(queue.isBusy(), false)
})

test('scene/save and overlapping controls retain FIFO order across coalescing runs', async () => {
  const queue = createControlQueue()
  const calls = []
  const run = async command => { calls.push(command); return command }
  const commands = [
    brightness(10), brightness(20), { Action: 'scene' }, brightness(30),
    brightness(40, 'b'), brightness(50), { Action: 'save' },
    { Action: 'temperature', Id: 'a', Value: 4000 },
    { Action: 'temperature', Id: 'a', Value: 4100 },
  ]
  const results = await Promise.all(commands.map(command => queue.enqueue(command, run)))
  assert.deepEqual(calls, commands.filter((_, i) => i !== 0 && i !== 7))
  assert.equal(results[0], commands[1])
  assert.equal(results[7], commands[8])
})

test('independent controls coalesce into their most recent positions', async () => {
  const queue = createControlQueue()
  const calls = []
  const run = async command => { calls.push(command); return command }
  const temp = (Id, Value) => ({ Action: 'temperature', Id, Value })
  const commands = [
    temp('a', 3000), brightness(20), temp('b', 3100), temp('a', 3200), brightness(40),
    temp('', 3300), temp('b', 3400),
  ]
  await Promise.all(commands.map(command => queue.enqueue(command, run)))
  assert.deepEqual(calls, [commands[2], commands[3], commands[4], commands[5], commands[6]])
})
