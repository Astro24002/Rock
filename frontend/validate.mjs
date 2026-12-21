import { readFileSync, readdirSync, rmSync, cpSync } from 'node:fs'
import assert from 'node:assert/strict'

const manifest = JSON.parse(readFileSync('dist/manifest.json', 'utf8'))
const routes = JSON.parse(readFileSync('dist/routes.json', 'utf8'))
const paths = new Set()
for (const { path, entry, access } of routes) {
  assert.match(path, /^\/(?:[a-z0-9-]+(?:\/[a-z0-9-]+)*)?$/)
  assert.doesNotMatch(path, /^\/(v1|assets|healthz|readyz)(\/|$)/)
  assert.ok(!paths.has(path), `duplicate route ${path}`)
  assert.ok(['identity','console','legacy'].includes(entry))
  if (path.startsWith('/team/')) assert.equal(access, 'admin')
  if (path.startsWith('/admin')) assert.equal(access, 'platform')
  paths.add(path)
}
assert.deepEqual(routes, JSON.parse(readFileSync(new URL('./src/routes.json', import.meta.url), 'utf8')))
const files = new Set()
function collect(key) {
  const chunk = manifest[key]
  assert.match(chunk.file, /^assets\/[\w-]+-[\w-]{8}\.js$/)
  if (files.has(chunk.file)) return
  files.add(chunk.file)
  for (const name of chunk.imports || []) collect(name)
}
const pages = ['index.html', 'console.html']
for (const name of pages) {
  assert.ok(manifest[name]?.isEntry, `missing entry ${name}`)
  collect(name)
  const html = readFileSync('dist/' + name, 'utf8')
  assert.ok(html.includes(`src="/${manifest[name].file}"`), `missing script for ${name}`)
  for (const [, file] of html.matchAll(/(?:src|href)="\/(assets\/[^"?]+)"/g)) assert.ok(files.has(file), file)
}
assert.deepEqual(readdirSync('dist').sort(), ['assets', ...pages, 'manifest.json', 'routes.json'].sort())
assert.deepEqual(readdirSync('dist/assets').sort(), [...files].map(file => file.slice('assets/'.length)).sort())
if (process.argv.includes('--embed')) {
  const dest = '../backend/internal/controlplane/web/dist'
  rmSync(dest, { recursive: true, force: true })
  cpSync('dist', dest, { recursive: true })
}
