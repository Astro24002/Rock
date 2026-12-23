// Only used by drill-helm.sh in a disposable namespace. No passwords in argv.
import assert from 'node:assert/strict'
import { closeSync, mkdtempSync, openSync, readFileSync, readSync, rmSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

function readCaptcha(png) {
  const tty = openSync('/dev/tty', 'r')
  const dir = mkdtempSync(join(tmpdir(), 'rock-drill-'))
  try {
    const file = join(dir, 'captcha.png')
    writeFileSync(file, Buffer.from(png, 'base64'), {mode:0o600})
    process.stderr.write(`Open ${file} and enter the five digits: `)
    const input = Buffer.alloc(32)
    const answer = input.toString('utf8', 0, readSync(tty, input)).trim()
    assert.match(answer, /^\d{5}$/)
    return answer
  } finally {
    closeSync(tty)
    rmSync(dir, {recursive:true,force:true})
  }
}

const [password, next] = readFileSync(0, 'utf8').split('\n')
const base = process.argv[2]
const origin = process.env.ROCK_DRILL_ORIGIN
const post = (path, data) => fetch(`${base}/v1/auth/${path}`, {
  method:'POST', redirect:'error', signal:AbortSignal.timeout(10000),
  headers:{origin, 'Content-Type':'application/json', 'X-Rock-CSRF':'1'},
  body: JSON.stringify(data),
})
const login = data => post('login', {email:'admin',password,...data})
const challenge = await login()
assert.equal(challenge.status, 403)
const {error, data} = await challenge.json()
assert.equal(error.code, 'PASSWORD_CHANGE_REQUIRED')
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
    if (data?.change_token) {
      assert.equal(await page.locator('#login-password').count(), 0)
      const image = page.locator('.login-captcha-row img')
      await image.waitFor()
      const src = await image.getAttribute('src')
      assert.match(src, /^data:image\/png;base64,/)
      await page.fill('#login-captcha', readCaptcha(src.split(',')[1]))
    } else {
      await page.fill('#login-password',password)
    }
    await page.fill('#login-new-password',next)
    await page.fill('#login-confirm',next)
    await page.click('#login-submit')
    await page.waitForURL(`${origin}/workbench`)
    await page.locator('#account-display-name').waitFor()
  } finally { await browser.close() }
} else if (data?.change_token) {
  const response = await post('initial-password', {
    change_token:data.change_token, new_password:next, captcha:readCaptcha(data.captcha_png),
  })
  assert.equal(response.status, 200)
} else {
  assert.equal((await login({new_password:next})).status, 200)
}
assert.equal((await login()).status, 401)
if (process.env.ROCK_DRILL_RESOURCES === '1') {
  const session = await post('login', {email:'admin', password:next})
  assert.equal(session.status, 200)
  const headers = {origin, cookie:session.headers.get('set-cookie').split(';')[0], 'X-Rock-CSRF':'1', 'Content-Type':'application/json'}
  async function api(path, body) {
    const response = await fetch(base + '/v1/' + path, {method:body ? 'POST' : 'GET', redirect:'error',
      headers:{...headers,'Idempotency-Key':`first-login-${path.replaceAll('/', '-')}`},body:JSON.stringify(body)})
    assert.equal(response.status,200,path)
    return (await response.json()).data
  }
  if ((await api('me/teams')).some(t => t.platform)) {
    await api('teams',{slug:'drill-business',name:'Drill business'})
    const team = (await api('admin/teams')).find(t => t.slug === 'drill-business')
    await api(`teams/${team.id}/memberships`,{user_id:(await api('me')).id,role:'admin'})
  }
}
console.log('First login: no session before change, initial password rejected after change')
