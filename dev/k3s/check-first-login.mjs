// Only used by drill-helm.sh in a disposable namespace. No passwords in argv.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'

const [password, next] = readFileSync(0, 'utf8').split('\n')
const base = process.argv[2]
const origin = process.env.ROCK_DRILL_ORIGIN
const login = data => fetch(`${base}/v1/auth/login`, {
  method:'POST', redirect:'error', signal:AbortSignal.timeout(10000),
  headers:{origin, 'Content-Type':'application/json', 'X-Rock-CSRF':'1'},
  body: JSON.stringify({email:'admin',password,...data}),
})
const challenge = await login()
assert.equal(challenge.status, 403)
assert.equal((await challenge.json()).error.code, 'PASSWORD_CHANGE_REQUIRED')
assert.equal(challenge.headers.get('set-cookie'), null)
assert.equal((await login({new_password:password})).status, 400)
if (process.env.ROCK_PLAYWRIGHT_MODULE && origin.startsWith('http://')) {
  const { chromium } = createRequire(import.meta.url)(process.env.ROCK_PLAYWRIGHT_MODULE)
  const args = process.env.ROCK_DRILL_PRIVATE_HTTP === '1'
    ? [`--proxy-server=http://127.0.0.1:${process.env.ROCK_DRILL_PORT || 18097}`]
    : ['--no-proxy-server']
  const browser = await chromium.launch({args})
  try {
    const page = await browser.newPage({viewport:{width:1366,height:768}})
    page.on('pageerror', error => console.error(error.name))
    await page.goto(`${origin}/login`)
    await page.fill('#login-email','admin')
    await page.fill('#login-password',password)
    await page.click('#login-submit')
    await page.locator('#login-new-password').waitFor()
    assert.equal((await page.context().cookies()).length, 0)
    await page.fill('#login-password',password)
    await page.fill('#login-new-password',next)
    await page.fill('#login-confirm',next)
    await page.click('#login-submit')
    await page.waitForURL(`${origin}/workbench`)
    await page.locator('#account-display-name').waitFor()
  } finally { await browser.close() }
} else {
  assert.equal((await login({new_password:next})).status, 200)
}
assert.equal((await login()).status, 401)
console.log('First login: no session before change, initial password rejected after change')
