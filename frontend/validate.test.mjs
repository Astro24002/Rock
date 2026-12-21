import { test } from 'node:test'
import assert from 'node:assert/strict'
import { copyFileSync, cpSync, mkdtempSync, renameSync, rmSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'

const validator = fileURLToPath(new URL('./validate.mjs', import.meta.url))
const source = fileURLToPath(new URL('./dist', import.meta.url))

test('reject missing or undeclared files before replacing the embedded bundle', t => {
  const cwd = mkdtempSync(join(tmpdir(), 'rock-web-'))
  t.after(() => rmSync(cwd, { recursive: true, force: true }))
  const run = () => spawnSync(process.execPath, [validator], { cwd }).status
  const dist = join(cwd, 'dist')
  cpSync(source, dist, { recursive: true })
  assert.equal(run(), 0)
  const entry = join(dist, 'index.html')
  const moved = join(cwd, 'index.html')
  renameSync(entry, moved)
  assert.equal(run(), 1)
  renameSync(moved, entry)
  const manifest = JSON.parse(readFileSync(join(dist, 'manifest.json')))
  const script = join(dist, manifest['console.html'].file)
  renameSync(script, moved)
  assert.equal(run(), 1)
  renameSync(moved, script)
  const file = join(dist, 'routes.json')
  const routes = JSON.parse(readFileSync(file))
  for (const extra of [routes[0], {path:'/v1/test',entry:'console'}, {path:'/new',entry:'unknown'}]) {
    writeFileSync(file, JSON.stringify([...routes, extra]))
    assert.equal(run(), 1)
  }
  writeFileSync(file, JSON.stringify(routes))
  copyFileSync(entry, join(dist, 'assets', 'stale.js'))
  assert.equal(run(), 1)
})
