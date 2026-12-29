// After make frontend-build. No Rock, Headlamp or cluster required.
const {test} = require('node:test')
const assert = require('node:assert/strict')
const {createServer} = require('node:http')
const {chromium} = require(process.env.ROCK_PLAYWRIGHT_MODULE || 'playwright')
const routes = require('./dist/routes.json')

function assets(route, path) {
  const entry = routes.find(p => p.path === path)?.entry
  const file = {identity:'/index.html', console:'/console.html', legacy:'/index.html'}[entry] || path
  const dir = entry === 'console' || entry === 'identity' || path.startsWith('/assets/')
    ? '/dist' : '/../backend/internal/controlplane/web/assets'
  return route.fulfill({path:__dirname + dir + file, headers:{'Content-Security-Policy':"default-src 'self'; img-src 'self' data:"}})
}

async function loginFixture(t, me, teams) {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:'http://rock.test'})
  page.setDefaultTimeout(5000)
  const errors = [], reads = []
  let signedIn = false
  page.on('pageerror', error => errors.push(error.message))
  await page.route('**/*', route => {
    const path = new URL(route.request().url()).pathname
    const data = (data, status = 200) => route.fulfill({status,json:{data}})
    if (path === '/v1/auth/login') signedIn = true
    if (path === '/v1/auth/logout') { signedIn = false; return data({}) }
    if (path === '/v1/auth/session') return data({session_id:'session'},signedIn ? 200 : 401)
    if (path === '/v1/me') return data(me,signedIn ? 200 : 401)
    if (path === '/v1/me/teams') return data(teams)
    if (path === '/v1/me/sessions') return data({items:[]})
    if (path.startsWith('/v1/teams/') || path.startsWith('/v1/admin/')) reads.push(path)
    if (path === '/v1/admin/overview') return data({users:1,teams:0,projects:0,applications:0,environments:0})
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route,path)
  })
  await page.goto('/login')
  await page.fill('#login-email',me.id + '@example.invalid')
  await page.fill('#login-password','fixture')
  await page.evaluate(id => {
    sessionStorage.setItem('rock.current-team.' + id,'a')
    sessionStorage.setItem('rock.business-return.' + id,JSON.stringify({team:'a',path:'/projects'}))
    localStorage.setItem('rock.nav.collapsed.v1.' + id,'true')
  },me.id)
  await page.click('#login-submit')
  return {page,reads,errors}
}

test('zero-team login restricts both shells to personal settings and logout', async t => {
  const teams = []
  const {page,reads,errors} = await loginFixture(t,{id:'ordinary',display_name:'Tester',headlamp:true,platform_admin:false},teams)
  async function accountOnly() {
    assert.equal(await page.locator('#sidebar:visible,#sidebar-toggle:visible,.team-switcher:visible,#global-search:visible,#load-context:visible,#context-result:visible').count(),0)
    assert.equal((await page.locator('#main').boundingBox()).width,page.viewportSize().width)
    await page.click('#account-menu-toggle')
    assert.deepEqual(await page.locator('.account-dropdown :is(a,button):visible').evaluateAll(items => items.map(item => item.id)),['identity-link','logout-button'])
  }
  await page.getByRole('heading',{name:'尚未加入团队'}).waitFor()
  assert.deepEqual(await page.evaluate(() => [sessionStorage.getItem('rock.current-team.ordinary'),sessionStorage.getItem('rock.business-return.ordinary')]),[null,null])
  await accountOnly()
  await page.click('#identity-link')
  await page.locator('#password-change-form').waitFor()
  await page.locator('#teams-list').filter({hasText:'尚未分配团队'}).waitFor()
  await accountOnly()
  await page.keyboard.press('Escape')
  assert.deepEqual(reads,[])
  teams.push({team_id:'b',name:'Beta',roles:['viewer'],is_default:true})
  const projects = page.waitForResponse('**/v1/teams/b/projects')
  await page.click('#refresh-identity')
  await page.locator('#context-result').filter({hasText:'团队上下文已解析'}).waitFor()
  assert.equal(await page.inputValue('#team-select'),'b')
  assert.ok(await page.locator('#sidebar').isVisible())
  await projects
  teams.length = 0
  await page.click('#refresh-identity')
  await page.locator('#teams-list').filter({hasText:'尚未分配团队'}).waitFor()
  await accountOnly()
  reads.length = 0
  await page.setViewportSize({width:390,height:844})
  await page.reload()
  await page.locator('#password-change-form').waitFor()
  await accountOnly()
  for (const path of ['/admin','/system/requests','/projects/detail?team=a&project=old','/team/environments','/runtime/resources?team=a']) {
    await page.goto(path)
    await page.locator('#no-team').waitFor()
    assert.equal(page.url(),'http://rock.test/workbench')
    assert.equal(await page.locator('#auth-error:visible,.wb-layout:visible').count(),0)
  }
  await accountOnly()
  await page.click('#logout-button')
  await page.locator('#login-form').waitFor()
  assert.deepEqual(reads,[])
  assert.deepEqual(errors,[])
})

test('zero-team platform admin lands on overview without a business return link', async t => {
  const {page,reads,errors} = await loginFixture(t,{id:'admin',display_name:'Admin',platform_admin:true},[])
  for (const path of [null,'/login','/projects','/workbench?team=a']) {
    if (path) await page.goto(path)
    await page.locator('#platform-overview').waitFor()
    assert.equal(page.url(),'http://rock.test/admin')
    await page.click('#account-menu-toggle')
    assert.equal(await page.locator('#return-workbench:visible,.team-switcher:visible,#business-navigation:visible').count(),0)
  }
  await page.click('#identity-link')
  await page.locator('#password-change-form').waitFor()
  await page.click('#account-menu-toggle')
  await page.click('#admin-entry')
  await page.locator('#platform-overview').waitFor()
  assert.ok(reads.every(path => path.startsWith('/v1/admin/')))
  assert.deepEqual(errors,[])
})

test('business login honors defaults, explicit links, tab context and combined roles', async t => {
  const {page,reads,errors} = await loginFixture(t,{id:'member',display_name:'Member',platform_admin:true},[
    {team_id:'a',name:'Alpha',roles:['viewer']},
    {team_id:'b',name:'Beta',roles:['viewer','release_manager','admin'],is_default:true},
  ])
  await page.locator('.wb-layout').waitFor()
  assert.equal(await page.inputValue('#team-select'),'b')
  assert.equal(await page.textContent('#team-switch-role'),'团队管理员、发布负责人')
  assert.ok(await page.locator('#team-admin-navigation').isVisible())
  assert.ok(reads.includes('/v1/teams/b/approvals/pending'))
  assert.ok(reads.every(path => path.startsWith('/v1/teams/b/')))
  await page.goto('/workbench?team=a')
  await page.locator('.wb-layout').waitFor()
  assert.equal(await page.textContent('#team-switch-role'),'只读成员')
  assert.equal(await page.locator('#team-admin-navigation').isVisible(),false)
  await page.click('#account-menu-toggle')
  await page.click('#admin-entry')
  await page.click('#account-menu-toggle')
  await page.click('#return-workbench')
  await page.waitForURL('**/workbench?team=a')
  await page.click('a.side-link[href="/projects"]')
  await page.locator('#projects-section').waitFor()
  assert.equal(await page.inputValue('#team-select'),'a')
  await page.goto('/projects/detail?team=b&project=project')
  await page.locator('#team-admin-navigation').waitFor()
  assert.equal(await page.inputValue('#team-select'),'b')
  assert.equal(await page.textContent('#team-switch-role'),'团队管理员、发布负责人')
  const writes = []
  await page.route('**/v1/teams/b/memberships', route => {
    if (route.request().method() === 'POST') writes.push(route.request().postDataJSON().roles)
    return route.fulfill({json:{data:[{id:'other',user_id:'other',display_name:'Other',status:'active',version:1,roles:['viewer','developer']}]}})
  })
  await page.click('a.side-link[href="/team/members"]')
  const row = page.locator('[data-team-member="other"]')
  await row.getByText('编辑角色').click()
  assert.equal(await row.locator('[value="viewer"]').isChecked(),false)
  await row.locator('[value="release_manager"]').check()
  await row.locator('[value="viewer"]').click()
  await row.getByText('保存角色').click()
  await page.locator('#team-members-feedback').filter({hasText:'已更新'}).waitFor()
  assert.deepEqual(writes,[['developer','release_manager']])
  for (const path of ['/workbench?team=revoked','/projects/detail?team=revoked&project=old','/projects/detail?team=a&team=b&project=old']) {
    reads.length = 0
    await page.goto(path)
    await page.locator('#auth-error').filter({hasText:'链接中的团队不可用'}).waitFor()
    assert.equal(await page.inputValue('#team-select'),'')
    assert.deepEqual(reads,[])
  }
  assert.deepEqual(errors,[])
})

test('platform workspace isolates routes, team context, overview and return navigation', async t => {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:'http://rock.test',viewport:{width:1366,height:800}})
  page.setDefaultTimeout(5000)
  let admin = true, member = true, unavailable = false
  const errors = [], reads = []
  page.on('pageerror', err => errors.push(err.message))
  await page.route('**/*', route => {
    const path = new URL(route.request().url()).pathname
    const data = data => route.fulfill({json:{data}})
    if (path.startsWith('/v1/') && new URL(page.url()).pathname.startsWith('/admin')) reads.push(path)
    if (path === '/v1/auth/session') return data({session_id:'session'})
    if (path === '/v1/me') return data({id:'tester',display_name:'Admin',platform_admin:admin})
    if (path === '/v1/me/teams') return data(member ? [{team_id:'a',name:'Alpha',role:'admin',is_default:true}] : [])
    if (path.endsWith('/environment-types')) return data({types:[]})
    if (path.endsWith('/delivery')) return data({environments:[],targets:[]})
    if (path === '/v1/me/sessions') return data({items:[]})
    if (path === '/v1/admin/overview') return unavailable ? route.fulfill({status:503,json:{}}) :
      data({users:13,teams:2,projects:7,applications:3,environments:0,
        builds_succeeded_24h:10,builds_failed_24h:2,deployments_succeeded_24h:6,deployments_failed_24h:0})
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route, path)
  })
  async function enter() {
    await page.locator('#account-menu-toggle').click()
    assert.equal(await page.locator('#return-workbench').isVisible(),false)
    await page.locator('#admin-entry').click()
    await page.locator('[data-count="users"]').filter({hasText:'13'}).waitFor()
  }
  await page.goto('/team/environments?team=a')
  await enter()
  assert.equal(await page.locator('#team-switch-trigger').isVisible(),false)
  assert.equal(await page.locator('#business-navigation').isVisible(),false)
  assert.deepEqual(await page.locator('#platform-counts dd').allTextContents(), ['13','2','7','3','0'])
  assert.deepEqual(await page.locator('#delivery-activity td').allTextContents(), ['10','2','6','0'])
  if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:process.env.ROCK_DRILL_SCREENSHOTS+'/overview.png'})
  await page.click('#global-search')
  assert.deepEqual(await page.locator('#search-results a').evaluateAll(nodes => nodes.map(n => n.pathname).sort()),
    routes.filter(p => p.access === 'platform' && p.label).map(p => p.path).sort())
  await page.keyboard.press('Escape')
  unavailable = true
  await page.click('#refresh-overview')
  await page.locator('#overview-update').filter({hasText:'失败'}).waitFor()
  assert.equal(await page.locator('[data-count="users"]').textContent(),'-')
  assert.deepEqual(await page.locator('#delivery-activity td').allTextContents(), ['-','-','-','-'])
  unavailable = false
  await page.click('#refresh-overview')
  await page.locator('[data-count="users"]').filter({hasText:'13'}).waitFor()
  await page.click('#platform-navigation a[href="/admin/status"]')
  await page.click('#nav-collapse')
  await page.reload()
  await page.locator('#admin-content').waitFor()
  assert.equal(await page.locator('#nav-collapse').getAttribute('aria-expanded'),'false')
  await page.click('#nav-collapse')
  assert.equal(await page.locator('#team-select').inputValue(),'')
  assert.deepEqual(reads.filter(path => path.startsWith('/v1/teams/')),[])
  assert.equal(await page.locator('#return-workbench').isVisible(),false)
  await page.click('#account-menu-toggle')
  await page.locator('#account-menu #return-workbench').waitFor()
  assert.equal(await page.locator('#admin-entry').isVisible(),false)
  if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:process.env.ROCK_DRILL_SCREENSHOTS+'/return-menu.png'})
  await page.click('#return-workbench')
  await page.waitForURL('**/team/environments?team=a')
  await page.goto('/projects')
  await page.waitForFunction(() => document.querySelector('#team-select').value === 'a')
  await enter()
  assert.equal(await page.locator('#return-workbench').getAttribute('href'),'/projects')
  await page.evaluate(() => sessionStorage.setItem('rock.business-return.tester',JSON.stringify({team:'a',path:'//outside.test'})))
  await page.reload()
  await page.click('#account-menu-toggle')
  await page.locator('#return-workbench').waitFor()
  assert.equal(await page.locator('#return-workbench').getAttribute('href'),'/workbench')
  member = false
  await page.reload()
  await page.locator('[data-count="users"]').filter({hasText:'13'}).waitFor()
  await page.click('#account-menu-toggle')
  assert.equal(await page.locator('#return-workbench').isVisible(),false)
  member = true
  await page.evaluate(() => sessionStorage.setItem('rock.business-return.tester',JSON.stringify({team:'revoked',path:'/projects'})))
  await page.reload()
  await page.click('#account-menu-toggle')
  await page.locator('#return-workbench').waitFor()
  assert.equal(await page.locator('#return-workbench').getAttribute('href'),'/workbench')
  assert.equal(await page.evaluate(() => sessionStorage.getItem('rock.business-return.tester')),null)
  await page.addInitScript(() => {
    for (const key of ['sessionStorage','localStorage']) {
      Object.defineProperty(window,key,{get(){throw new Error('storage blocked')}})
    }
  })
  await page.goto('/projects')
  await enter()
  assert.equal(await page.locator('#return-workbench').getAttribute('href'),'/workbench')
  await page.click('#account-menu-toggle')
  await page.click('#return-workbench')
  await page.waitForURL('**/workbench')
  admin = false
  reads.length = 0
  await page.goto('/admin')
  await page.waitForURL('**/workbench')
  assert.ok(!reads.includes('/v1/admin/overview'))
  assert.deepEqual(errors,[])
})

test('manifest editor checks target, invalidates a changed plan and hides writes from viewers', async t => {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:'http://rock.test'})
  page.setDefaultTimeout(5000)
  const writes = [], errors = []
  page.on('pageerror', err => errors.push(err.message))
  await page.route('**/*', route => {
    const path = new URL(route.request().url()).pathname
    const data = data => route.fulfill({json:{data}})
    if (path === '/v1/me') return data({id:'tester',display_name:'Test',native_resources:true})
    if (path === '/v1/me/teams') return data([{team_id:'a',name:'A',role:'admin'},{team_id:'b',name:'B',role:'viewer'}])
    if (path.endsWith('/resources/namespaces')) return data(['dev','qa'])
    if (route.request().method() === 'POST') {
      writes.push(path)
      const preview = route.request().postDataJSON().documents
      preview[0].metadata.namespace = path.split('/').at(-2)
      return data({plan_id:'plan',items:[{status:'checked'}],preview})
    }
    if (path.endsWith('/deployments')) return data({items:[]})
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route, path)
  })
  await page.goto('/runtime/resources?team=a&kind=deployments')
  await page.getByRole('link',{name:'新增 Deployment'}).click()
  const editor = page.getByLabel('资源清单'), create = page.getByRole('button',{name:/^(创建资源|确认创建)$/})
  const mode = name => page.getByRole('button',{name,exact:true}).click()
  const check = async () => {
    assert.equal(await create.isEnabled(),false)
    await mode('预检查')
    await page.getByText(/5m 内有效/).waitFor()
    assert.equal(await create.isEnabled(),true)
  }
  assert.equal(await page.getByRole('button',{name:'Form'}).getAttribute('aria-pressed'),'true')
  if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/form.png`})
  await check()
  await page.getByLabel('资源名称').fill('sample')
  assert.equal(await create.isEnabled(),false)
  await page.getByLabel('容器镜像').fill('example.invalid/test:1')
  await page.getByText('环境变量',{exact:true}).click()
  await mode('添加环境变量')
  await page.getByLabel('变量名',{exact:true}).fill('APP')
  await page.getByLabel('值',{exact:true}).fill('100')
  await mode('JSON')
  const doc = JSON.parse(await editor.inputValue())
  assert.equal(doc.spec.selector.matchLabels.app,'sample')
  assert.equal(doc.spec.template.spec.containers[0].env[0].value,'100')
  await check()
  doc.spec.minReadySeconds = 12
  await editor.fill(JSON.stringify(doc))
  assert.equal(await create.isEnabled(),false)
  await mode('Form')
  await page.getByLabel('副本数量').fill('3')
  await mode('JSON')
  doc.spec.replicas = 3
  assert.deepEqual(JSON.parse(await editor.inputValue()),doc)
  await editor.fill(JSON.stringify([doc,{apiVersion:'v1',kind:'ConfigMap',metadata:{name:'old'}}]))
  await mode('Form')
  await page.getByLabel('当前资源').selectOption('1')
  await page.getByLabel('资源名称').fill('new')
  await mode('JSON')
  assert.deepEqual(JSON.parse(await editor.inputValue()),[doc,{apiVersion:'v1',kind:'ConfigMap',metadata:{name:'new'}}])
  await editor.fill(JSON.stringify(doc))
  await mode('Form')
  await page.getByLabel('副本数量').fill('1')
  await mode('YAML')
  const source = await editor.inputValue()
  assert.match(source,/kind: Deployment/)
  await editor.fill(source+'kind: Secret\n')
  await page.getByText(/字段重复/).waitFor()
  await editor.fill(source.replace('metadata:', 'metadata:\n  namespace: dev'))
  await page.getByRole('button',{name:'预检查'}).click()
  await page.getByText(/5m 内有效/).waitFor()
  assert.equal(await create.isEnabled(),true)
  await page.getByLabel('Namespace').selectOption('qa')
  await page.getByText(/与所选 Namespace 不一致/).waitFor()
  assert.equal(await create.isEnabled(),false)
  await editor.fill(source)
  await page.getByRole('button',{name:'预检查'}).click()
  await page.getByText(/5m 内有效/).waitFor()
  await editor.fill(source.replace('replicas: 1','replicas: 2'))
  assert.equal(await create.isEnabled(),false)
  await mode('JSON')
  const unsupported = JSON.stringify({apiVersion:'v1',kind:'Service',metadata:{name:'outside'},spec:{type:'ExternalName'}})
  await editor.fill(unsupported)
  await mode('Form')
  await page.getByText(/不支持表单编辑/).waitFor()
  assert.equal(await editor.inputValue(),unsupported)
  assert.deepEqual(writes,['dev','dev','dev','qa'].map(ns=>`/v1/teams/a/resources/namespaces/${ns}/preflight`))
  assert.deepEqual(errors,[])
  await page.goto('/runtime/resources?team=b&kind=deployments&create=1')
  await page.locator('.resource-heading h2').filter({hasText:'Deployments'}).waitFor()
  assert.equal(await page.locator('.resource-add,.resource-create').count(),0)
})

test('normalized YAML review preserves the draft and confirms only the checked batch with original Secret values', async t => {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:'http://rock.test',viewport:{width:1366,height:800}})
  page.setDefaultTimeout(5000)
  const ingress = {apiVersion:'networking.k8s.io/v1',kind:'Ingress',metadata:{name:'demo-push-ingress',namespace:'dev'},
    spec:{ingressClassName:'higress-community',rules:[{host:'app.example.invalid',http:{paths:[{path:'/push',pathType:'Prefix',backend:{service:{name:'demo-push-service',port:{number:3010}}}}]}}],
      tls:[{hosts:['app.example.invalid'],secretName:'demo-tls'}]}}
  const secret = {apiVersion:'v1',kind:'Secret',metadata:{name:'demo'},stringData:{password:'test-only'},data:{key:'ZGVtbw=='}}
  const created = []
  let missing = false
  await page.route('**/*', route => {
    const path = new URL(route.request().url()).pathname
    const data = data => route.fulfill({json:{data}})
    if (path === '/v1/me') return data({id:'tester',display_name:'Test',native_resources:true})
    if (path === '/v1/me/teams') return data([{team_id:'a',name:'Alpha',role:'admin'}])
    if (path.endsWith('/resources/namespaces')) return data(['dev'])
    if (path.endsWith('/preflight')) {
      const items = [{status:'checked',removed:['status','metadata.uid']}]
      const preview = [ingress]
      if (route.request().postDataJSON().documents.length === 2) {
        items.push({status:'checked'})
        preview.push({...secret,metadata:{name:'demo',namespace:'dev'},stringData:{password:'[redacted]'},data:{key:'[redacted]'}})
      }
      return data({plan_id:'plan',items,preview:missing ? undefined : preview})
    }
    if (path.endsWith('/create')) {
      created.push(route.request().postDataJSON())
      return data({items:[{status:'created'},{status:'created'}]})
    }
    if (path.endsWith('/deployments')) return data({items:[]})
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route,path)
  })
  await page.goto('/runtime/resources?team=a&kind=deployments')
  await page.getByRole('link',{name:'新增 Deployment'}).click()
  const click = name => page.getByRole('button',{name,exact:true}).click()
  await click('JSON')
  const editor = page.getByLabel('资源清单')
  await editor.fill(JSON.stringify({...ingress,metadata:{...ingress.metadata,uid:'old'},status:{loadBalancer:{ingress:[{ip:'192.0.2.1'}]}}}))
  await click('YAML')
  const draft = await editor.inputValue()
  await click('预检查')
  const review = page.getByLabel('待提交清单')
  await review.waitFor()
  assert.equal(await editor.inputValue(),draft)
  assert.match(await review.innerText(),/已移除.*status.*metadata.uid/)
  assert.doesNotMatch(await review.locator('pre').innerText(),/status|uid|192\.0\.2\.1/)
  assert.match(await review.locator('pre').innerText(),/3010/)
  assert.equal(created.length,0)
  if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:process.env.ROCK_DRILL_SCREENSHOTS+'/normalized.png'})
  await editor.fill(draft+'---\n'+JSON.stringify(secret))
  await review.waitFor({state:'hidden'})
  missing = true
  await click('预检查')
  await page.getByText(/未取得匹配/).waitFor()
  assert.ok(await page.getByRole('button',{name:'创建资源'}).isDisabled())
  missing = false
  await click('预检查')
  await review.waitFor()
  assert.doesNotMatch(await review.innerText(),/test-only|ZGVtbw==/)
  assert.match(await review.innerText(),/redacted/)
  await click('确认创建')
  await page.getByText('已创建',{exact:true}).nth(1).waitFor()
  assert.deepEqual(created,[{documents:[ingress,{...secret,metadata:{name:'demo',namespace:'dev'}}],plan_id:'plan'}])
})

test('all resource forms round-trip and a failed batch never enables create', async t => {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:'http://rock.test'})
  const errors = []
  page.setDefaultTimeout(4000)
  page.on('pageerror', err => errors.push(err.message))
  page.on('dialog', d => d.accept())
  await page.route('**/*', route => {
    const path = new URL(route.request().url()).pathname
    const data = data => route.fulfill({json:{data}})
    if (path === '/v1/me') return data({id:'tester',display_name:'Test',native_resources:true})
    if (path === '/v1/me/teams') return data([{team_id:'a',name:'A',role:'admin'}])
    if (path.endsWith('/resources/namespaces')) return data(['dev'])
    if (path.endsWith('/ingressclasses')) return data({items:['traefik']})
    if (path.endsWith('/services')) return data({items:[{name:'web',ports:[{port:8080,name:'http',target_port:'9080'}]}]})
    if (path.endsWith('/preflight')) return data({plan_id:'invalid',items:[{status:'failed',message:'not permitted'}]})
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route,path)
  })
  await page.goto('/runtime/resources?team=a&create=1')
  const select = page.getByRole('combobox',{name:'资源类型'})
  const mode = name => page.getByRole('button',{name,exact:true}).click()
  await select.waitFor()
  const kinds = await select.locator('option').evaluateAll(options=>options.map(x=>x.value))
  assert.equal(kinds.length,10)
  for (const kind of kinds) {
    await select.selectOption(kind)
    assert.equal(await select.inputValue(),kind)
    if (kind === 'Service') {
      await page.getByLabel('资源名称').fill('round.trip')
      await page.getByText(/Service 名称不能包含点号/).waitFor()
      await mode('添加端口')
      assert.equal(await page.getByLabel('服务端口').nth(1).inputValue(),'81')
    }
    if (kind === 'Secret') {
      await mode('添加密钥')
      assert.equal(await page.getByLabel('密钥值 1').getAttribute('type'),'password')
    }
    const name = kind==='Ingress' ? 'round.trip' : 'round-trip'
    await page.getByLabel('资源名称').fill(name)
    if (kind === 'Ingress') {
      const [cls,svc,port] = ['Ingress Class','后端服务','服务端口'].map(name=>page.getByRole('combobox',{name}))
      for (const field of [cls,svc,port]) assert.equal(await field.inputValue(),'')
      await cls.click()
      await page.getByRole('option',{name:'traefik',exact:true}).click()
      assert.equal(await cls.inputValue(),'traefik')
      await cls.fill('custom')
      await svc.click()
      await page.getByRole('option',{name:'web',exact:true}).click()
      await port.click()
      assert.deepEqual(await page.locator('.mf-choice [role=option]').allTextContents(),['8080','http'])
      if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/ingress.png`})
      await port.press('ArrowDown')
      await port.press('Enter')
      await mode('JSON')
      const spec = JSON.parse(await page.getByLabel('资源清单').inputValue()).spec
      assert.equal(spec.ingressClassName,'custom')
      assert.deepEqual(spec.rules[0].http.paths[0].backend.service,{name:'web',port:{number:8080}})
      await mode('Form')
      await cls.fill('')
      await svc.fill('web.dev')
      await page.getByText(/后端服务名称不能包含点号/).waitFor()
      assert.equal(await port.inputValue(),'')
      await svc.fill('custom-web')
      await port.fill('admin')
    }
    await mode('预检查')
    await page.getByText('not permitted').waitFor()
    assert.equal(await page.getByRole('button',{name:'创建资源'}).isEnabled(),false)
    await mode('YAML')
    await mode('JSON')
    const doc = JSON.parse(await page.getByLabel('资源清单').inputValue())
    assert.equal(doc.kind,kind)
    assert.equal(doc.metadata.name,name)
    if (kind === 'Ingress') {
      assert.ok(!('ingressClassName' in doc.spec))
      assert.deepEqual(doc.spec.rules[0].http.paths[0].backend.service,{name:'custom-web',port:{name:'admin'}})
    }
    await mode('Form')
    assert.equal(await select.inputValue(),kind)
  }
  assert.deepEqual(errors,[])
})

test('native resource menus and Pod logs follow the active team role', async t => {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:'http://rock.test'})
  page.setDefaultTimeout(5000)
  const teams = ['admin','developer','release_manager','viewer'].map(role => ({team_id:role, name:role, role}))
  const pod = {name:'api-7d8',uid:'current',status:'Running',containers:[{name:'api',ready:true}]}
  const configurationReads = []
  await page.route('**/*', route => {
    const path = new URL(route.request().url()).pathname
    const data = data => route.fulfill({json:{data}})
    if (path === '/v1/me') return data({id:'tester',display_name:'Test',native_resources:true})
    if (path === '/v1/me/teams') return data(teams)
    if (path.endsWith('/resources/namespaces')) return data(['dev'])
    if (path.endsWith('/pods')) return data({items:[pod]})
    if (path.endsWith('/logs/api')) return data({logs:'role-log',truncated:false})
    if (/\/(secrets|configmaps)/.test(path)) configurationReads.push(path)
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route,path)
  })
  for (const {role} of teams) {
    await page.goto(`/runtime/resources?team=${role}&kind=pods`)
    await page.getByText(pod.name).waitFor()
    assert.equal(await page.locator('[data-kind="configmaps"]').count(),Number(role!=='viewer'))
    assert.equal(await page.locator('[data-kind="secrets"]').count(),Number(role==='admin' || role==='developer'))
    assert.equal(await page.locator('.resource-add').count(),Number(role === 'admin' || role === 'developer'))
    await page.getByText(pod.name).click()
    await page.getByRole('button',{name:'日志',exact:true}).click()
    await page.getByText('role-log').waitFor()
  }
  await page.goto('/runtime/resources?team=viewer&kind=secrets')
  await page.getByText(/资源链接无效/).waitFor()
  await page.goto('/runtime/resources?team=release_manager&kind=secrets')
  await page.getByText(/资源链接无效/).waitFor()
  assert.deepEqual(configurationReads,[])
})

test('editing stays on Details, submits only changed fields and requires a reload on conflict', async t => {
  const browser=await chromium.launch()
  t.after(()=>browser.close())
  const page=await browser.newPage({baseURL:'http://rock.test'})
  page.setDefaultTimeout(5000)
  const posts=[]
  let version=10
  await page.route('**/*',route=>{
    const path=new URL(route.request().url()).pathname
    const data=data=>route.fulfill({json:{data}})
    if (path==='/v1/me') return data({id:'user',native_resources:true})
    if (path==='/v1/me/teams') return data([{team_id:'a',name:'Dev',role:'developer'},{team_id:'b',name:'Other',role:'release_manager'}])
    if (path.endsWith('/resources/namespaces')) return data(['dev'])
    if (path.endsWith('/services')) return data({items:[{name:'api',uid:'one',created:new Date().toISOString(),service_type:'ClusterIP'}]})
    if (path.endsWith('/yaml')) return data({yaml:'kind: Service'})
    if (path.endsWith('/edit')) return data({resourceVersion:String(version),sections:[{key:'port:0',target:'api',values:{port:'80',targetPort:version===10?'8080':'9090'}}]})
    if (route.request().method()==='POST') {
      const input=route.request().postDataJSON()
      posts.push(input)
      if (path.endsWith('/preflight')) return data({plan_id:`plan-${posts.length}`,managers:['Rock','Argo CD'],diffs:[{section:'port:0',before:{port:'80',targetPort:'8080'},after:{port:'80',...input.changes[0].values}}]})
      version++
      return route.fulfill({status:409,json:{error:{message:'资源已变化'}}})
    }
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route,path)
  })
  const open=team=>page.goto(`/runtime/resources?team=${team}&namespace=dev&kind=services&resource_uid=one`)
  const button=name=>page.getByRole('button',{name,exact:true})
  await open('a')
  await button('YAML').click()
  await page.locator('.workload-detail pre').waitFor()
  assert.equal(await button('修改配置').count(),0)
  await button('详情').click()
  assert.deepEqual(await page.locator('.resource-title button').evaluateAll(nodes=>nodes.map(el=>el.ariaLabel||el.textContent.trim())),['修改配置','刷新资源详情'])
  await button('修改配置').click()
  const target=page.locator('.resource-facts').getByLabel('目标端口',{exact:true})
  await target.waitFor()
  assert.equal(await page.getByRole('dialog').count(),0)
  assert.ok(await button('预检').isDisabled())
  await target.fill('8081')
  await button('取消').click()
  assert.equal(posts.length,0)
  await button('修改配置').click()
  await target.waitFor()
  assert.equal(await target.inputValue(),'8080')
  await target.fill('8081')
  if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/inline-service.png`})
  await button('预检').click()
  await page.getByRole('dialog',{name:'确认变更'}).getByText('8081').waitFor()
  const acknowledge=page.getByRole('checkbox',{name:/覆盖风险/})
  await page.getByText('管理标记：Rock、Argo CD').waitFor()
  assert.ok(await button('确认保存').isDisabled())
  await acknowledge.check()
  assert.ok(await button('确认保存').isEnabled())
  await button('返回修改').click()
  assert.equal(await button('确认保存').count(),0)
  assert.equal(await target.inputValue(),'8081')
  await target.fill('8082')
  await button('预检').click()
  await acknowledge.waitFor()
  assert.ok(!await acknowledge.isChecked())
  await acknowledge.check()
  await button('确认保存').click()
  await button('重新读取').click()
  await target.waitFor()
  assert.equal(await target.inputValue(),'9090')
  assert.ok(await button('预检').isDisabled())
  assert.equal(posts.length,3)
  assert.equal(posts[1].acknowledge_overwrite,undefined)
  assert.deepEqual(posts[2],{resourceVersion:'10',changes:[{section:'port:0',values:{targetPort:'8082'}}],plan_id:'plan-2',acknowledge_overwrite:true})
  await open('b')
  await page.locator('.resource-title h2').waitFor()
  assert.equal(await button('修改配置').count(),0)
})

test('Deployment edits separate Spec from Status and clear only the changed tag’s digest', async t => {
  const browser=await chromium.launch()
  t.after(()=>browser.close())
  const page=await browser.newPage({baseURL:'http://rock.test',viewport:{width:1440,height:900}})
  page.setDefaultTimeout(5000)
  const repo='registry.example:5000/dev/api', digest='@sha256:'+'d'.repeat(64)
  await page.addInitScript(()=>Object.defineProperty(navigator,'clipboard',{value:{writeText:async text=>{window.copied=text}}}))
  const containers=[{name:'app',image:repo+':v1'},{name:'worker',image:'worker:stable'+digest},
    {name:'cache',image:'cache'},{name:'proxy',image:'proxy'+digest}]
  const posts=[]
  await page.route('**/*',route=>{
    const path=new URL(route.request().url()).pathname
    const data=data=>route.fulfill({json:{data}})
    if (path==='/v1/me') return data({id:'user',native_resources:true})
    if (path==='/v1/me/teams') return data([{team_id:'a',name:'Dev',role:'developer'}])
    if (path.endsWith('/resources/namespaces')) return data(['dev'])
    if (path.endsWith('/deployments')) return data({items:[{name:'api',uid:'one',created:new Date().toISOString(),status:'Ready',ready:1,desired:1,updated:1,available:1,containers}]})
    if (path.endsWith('/topology')) return data({nodes:[],applications:[]})
    if (path.endsWith('/details')) return data({details:{strategy:'RollingUpdate',replicas:1,unavailable:0,containers:[{name:'app',requests:{cpu:'100m'}}]}})
    if (path.endsWith('/edit')) return data({resourceVersion:'12',sections:[
      {key:'replicas',values:{replicas:'1'}}, ...containers.map(({name,image})=>({key:'image:'+name,target:name,values:{image}})),
      {key:'resources:app',values:{'requests.cpu':'100m','requests.memory':'','limits.cpu':'','limits.memory':''}}]})
    if (path.endsWith('/preflight')) {
      const {changes}=route.request().postDataJSON()
      posts.push(changes)
      return data({plan_id:'plan',image_identity_risk:true,image_risks:posts.length===1?['pvc','secret']:['image_source','custom_service_account'],diffs:changes.map(({section,values})=>({section,before:{image:containers.find(c=>'image:'+c.name===section).image},after:values}))})
    }
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route,path)
  })
  await page.goto('/runtime/resources?team=a&kind=deployments&namespace=dev&resource_uid=one')
  const table=page.locator('.template-list')
  await table.getByText(repo,{exact:true}).waitFor()
  assert.deepEqual(await table.locator('tbody td:nth-child(2)').allTextContents(),[repo,'worker','cache','proxy'])
  assert.deepEqual(await table.locator('tbody td:nth-child(3)').allTextContents(),['v1','stable','latest（默认）','-'])
  assert.deepEqual(await table.locator('tbody td:last-child').allTextContents(),['-','sha256:dddddddddd…','-','sha256:dddddddddd…'])
  const click=name=>page.getByRole('button',{name,exact:true}).click()
  await click('proxy 镜像摘要')
  await table.getByText(digest.slice(1),{exact:true}).waitFor()
  await click('复制 proxy 镜像摘要')
  assert.equal(await page.evaluate(()=>window.copied),digest.slice(1))
  for (const width of [1100,1280,1440]) {
    await page.setViewportSize({width,height:900})
    assert.ok(await table.evaluate(el=>el.scrollWidth<=el.clientWidth && el.getBoundingClientRect().right<=innerWidth))
    if (process.env.ROCK_DRILL_SCREENSHOTS) await table.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/image-versions-${width}.png`})
  }
  await click('修改配置')
  const section=name=>page.locator('.resource-section').filter({has:page.getByRole('button',{name})})
  const replicas=section(/^Spec（部署配置）/).getByLabel('期望副本')
  await replicas.waitFor()
  await click('减少一个副本')
  assert.equal(await replicas.inputValue(),'0')
  assert.ok(await page.getByRole('button',{name:'减少一个副本'}).isDisabled())
  await click('增加一个副本')
  assert.equal(await replicas.inputValue(),'1')
  await replicas.fill('2.5')
  await click('预检')
  await page.getByText(/期望副本数必须/).waitFor()
  await replicas.fill('5')
  await click('增加一个副本')
  assert.equal(await replicas.inputValue(),'6')
  await replicas.fill('1')
  assert.ok(await page.getByRole('button',{name:'预检',exact:true}).isDisabled())
  assert.equal(await section(/^Status（状态）/).locator('input,select,textarea').count(),0)
  const names=table.getByLabel('镜像名称'), tags=table.getByLabel('镜像标签')
  const bg=()=>tags.first().evaluate(el=>getComputedStyle(el).backgroundColor)
  const editable=await bg()
  await tags.first().fill('v2')
  assert.notEqual(await bg(),editable)
  if (process.env.ROCK_DRILL_SCREENSHOTS) {
    await page.evaluate(()=>window.scrollTo(0,0))
    await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/deployment-edit-layout.png`,fullPage:true})
  }
  await names.first().fill(repo+':v3')
  await click('预检')
  await page.getByText(/IMAGE_NAME 需填写/).waitFor()
  assert.equal(posts.length,0)
  await names.first().fill(repo)
  await click('预检')
  await page.getByRole('dialog').getByText(repo+':v2',{exact:true}).waitFor()
  assert.deepEqual(posts[0],[{section:'image:app',values:{image:repo+':v2'}}])
  const confirmImage=page.getByRole('button',{name:'确认保存',exact:true})
  await page.getByText(/持久卷（PVC）.*Secret 引用/).waitFor()
  assert.equal(await page.getByText(/新的镜像来源/).count(),0)
  assert.ok(await confirmImage.isDisabled())
  await page.getByLabel('我已核对镜像版本并确认权限风险').check()
  assert.ok(await confirmImage.isEnabled())
  await click('返回修改')
  await tags.first().fill('v1')
  assert.equal(await bg(),editable)
  await names.last().fill('mirror:5000/proxy')
  const pin=name=>table.getByRole('button',{name:name+' 镜像摘要',exact:true}).getAttribute('title')
  assert.equal(await pin('proxy'),digest.slice(1))
  await tags.last().fill('stable')
  assert.equal(await pin('worker'),digest.slice(1))
  await click('预检')
  await page.getByText(/proxy：已解除摘要锁定，将按标签 stable/).waitFor()
  await page.getByText(/IMAGE_NAME 已变更/).waitFor()
  await page.getByText(/自定义服务账号/).waitFor()
  assert.ok(await confirmImage.isDisabled())
  assert.deepEqual(posts[1],[{section:'image:proxy',values:{image:'mirror:5000/proxy:stable'}}])
  if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/tag-unlock.png`})
  await click('返回修改')
  await click('proxy 镜像摘要')
  const input=table.locator('input[data-field=IMAGE_DIGEST]')
  await input.fill(digest)
  await click('预检')
  await page.getByText(/镜像仍由摘要锁定/).waitFor()
  assert.deepEqual(posts[2],[{section:'image:proxy',values:{image:'mirror:5000/proxy:stable'+digest}}])
  await click('返回修改')
  await tags.last().fill('v3')
  assert.equal(await input.inputValue(),'')
  await input.fill('sha256:1234')
  await click('预检')
  await page.getByText(/IMAGE_DIGEST 格式错误/).waitFor()
  assert.equal(posts.length,3)
  const replacement='sha256:'+'a'.repeat(64)
  await input.fill('@'+replacement)
  assert.equal(await input.inputValue(),replacement)
  if (process.env.ROCK_DRILL_SCREENSHOTS) await table.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/image-digest-edit.png`})
  await click('预检')
  await page.getByText(/proxy：已指定新摘要/).waitFor()
  await page.getByRole('dialog').getByText('mirror:5000/proxy:v3@'+replacement,{exact:true}).waitFor()
  assert.deepEqual(posts[3],[{section:'image:proxy',values:{image:'mirror:5000/proxy:v3@'+replacement}}])
  await click('返回修改')
  await click('清空摘要')
  assert.equal(await input.inputValue(),'')
  await click('取消')
  await click('修改配置')
  assert.equal(await pin('proxy'),digest.slice(1))
  await tags.nth(1).fill('stable')
  assert.equal(await pin('worker'),digest.slice(1))
  await tags.nth(1).fill('next')
  await click('预检')
  await page.getByText(/worker：已解除摘要锁定，将按标签 next/).waitFor()
  assert.deepEqual(posts[4],[{section:'image:worker',values:{image:'worker:next'}}])
})

test('resource requests and limits use numeric values and independent unit menus', async t => {
  const browser=await chromium.launch()
  t.after(()=>browser.close())
  const page=await browser.newPage({baseURL:'http://rock.test',viewport:{width:1280,height:900}})
  page.setDefaultTimeout(5000)
  const before={'requests.cpu':'100m','requests.memory':'','limits.cpu':'1','limits.memory':'512Mi'}
  const posts=[]
  await page.route('**/*',route=>{
    const path=new URL(route.request().url()).pathname
    const data=data=>route.fulfill({json:{data}})
    if (path==='/v1/me') return data({id:'user',native_resources:true})
    if (path==='/v1/me/teams') return data([{team_id:'a',name:'Dev',role:'developer'}])
    if (path.endsWith('/resources/namespaces')) return data(['dev'])
    if (path.endsWith('/deployments')) return data({items:[{name:'api',uid:'one',created:new Date().toISOString(),status:'Ready',ready:1,desired:1,containers:[{name:'app',image:'app:v1'}]}]})
    if (path.endsWith('/topology')) return data({nodes:[],applications:[]})
    if (path.endsWith('/details')) return data({details:{containers:[{name:'app',requests:{cpu:'100m'},limits:{cpu:'1',memory:'512Mi'}}]}})
    if (path.endsWith('/edit')) return data({resourceVersion:'1',sections:[{key:'resources:app',values:before}]})
    if (path.endsWith('/preflight')) {
      const {changes}=route.request().postDataJSON()
      posts.push(changes)
      return data({plan_id:'plan',diffs:[{section:'resources:app',before,after:{...before,...changes[0].values}}]})
    }
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route,path)
  })
  await page.goto('/runtime/resources?team=a&kind=deployments&namespace=dev&resource_uid=one')
  const click=name=>page.getByRole('button',{name,exact:true}).click()
  const grid=page.locator('.resource-limits')
  const amount=key=>grid.locator(`input[data-field="${key}"]`)
  const unit=key=>grid.locator(`select[data-unit="${key}"]`)
  const options=key=>unit(key).locator('option').evaluateAll(nodes=>nodes.map(n=>n.value))
  await click('修改配置')
  await amount('requests.cpu').waitFor()
  assert.deepEqual(await grid.locator('input').evaluateAll(nodes=>nodes.map(n=>n.value)),['100','','1','512'])
  assert.deepEqual(await grid.locator('select').evaluateAll(nodes=>nodes.map(n=>n.value)),['m','Mi','','Mi'])
  assert.deepEqual(await options('requests.cpu'),['m',''])
  assert.deepEqual(await options('requests.memory'),['Mi','Gi','Ti'])
  assert.deepEqual(await options('limits.memory'),['Mi','Gi','Ti'])
  await unit('requests.memory').selectOption('Gi')
  for (const text of ['256Mi','-1','1e3','1.2.3']) {
    await amount('requests.memory').fill(text)
    assert.equal(await amount('requests.memory').inputValue(),'')
  }
  await amount('requests.cpu').fill('100m')
  assert.equal(await amount('requests.cpu').inputValue(),'100')
  assert.ok(await page.getByRole('button',{name:'预检',exact:true}).isDisabled())
  await amount('requests.cpu').fill('0.5')
  await click('预检')
  await page.getByText(/最小精度/).waitFor()
  assert.equal(posts.length,0)
  await unit('requests.cpu').selectOption('')
  await amount('requests.memory').fill('0.25')
  await amount('limits.memory').fill('')
  for (const width of [1100,1440]) {
    await page.setViewportSize({width,height:900})
    assert.equal(await grid.locator('input').evaluateAll(ns=>new Set(ns.map(n=>n.offsetTop)).size),2)
    assert.ok(await grid.evaluate(el=>el.scrollWidth<=el.clientWidth))
    if (process.env.ROCK_DRILL_SCREENSHOTS) await grid.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/resources-${width}.png`})
  }
  await click('预检')
  await page.getByRole('dialog').getByText('0.25Gi').waitFor()
  assert.deepEqual(posts[0],[{section:'resources:app',values:{'requests.cpu':'0.5','requests.memory':'0.25Gi','limits.memory':''}}])
  await click('返回修改')
  await click('取消')
  before['limits.memory']='512M'
  await click('修改配置')
  assert.equal(await unit('requests.cpu').inputValue(),'m')
  assert.equal(await amount('limits.memory').inputValue(),'512')
  assert.equal(await unit('limits.memory').inputValue(),'M')
  assert.deepEqual(await options('limits.memory'),['Mi','Gi','Ti','M'])
  assert.deepEqual(await options('requests.memory'),['Mi','Gi','Ti'])
  await amount('requests.cpu').fill('200')
  await click('预检')
  await page.getByRole('dialog').getByText('200m').waitFor()
  assert.deepEqual(posts[1],[{section:'resources:app',values:{'requests.cpu':'200m'}}])
})

test('history loads only requested snapshots and never offers a Secret preview', async t => {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:'http://rock.test',viewport:{width:1366,height:768}})
  page.setDefaultTimeout(5000)
  const fetched=[]
  await page.route('**/*',route=>{
    const {pathname:path,searchParams}=new URL(route.request().url())
    const data=data=>route.fulfill({json:{data}})
    if (path==='/v1/me') return data({id:'user',native_resources:true})
    if (path==='/v1/me/teams') return data([{team_id:'test',name:'Test',role:'developer'}])
    if (path.endsWith('/resources/namespaces')) return data(['dev'])
    if (/\/(configmaps|secrets|services)$/.test(path)) return data({items:[{name:'db',uid:'one',created:new Date().toISOString()}]})
    if (path.endsWith('/details')) return data({resource_version:'12',data:{}})
    if (path.endsWith('/history')) {
      const id=searchParams.get('version')
      if (path.includes('/services/')) {
        const at='2026-12-24T00:00:12Z'
        const edit={actor:'Alex',at,resourceVersion:'11',managers:['Helm'],fields:['port:0/targetPort']}
        return data({versions:[
          {id:'12',resourceVersion:'12',origin:'MODIFIED',observed_at:at,manager:'argocd-controller',diverged:edit.fields},
          {id:'11',resourceVersion:'11',origin:'MODIFIED',observed_at:at,edit},
        ],unobserved:[{...edit,resourceVersion:'13'}]})
      }
      if (!id) return data({versions:['12','11'].map(id=>({id,resourceVersion:id,manager:'kubectl-apply',origin:'MODIFIED',observed_at:`2026-12-24T00:00:${id}Z`}))})
      fetched.push(id)
      const extra=id==='12' ? '  enabled: true\n' : ''
      const obsolete=id==='11' ? '  legacy: true\n' : ''
      return data({yaml:`apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: db\ndata:\n  example: change-${id}\n${extra}  host: db.dev\n${obsolete}  port: 3306\n  note: ${'long-'.repeat(30)}\n`})
    }
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route,path)
  })
  async function open(kind) {
    await page.goto(`/runtime/resources?team=test&namespace=dev&kind=${kind}&resource_uid=one`)
    await page.getByRole('button',{name:'变更历史',exact:true}).click()
    await page.getByRole('table',{name:'历史版本'}).waitFor()
  }
  await open('configmaps')
  assert.deepEqual(fetched,[])
  await page.getByRole('button',{name:'对比上一条'}).click()
  await page.locator('.resource-history .added').filter({hasText:'change-12'}).waitFor()
  const dialog=page.getByRole('dialog',{name:'版本对比'})
  const left=await dialog.locator('.removed').filter({hasText:'change-11'}).boundingBox()
  const right=await dialog.locator('.added').filter({hasText:'change-12'}).boundingBox()
  assert.ok(left.x < right.x && left.y===right.y)
  assert.equal(await dialog.locator('.diff-row:has(.gap)').count(),2)
  const host=dialog.locator('.diff-row').filter({hasText:'host: db.dev'})
  assert.deepEqual(await host.locator('span').allTextContents(),['7','8'])
  assert.equal(await host.locator('code').count(),2)
  await dialog.getByRole('button',{name:'下一处差异'}).click()
  assert.match(await dialog.locator('.diff-row.target').textContent(),/legacy: true/)
  await dialog.getByRole('button',{name:'上一处差异'}).click()
  assert.match(await dialog.locator('.diff-row.target').textContent(),/change-12/)
  assert.ok(await dialog.locator('.history-diff').evaluate(el=>el.scrollWidth===el.clientWidth))
  await page.evaluate(()=>document.fonts.ready)
  if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/history-preview.png`})
  await page.keyboard.press('Escape')
  await dialog.waitFor({state:'hidden'})
  await open('secrets')
  assert.equal(await page.locator('.resource-history button,.resource-history pre').count(),0)
  assert.deepEqual(fetched.sort(),['11','12'])
  await open('services')
  const records=page.getByRole('table',{name:'历史版本'})
  await records.getByText('与提交值不一致').waitFor()
  await records.getByText('Alex').waitFor()
  await records.getByText('Rock 提交',{exact:true}).waitFor()
  assert.match(await records.innerText(),/argocd-controller/)
  assert.match(await records.innerText(),/targetPort/)
  await page.getByText(/RV 13 · 集群已接受，暂无对应快照/).waitFor()
  if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/history-managed.png`})
})

test('ConfigMap text is visible; only a verified Secret key can be viewed and copied',async t=>{
  const browser=await chromium.launch()
  t.after(()=>browser.close())
  const page=await browser.newPage({baseURL:'http://rock.test',viewport:{width:1440,height:900}})
  page.setDefaultTimeout(5000)
  const value='  Original value\n  next line\n'
  let count=0
  const requests=[]
  await page.addInitScript(()=>Object.defineProperty(navigator,'clipboard',{value:{writeText:async text=>{window.copied=text}}}))
  await page.route('**/*',route=>{
    const request=route.request(), path=new URL(request.url()).pathname
    const data=data=>route.fulfill({json:{data}})
    if (path==='/v1/me') return data({id:'user',native_resources:true})
    if (path==='/v1/me/teams') return data([{team_id:'test',name:'Test',role:'developer'}])
    if (path.endsWith('/resources/namespaces')) return data(['dev'])
    if (/\/(secrets|configmaps)$/.test(path)) return data({items:[{name:'db',uid:'one',created:new Date().toISOString()}]})
    if (path.endsWith('/details')) return data({resource_version:'9',type:'Opaque',data:path.includes('/secrets/') ? {username:'[redacted]',password:'[redacted]'} : {password:value}})
    if (path.endsWith('/challenge')) return data({challenge:`challenge-${++count}`,captcha_png:'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGBHG+akAAAAABJRU5ErkJggg=='})
    if (path.endsWith('/reveal')) {
      requests.push(request.postDataJSON())
      if (requests.length===1) return route.fulfill({status:422,json:{error:{message:'验证码错误'}}})
      return data({value,binary:false})
    }
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route,path)
  })
  await page.clock.install()
  const go=kind=>page.goto(`/runtime/resources?team=test&namespace=dev&kind=${kind}&resource_uid=one`)
  await go('configmaps')
  assert.equal(await page.locator('.configuration-fields pre').textContent(),value)
  await go('secrets')
  const btn=name=>page.getByRole('button',{name,exact:true})
  const shot=async name=>{if(process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/${name}.png`})}
  await btn('查看 password 的值').waitFor()
  assert.equal(count,0)
  assert.equal(await page.locator('.masked-field').count(),2)
  assert.equal(await page.locator('.configuration-fields pre').count(),0)
  await shot('masked')
  await btn('查看 password 的值').click()
  const dialog=page.getByRole('dialog',{name:'验证身份'})
  await dialog.locator('img').waitFor()
  await shot('verify')
  const submit=async()=>{
    await dialog.getByLabel('登录密码').fill('example')
    await dialog.getByLabel('图形验证码',{exact:true}).fill('12345')
    await btn('验证并查看').click()
  }
  await submit()
  await dialog.getByText('验证码错误').waitFor()
  assert.equal(await dialog.getByLabel('登录密码').inputValue(),'')
  await submit()
  await btn('复制 password 的值').click()
  assert.equal(await page.evaluate(()=>window.copied),value)
  assert.equal(await page.locator('.configuration-fields pre').textContent(),value)
  assert.equal(await btn('查看 username 的值').count(),1)
  assert.deepEqual(requests.at(-1),{key:'password',resource_version:'9',challenge:'challenge-2',captcha:'12345',password:'example'})
  await shot('unmasked')
  await page.clock.fastForward(30001)
  await btn('查看 password 的值').waitFor()
  assert.equal(await page.locator('.configuration-fields pre').count(),0)
})

test('wide workload lists keep one line and use the deployment selector and regular containers', async t => {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:'http://rock.test'})
  page.setDefaultTimeout(5000)
  const created = '2026-12-20T12:00:00Z', observed_at = '2026-12-20T12:20:00Z'
  const image = 'registry.example.com/sky/sky-api:1.8.3'
  const containers = [{name:'setup',image:'init:1',init:true},{name:'api',image},{name:'proxy',image:'proxy:1'}]
  const deployment = {name:'sky-api',uid:'d1',status:'NotReady',created,ready:2,desired:3,updated:3,available:2,containers,selector:'app=sky,tier=backend'}
  const deployments = [deployment,{...deployment,name:'rock-server',uid:'d2',status:'Ready',ready:1,desired:1,updated:1,available:1,
    containers:[{name:'server',image:'registry.example.com/rock/rock-server@sha256:'+'d'.repeat(64)}],selector:'app.kubernetes.io/component=server,app.kubernetes.io/name=rock'}]
  const pod = {name:'sky-api-6cf84b7f59-ng4wt',uid:'p1',status:'NotReady',reason:'CrashLoopBackOff',created,ready:1,desired:2,
    node:'worker-02',pod_ip:'10.42.2.18',restarts:6,containers}
  const pods = [pod,{...pod,uid:'p2',name:'rock-server-75f5546c47-5nnsn',status:'Running',reason:'',node:'worker-01',pod_ip:'10.42.0.232',ready:2,restarts:0}]
  const wide = (columns,values) => columns.split('|').map((column,i)=>({column,value:String(values[i])}))
  for (const w of deployments) {
    const regular = w.containers.filter(c=>!c.init)
    w.wide = wide('NAME|READY|UP-TO-DATE|AVAILABLE|AGE|CONTAINERS|IMAGES|SELECTOR',
      [w.name,`${w.ready}/${w.desired}`,w.updated,w.available,'20m',regular.map(c=>c.name),regular.map(c=>c.image),w.selector])
  }
  for (const p of pods) p.wide = wide('NAME|READY|STATUS|RESTARTS|AGE|IP|NODE|NOMINATED NODE|READINESS GATES',
    [p.name,`${p.ready}/${p.desired}`,p.reason||p.status,p.restarts,'20m',p.pod_ip,p.node,'<none>','<none>'])
  const serveWorkloads = route => {
    const path = new URL(route.request().url()).pathname
    const data = data => route.fulfill({json:{data}})
    if (path === '/v1/me') return data({id:'tester',display_name:'Alex Chen',native_resources:true})
    if (path === '/v1/me/teams') return data([{team_id:'a',name:'星图研发',role:'admin'}])
    if (path.endsWith('/resources/namespaces')) return data(['dev'])
    if (path.endsWith('/deployments')) return data({items:deployments,observed_at})
    if (path.endsWith('/pods')) return data({items:pods,observed_at})
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route,path)
  }
  await page.route('**/*',serveWorkloads)
  const layout = p => p.evaluate(async () => {
    await document.fonts.ready
    return ['#sidebar','.resource-nav','.resource-heading .button','.workload-wide tbody tr'].map(selector => {
      const node = document.querySelector(selector)
      const {x,y,width,height} = node.getBoundingClientRect()
      return [x,y,width,height,getComputedStyle(node).fontSize]
    })
  })
  for (const kind of ['pods','deployments']) {
    await page.goto(`/runtime/resources?team=a&kind=${kind}&namespace=dev`)
    const table = page.locator(`.list-${kind}`)
    await table.waitFor()
    await page.evaluate(() => document.fonts.ready)
    if (kind==='pods') assert.deepEqual(await table.locator('th').allTextContents(),[...pod.wide.map(c=>c.column),'LOGS'])
    if (kind==='deployments') {
      assert.deepEqual(await table.locator('th').allTextContents(),['NAME','READY','UP-TO-DATE','AVAILABLE','AGE','CONTAINERS','IMAGES','SELECTOR'])
      assert.deepEqual(await table.locator('tbody tr').first().locator('td').allTextContents(),
        ['sky-api','2/3','3','2','20m','api,proxy',image+',proxy:1',deployment.selector])
      assert.equal(await table.locator('tbody tr:last-child td:nth-child(7)').getAttribute('title'),deployments[1].containers[0].image)
    }
    for (const [width,height] of [[1920,1080],[2560,1440],[3840,2160]]) {
      await page.setViewportSize({width,height})
      const title=await page.getByRole('heading',{level:1,name:'资源管理',exact:true}).boundingBox()
      const surface=page.locator('.resource-workspace > .work-surface')
      const frame=await surface.boundingBox()
      const directory=await surface.locator('.resource-nav').boundingBox()
      const content=await surface.locator('.resource-content').boundingBox()
      assert.equal(title.x,240)
      assert.equal(title.y,88)
      assert.equal(frame.x,title.x)
      assert.equal(frame.y-title.y-title.height,16)
      assert.equal(width-frame.x-frame.width,32)
      assert.equal(directory.width,196)
      assert.equal(directory.x,frame.x+1)
      assert.equal(directory.y,frame.y+1)
      assert.equal(content.y,directory.y)
      assert.equal(content.x,directory.x+directory.width)
      assert.equal(content.x+content.width,frame.x+frame.width-1)
      const pager=await surface.locator('.resource-pager').boundingBox()
      assert.equal(Math.round(frame.y+frame.height),height-32)
      assert.equal(Math.round(pager.y+pager.height),height-32-21)
      assert.equal(await surface.locator('.resource-pager span').innerText(),'第 1–2 项，共 2 项')
      assert.equal(await table.locator('tbody td').first().evaluate(el=>getComputedStyle(el).fontSize),'13px')
      assert.ok(await page.locator('.resource-heading .button').evaluateAll(buttons=>buttons.every(el=>el.scrollWidth<=el.clientWidth)))
      const trail=await page.locator('.topbar .breadcrumb').boundingBox()
      assert.ok(trail.y>=0 && trail.y+trail.height<=64)
      assert.ok(trail.x+trail.width<=(await page.locator('#global-search').boundingBox()).x)
      if (kind==='pods' && width===1920) {
        const hidpi = await browser.newPage({viewport:{width,height},deviceScaleFactor:2})
        await hidpi.route('**/*',serveWorkloads)
        await hidpi.goto(page.url())
        await hidpi.locator('.list-pods tbody tr').first().waitFor()
        assert.equal(await hidpi.evaluate(()=>devicePixelRatio),2)
        assert.deepEqual(await layout(hidpi),await layout(page))
        await hidpi.evaluate(()=>document.documentElement.style.fontSize='20px')
        assert.equal(await hidpi.locator('.side-link').first().evaluate(el=>getComputedStyle(el).fontSize),'17.5px')
        await hidpi.close()
      }
      if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/${kind}-${width}.png`})
      const bounds = await table.evaluate(el=>({width:el.offsetWidth, viewport:el.parentElement.clientWidth,
        columns:[...el.rows[0].cells].map(c=>c.offsetWidth), heights:[...el.tBodies[0].rows].map(r=>r.offsetHeight),
        overflow:document.documentElement.scrollWidth-document.documentElement.clientWidth}))
      assert.equal(bounds.overflow,0)
      assert.ok(bounds.heights.every(h=>Math.abs(h-44)<=1),JSON.stringify(bounds))
      assert.ok(Math.abs(bounds.width-bounds.viewport)<=1,JSON.stringify(bounds))
      if (kind==='pods') assert.ok(bounds.columns[2]<160 && bounds.columns[0]>bounds.columns[2],JSON.stringify(bounds))
    }
    if (kind==='deployments') {
      await page.getByLabel('搜索资源').fill('tier=backend')
      assert.equal(await table.locator('tbody tr').count(),1)
    }
  }
})

test('standalone resource details preserve scoped lists and link controllers to container logs', async t => {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:'http://rock.test', viewport:{width:1440,height:900}})
  page.setDefaultTimeout(5000)
  const errors = [], logs = []
  page.on('pageerror', e => errors.push(e.message))
  const created = new Date(Date.now()-720000).toISOString()
  const image = 'registry.example.com/sky/sky-api:1.8.3'
  const pod = {name:'sky-api-6cf84b7f59-ng4wt',uid:'pod-1',phase:'Running',status:'NotReady',reason:'CrashLoopBackOff',created,
    owner:'ReplicaSet/sky-api-6cf84b7f59',owner_uid:'rs1',ready:0,desired:1,node:'worker-02',pod_ip:'10.42.2.18',restarts:6,containers:[
      {name:'migrate',image,init:true,ready:true,restarts:0,state:'Completed'},
      {name:'api',image,ready:false,restarts:6,state:'CrashLoopBackOff',last_reason:'Error',image_id:'sha256:observed'}]}
  const deployment = {name:'sky-api',uid:'dep-1',status:'NotReady',created,ready:2,desired:3,updated:3,available:2,
    strategy:'RollingUpdate',containers:[{name:'api',image}]}
  const items = Array.from({length:42},(_,i) => ({...deployment,name:`sky-api-${i}`,uid:`deploy-${i}`}))
  const sibling = {...pod,name:'sky-api-other-42',uid:'pod-2',owner_uid:'rs2',pod_ip:undefined}
  const unrelated = {...pod,name:'sky-api-6cf84b7f59-other',uid:'pod-3',owner_uid:'rs3'}
  items.push({...deployment,status:'Ready',ready:3})
  await page.route('**/*', route => {
    const path = new URL(route.request().url()).pathname
    const data = data => route.fulfill({json:{data}})
    if (path === '/v1/auth/session') return data({session_id:'session'})
    if (path === '/v1/me') return data({id:'tester',display_name:'Alex Chen',native_resources:true,platform_admin:true})
    if (path.endsWith('/yaml')) return data({yaml:'kind: Deployment\n# private-body'})
    if (path === '/v1/me/teams') return data([{team_id:'a',name:'星图研发',role:'admin'}])
    if (path.endsWith('/resources/namespaces')) return data(['dev','qa'])
    if (path.endsWith('/deployments')) return data({items,observed_at:new Date().toISOString()})
    if (path.endsWith('/pods')) return data({items:[pod,sibling,unrelated],observed_at:new Date().toISOString()})
    if (path.endsWith('/panorama')) return data({items:[],unavailable:[]})
    if (path.endsWith('/details')) return data({details:path.includes('/deployments/') ?
      {strategy:'RollingUpdate', max_surge:'25%', max_unavailable:'0', replicas:3, unavailable:1} :
      {qos:'Burstable',host_ip:'192.0.2.12',restart_policy:'FuturePolicy',conditions:[{type:'Ready',status:'False',reason:'ContainersNotReady'}],containers:[
        {name:'migrate',terminated:{exitCode:0}},
        {name:'api',previous:{exitCode:137},requests:{cpu:'250m'},limits:{memory:'512Mi'},probes:[{kind:'readiness',method:'HTTP',delay:0,period:10,timeout:3,failures:3}]}
      ]}})
    if (path.endsWith('/topology')) return data({nodes:[
      {kind:'deployments',uid:'deploy-38',name:'sky-api-38'},
      {kind:'replicasets',uid:'rs1',name:'sky-api-6cf84b7f59',owner_uid:'deploy-38'},
      {kind:'replicasets',uid:'rs2',name:'sky-api-other',owner_uid:'deploy-38'},
      ...[pod,sibling].map(p => ({kind:'pods',uid:p.uid,name:p.name,status:p.status,owner_uid:p.owner_uid,pod:p}))],applications:[]})
    if (path.includes('/logs/')) { logs.push(path.split('/').pop()); return data({logs:`log ${logs.at(-1)}`,truncated:false}) }
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route,path)
  })
  const shot = name => process.env.ROCK_DRILL_SCREENSHOTS && page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/${name}.png`})
  const click = name => page.getByRole('button',{name,exact:true}).click()
  await page.goto('/runtime/resources?team=a&kind=deployments&namespace=dev')
  const search = page.getByLabel('搜索资源')
  await search.fill('sky')
  await page.getByRole('button',{name:/未就绪/}).click()
  await page.getByLabel('每页条数').selectOption('10')
  assert.match(await page.locator('.resource-pager span').innerText(),/^第 1–10 项/)
  await page.getByLabel('每页条数').selectOption('20')
  await click('下一页')
  const row = page.getByRole('button',{name:'sky-api-38',exact:true})
  assert.match(await page.locator('.resource-pager span').innerText(),/^第 21–40 项/)
  await row.scrollIntoViewIfNeeded()
  const scroll = await page.evaluate(() => scrollY)
  assert.ok(scroll > 0)
  await row.click()
  await page.getByRole('table',{name:'关联 Pods'}).waitFor()
  assert.equal(await page.locator('.related-pods time').first().textContent(),'12m')
  assert.deepEqual(await page.locator('.related-pods [data-label="Pod IP"]').allTextContents(),[pod.pod_ip,'未分配'])
  assert.equal(await search.count(),0)
  assert.equal(await page.locator('table.list-deployments').count(),0)
  await page.getByText('RollingUpdate').waitFor()
  await page.getByText('25%',{exact:true}).waitFor()
  const facts = page.locator('.workload-detail .resource-facts').first()
  assert.equal(await facts.locator('dt').first().textContent(),'updatedReplicas（已更新副本）')
  for (const [width,cols] of [[1100,2],[1280,3],[1920,4],[1440,3]]) {
    await page.setViewportSize({width,height:900})
    assert.equal(await facts.evaluate(el => getComputedStyle(el).gridTemplateColumns.split(' ').length),cols)
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  }
  await shot('deployment')
  await click('YAML')
  await page.getByText(/private-body/).waitFor()
  await page.click('#account-menu-toggle')
  await page.click('#admin-entry')
  await page.waitForURL('**/admin')
  await page.click('#account-menu-toggle')
  await page.locator('#account-menu #return-workbench').waitFor()
  assert.doesNotMatch(await page.evaluate(() => sessionStorage.getItem('rock.business-return.tester')), /private-body/)
  await page.click('#return-workbench')
  await page.waitForURL('**/runtime/resources?team=a&namespace=dev&kind=deployments&resource_uid=deploy-38')
  await page.getByText(/private-body/).waitFor()
  assert.equal(await page.getByRole('button',{name:'YAML',exact:true}).getAttribute('aria-pressed'),'true')
  await page.locator('.breadcrumb').getByRole('link',{name:'Deployments',exact:true}).click()
  await row.waitFor()
  assert.equal(await search.inputValue(),'sky')
  assert.equal(await page.getByRole('button',{name:/未就绪/}).getAttribute('aria-pressed'),'true')
  assert.equal(await page.evaluate(() => scrollY),scroll)
  await row.click()
  await click('查看异常 Pod')
  await page.waitForURL(/pod_uid=pod-1/)
  await page.getByText('10.42.2.18').waitFor()
  await page.getByText('Burstable').waitFor()
  await page.getByText('ContainersNotReady').waitFor()
  assert.equal(await facts.locator('dd').first().textContent(),'Running（运行中）')
  assert.ok((await facts.locator('dd').allTextContents()).includes('CrashLoopBackOff（反复崩溃，延迟重启）'))
  assert.ok((await facts.locator('dd').allTextContents()).includes('FuturePolicy'))
  const conditions = page.locator('.condition-list')
  assert.equal(await conditions.locator('th').nth(1).textContent(),'STATUS（状态）')
  assert.deepEqual((await conditions.locator('td').allTextContents()).slice(0,3),['Ready（就绪）','False（否）','ContainersNotReady（容器未就绪）'])
  await page.getByText('250m').waitFor()
  await page.getByText('137',{exact:true}).waitFor()
  await page.getByRole('table',{name:'api 健康检查'}).waitFor()
  const detail = page.locator('.workload-detail')
  await detail.evaluate(async root => {
    await document.fonts.ready
    for (const [selector, family] of [['.resource-section-toggle','Inter'], ['dt [lang=en]','JetBrains Mono'], ['dd','JetBrains Mono'], ['.kube-value','JetBrains Mono']]) {
      const first = getComputedStyle(root.querySelector(selector)).fontFamily.split(',')[0].replaceAll('"','')
      if (first !== family || !(await document.fonts.load(`14px "${family}"`, 'Il1')).length) throw new Error(`${selector} requires ${family}`)
    }
  })
  assert.equal(await detail.evaluate(async () => (await document.fonts.load('600 14px "Rock Sans"', '状态'))[0]?.weight), '100 900')
  assert.deepEqual((await detail.locator('.probe-list td').allTextContents()).slice(2,5), ['0s','10s','3s'])
  assert.equal(await detail.locator('.resource-section-toggle:not([aria-expanded=true])').count(),0)
  const status = detail.getByRole('button',{name:/^Status（状态）/})
  await status.click()
  assert.equal(await status.getAttribute('aria-expanded'),'false')
  assert.equal(await facts.isVisible(),false)
  assert.ok(await conditions.isVisible())
  await status.press('Enter')
  assert.ok(await facts.isVisible())
  const probes = detail.getByRole('button',{name:/^Probes/})
  const container = detail.getByRole('button',{name:/^Container（容器详情）/})
  await probes.press('Space')
  await container.click()
  assert.equal(await detail.locator('.resource-limits').isVisible(),false)
  await container.click()
  assert.ok(await detail.locator('.resource-limits').isVisible())
  assert.equal(await detail.locator('.probe-list').isVisible(),false)
  await probes.click()
  assert.ok(await detail.locator('.probe-list').isVisible())
  const selectedName = detail.locator('h2 strong')
  assert.equal(await selectedName.textContent(),'api')
  assert.deepEqual(await detail.locator('h3').allTextContents(),['Resources（资源请求与限制）','Probes（健康检查）'])
  assert.deepEqual(await detail.locator('.resource-limits dt [lang=en]').allTextContents(),['requests.cpu','requests.memory','limits.cpu','limits.memory'])
  assert.equal(await detail.locator('.resource-limits > div').evaluateAll(ns => new Set(ns.map(n => n.offsetTop)).size),2)
  assert.ok(await detail.evaluate(root => {
    const size = selector => parseFloat(getComputedStyle(root.querySelector(selector)).fontSize)
    return size('h2') > size('dd') && size('dd') > size('dt') && size('dt .resource-gloss') >= 12
  }))
  await page.locator('.container-list').getByRole('button',{name:/^migrate/}).click()
  assert.equal(await selectedName.textContent(),'migrate')
  assert.equal(await detail.locator('.probe-list').count(),0)
  assert.equal(await page.locator('.container-resources dt').filter({hasText:'退出码'}).evaluate(el => el.nextElementSibling.textContent),'0')
  assert.equal(await page.getByText('250m').count(),0)
  await page.locator('.container-list').getByRole('button',{name:'api',exact:true}).click()
  const trail = page.getByRole('navigation',{name:'当前位置'})
  const parent = name => trail.getByRole('link',{name,exact:true})
  await parent('Deployments').waitFor()
  const chain = ['资源管理','Deployments','sky-api-38','Pods']
  assert.deepEqual(await trail.locator('a,span').allTextContents(),[...chain,pod.name])
  assert.deepEqual(await trail.locator('[aria-current=page]').allTextContents(),[pod.name])
  await shot('pod')
  await parent('sky-api-38').click()
  await page.waitForURL(/resource_uid=deploy-38/)
  await page.goBack()
  await parent('Deployments').click()
  await row.waitFor()
  assert.equal(await search.inputValue(),'sky')
  await page.goBack()
  await parent('Deployments').waitFor()
  assert.deepEqual(logs,[])
  await click('查看 migrate 日志')
  await page.getByText('log migrate').waitFor()
  await parent('Pods').click()
  await page.locator('.list-pods').waitFor()
  assert.deepEqual(await trail.locator('a,span').allTextContents(),chain)
  assert.equal(new URL(page.url()).searchParams.get('owner_uid'),'deploy-38')
  assert.equal(await page.locator('.list-pods tbody tr').count(),2)
  assert.deepEqual(await page.locator('.list-pods [data-label="Pod IP"]').allTextContents(),[pod.pod_ip,'未分配'])
  assert.equal(await page.getByText(unrelated.name).count(),0)
  await shot('pods')
  await click(`查看 ${pod.name} 日志`)
  await page.getByText('log api').waitFor()
  assert.deepEqual(logs,['migrate','api'])
  await parent('sky-api-38').waitFor()
  const originalViewport=page.viewportSize()
  const labels=['#account-display-name','#team-switch-name','.resource-switch-trigger[aria-current] span']
  const originalLabels=await page.evaluate(selectors=>selectors.map(selector=>document.querySelector(selector).textContent),labels)
  const setLabels=values=>page.evaluate(([selectors,values])=>selectors.forEach((s,i)=>{document.querySelector(s).textContent=values[i]}),[labels,values])
  await setLabels(['用户'.repeat(16),'研发'.repeat(16),'sky-api-'.repeat(26)])
  for(const width of [960,1201,1280,1440,1920]){
    await page.setViewportSize({width,height:900})
    assert.equal(await page.locator('#global-search').isVisible(),false)
    assert.ok(await trail.evaluate(el=>el.scrollWidth<=el.clientWidth+1),`resource trail overflow at ${width}`)
    const last=await trail.locator('.resource-switch-trigger').last().boundingBox()
    assert.ok(last.x+last.width<=(await page.locator('#account-menu').boundingBox()).x)
  }
  await page.click('#account-menu-toggle')
  await page.locator('#identity-link').click({trial:true})
  await page.click('#account-menu-toggle')
  await setLabels(originalLabels)
  await page.locator('#global-search').waitFor()
  await page.setViewportSize(originalViewport)
  await trail.getByRole('button',{name:/切换 Pod/}).click()
  await trail.getByRole('button',{name:sibling.name}).waitFor()
  assert.equal(await trail.getByText(unrelated.name).count(),0)
  await trail.getByRole('button',{name:sibling.name}).click()
  await page.waitForURL(/pod_uid=pod-2/)
  await page.getByText('log api').waitFor()
  await parent('sky-api-38').waitFor()
  await trail.getByRole('link',{name:'Pods',exact:true}).click()
  await page.locator('.list-pods').waitFor()
  assert.equal(await page.locator('.list-pods tbody tr').count(),2)
  await click('Pods')
  await page.getByText(unrelated.name).waitFor()
  await click('Deployments')
  await row.waitFor()
  await page.locator('.resource-heading select').selectOption('qa')
  await page.getByText('sky-api-0',{exact:true}).waitFor()
  assert.equal(await search.inputValue(),'')
  await click('sky-api-0')
  await page.waitForURL(/resource_uid=deploy-0/)
  await page.reload()
  await page.locator('.resource-title h2').filter({hasText:'sky-api-0'}).waitFor()
  await click('查看异常 Pod')
  await page.waitForURL(/pod_uid=pod-1/)
  await page.reload()
  await parent('Deployments').waitFor()
  assert.deepEqual(await trail.locator('a,span').allTextContents(),[...chain,pod.name])
  await parent('Pods').click()
  await page.locator('.list-pods').waitFor()
  await page.reload()
  await page.locator('.list-pods').waitFor()
  assert.equal(await page.locator('.list-pods tbody tr').count(),2)
  await trail.getByRole('button',{name:/切换 Deployment/}).click()
  await trail.getByRole('searchbox').fill('sky-api-1')
  await trail.getByRole('button',{name:'sky-api-1',exact:true}).click()
  await page.waitForURL(/owner_uid=deploy-1$/)
  await page.getByRole('alert').filter({hasText:'上级资源已变更'}).waitFor()
  assert.equal(await page.locator('.list-pods').count(),0)
  await page.goBack()
  await parent('sky-api-38').waitFor()
  await parent('资源管理').click()
  await page.waitForURL('/runtime/resources?team=a&namespace=qa&kind=overview')
  await trail.getByText('概览').waitFor()
  assert.deepEqual(errors,[])
})

test('Pod log viewer searches literal lines, exports filtered results and isolates previous logs', async t => {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:'http://rock.test', viewport:{width:1280,height:720}})
  page.setDefaultTimeout(5000)
  const reads = [], errors = []
  page.on('pageerror',e => errors.push(e.message))
  const lines = Array.from({length:64},(_,i) => `2026-12-23T10:01:${String(i%60).padStart(2,'0')}.432Z ` +
    (i===5 || i===58 ? `ERROR database connection [db.*] failed request=${i}` : i===59 ? '    at connect (db.go:123)' :
      i%7 ? `INFO  GET /v1/projects HTTP/1.1 200 request=${i}` : 'WARN  upstream timeout, retrying'))
  await page.route('**/*',route => {
    const {pathname:path,searchParams} = new URL(route.request().url())
    const data = data => route.fulfill({json:{data}})
    if (path === '/v1/me') return data({id:'tester',display_name:'Test',native_resources:true})
    if (path === '/v1/me/teams') return data([{team_id:'a',name:'Rock',role:'viewer'}])
    if (path.endsWith('/resources/namespaces')) return data(['dev'])
    if (path.endsWith('/pods')) return data({items:[{name:'sky-api',uid:'pod',status:'Running',created:new Date().toISOString(),
      containers:[{name:'app',image:'app:1',restarts:1},{name:'sidecar',image:'proxy:1',restarts:0}]}]})
    if (path.includes('/logs/')) {
      reads.push(Object.fromEntries(searchParams))
      assert.equal(route.request().headers().accept,searchParams.has('previous') ? 'application/json' : 'text/event-stream')
      if (searchParams.get('tailLines')==='5000') {
        const frames = [Array.from({length:5000},(_,i)=>`INFO original-${i}`).join('\n'),'INFO newest']
        return route.fulfill({contentType:'text/event-stream',body:frames.map(logs=>`data: ${JSON.stringify({logs,truncated:false})}\n\n`).join('')})
      }
      if (path.endsWith('/sidecar')) return data({logs:'proxy started',truncated:false})
      return data({logs:searchParams.has('previous') ? 'ERROR previous instance' : lines.join('\n'),truncated:searchParams.has('previous')})
    }
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route,path)
  })
  await page.clock.install()
  await page.goto('/runtime/resources?team=a&kind=pods&namespace=dev')
  const label = name => page.getByLabel(name,{exact:true})
  await label('查看 sky-api 日志').click()
  await page.locator('.log-row').first().waitFor()
  assert.deepEqual(reads[0],{tailLines:'200'})
  assert.equal(await label('日志时间范围').inputValue(),'0')
  assert.equal(await label('日志行数').inputValue(),'200')
  assert.deepEqual(await label('日志行数').locator('option').evaluateAll(options=>options.map(o=>o.value)),['200','500','1000','2000','5000'])
  assert.equal(await label('跟随日志').count(),0)
  assert.deepEqual(await page.locator('.breadcrumb :is(a,span)').allTextContents(),['资源管理','Pods','sky-api'])
  await label('搜索日志').fill('[db.*]')
  assert.equal(await page.locator('.log-row mark').count(),2)
  assert.equal(await page.locator('.log-row.found').getAttribute('data-line'),'6')
  await label('下一个匹配行').click()
  assert.equal(await page.locator('.log-row.found').getAttribute('data-line'),'59')
  await Promise.all([page.waitForResponse(r=>r.url().includes('/logs/app')),page.clock.fastForward(5100)])
  assert.equal(reads.length,2)
  if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/search.png`})
  await label('只显示匹配行').click()
  assert.equal(await page.locator('.log-row').count(),2)
  const [download] = await Promise.all([page.waitForEvent('download'),label('下载显示的日志').click()])
  assert.equal(require('node:fs').readFileSync(await download.path(),'utf8'), [lines[5],lines[58],''].join('\n'))
  await label('搜索日志').fill('')
  await label('日志级别').selectOption('WARN')
  assert.equal(await page.locator('.log-row').count(),10)
  await label('显示时间戳').click()
  assert.equal(await page.locator('.log-row time').count(),0)
  await label('日志级别').selectOption('')
  await label('日志时间范围').selectOption({label:'最近 1h'})
  await label('日志行数').selectOption({label:'末 1000 行'})
  await label('容器实例').selectOption({label:'上一次实例'})
  await page.getByText('ERROR previous instance').waitFor()
  assert.deepEqual(reads.at(-1),{sinceSeconds:'3600',tailLines:'1000',previous:'true'})
  const count = reads.length
  await page.clock.fastForward(10000)
  assert.equal(reads.length,count)
  await label('日志时间范围').selectOption({label:'不限时间'})
  await page.getByText('ERROR previous instance').waitFor()
  assert.deepEqual(reads.at(-1),{tailLines:'1000',previous:'true'})
  await label('日志容器').selectOption('sidecar')
  await page.getByText('proxy started').waitFor()
  assert.equal(reads.at(-1).previous,undefined)
  assert.equal(await page.getByText('ERROR previous instance').count(),0)
  await label('日志行数').selectOption('5000')
  await page.getByText('INFO newest',{exact:true}).waitFor()
  assert.equal(await page.locator('.log-row').count(),5000)
  assert.equal(await page.locator('.log-row').first().textContent(),'INFO original-1')
  await label('跳到首行').click()
  await page.getByText(/如需更早的日志，请联系运维人员/).waitFor()
  assert.equal(await label('日志内容').evaluate(el=>el.scrollTop),0)
  assert.deepEqual(errors,[])
})

test('native workspace uses scoped lists, event UIDs and observed delivery links', async t => {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:'http://rock.test'})
  const errors = [], reads = []
  page.setDefaultTimeout(5000)
  page.on('pageerror', err => errors.push(err.message))
  const teams = [{team_id:'a', name:'A', role:'admin'}, {team_id:'b', name:'B', role:'viewer'}]
  const at = '2026-12-23T00:00:00Z'
  const pod = {name:'api-7d8', uid:'current', status:'Running', created:at, ready:1, desired:1, restarts:0,
    containers:[{name:'api', image:'local/api:test', image_id:'observed-image', ready:true, restarts:0}]}
  const events = ['current','old'].map((uid, i) => ({uid:'event-'+i, object:{uid, kind:'pods', name:pod.name},
    at, count:1, type:i ? 'Warning' : 'Normal', reason:i ? 'BackOff' : 'Started'}))
  for (const e of events) e.wide = [
    {column:'TYPE',value:e.type},{column:'REASON',value:e.reason},{column:'OBJECT',value:`Pod/${pod.name}`},
    {column:'SOURCE',value:`kubelet, worker-${e.object.uid}`},{column:'MESSAGE',value:'<b>event</b> '+ 'message '.repeat(40) + e.uid},
  ]
  let release, denied = false, topology = 0, grants = ['dev','qa']
  let logs = null
  const delay = new Promise(resolve => {release = resolve})
  await page.route('**/*', async route => {
    const {pathname:path,search} = new URL(route.request().url())
    const data = data => route.fulfill({json:{data}})
    if (path === '/v1/me') return data({id:'tester',display_name:'Test',headlamp:true})
    if (path === '/v1/me/teams') return data(teams)
    if (!path.includes('/resources/')) return path.startsWith('/v1/') || path.endsWith('z') ? data([]) : assets(route, path)
    const [,team,ns,kind] = path.match(/^\/v1\/teams\/(.)\/resources\/namespaces(?:\/([^/]+)\/(.+))?$/)
    assert.equal(search, kind?.includes('/logs/') ? '?tailLines=200' : '')
    assert.equal(route.request().headers()['x-active-team-id'], team)
    if (!ns) return data(team === 'a' ? grants : [])
    reads.push(`${ns}/${kind}`)
    if (kind === 'panorama') return data({observed_at:at,unavailable:['secrets'],items:ns === 'qa' ? [] : [
      {kind:'deployments',uid:'deploy',name:'api',status:'NotReady'},
      {kind:'replicasets',uid:'rs',name:'api-owner',owner_uid:'deploy',status:'NotReady'},
      {kind:'replicasets',uid:'old',name:'api-old',owner_uid:'deploy',status:'Idle'},
      {kind:'deployments',uid:'paused',name:'paused',status:'Idle'},
      {...pod,kind:'pods',owner_uid:'rs',targets:['vol'],restarts:2},
      {kind:'persistentvolumeclaims',uid:'vol',name:'data',status:'Bound'},
      {kind:'services',uid:'svc',name:'api-service',targets:['current']},
      {kind:'ingresses',uid:'route',name:'public',targets:['svc']},
      {kind:'jobs',uid:'job',name:'nightly',status:'Complete'},
    ]})
    if (kind === 'pods/api-7d8/current/logs/api') {
      if (logs === null) return route.fulfill({status:403,json:{error:{message:'请检查 get pods/log 权限'}}})
      return data({logs, truncated:false})
    }
    if (kind === 'jobs') await delay
    if (kind === 'secrets' || (denied && kind.endsWith('/topology'))) {
      return route.fulfill({status:403,json:{error:{message:'访问已拒绝'}}})
    }
    if (kind.endsWith('/topology')) {
      topology++
      return data({nodes:[{kind:'replicasets',uid:'rs',name:'api-owner'}],applications:[
        {application:'App',application_id:'app',binding_id:'bind',version:'R1',component:'api',release_id:'r1'},
        {application:'App2',application_id:'app2',binding_id:'bind2'}]})
    }
    return data({items:kind === 'events' ? events : kind === 'pods' ? [pod] : [], observed_at:at})
  })
  const select = kind => page.locator(`[data-kind="${kind}"]`).click()
  await page.clock.install()
  await page.goto('/runtime/resources?team=a')
  await page.getByText(pod.name).waitFor()
  assert.deepEqual(reads, ['dev/pods'])
  assert.deepEqual(await page.locator('.resource-nav h2').allTextContents(), ['工作负载','网络','配置','存储','诊断'])
  assert.deepEqual(await page.locator('.resource-nav button').evaluateAll(nodes => nodes.map(n => n.ariaLabel)),
    ['概览','资源全景图','Pods','Deployments','StatefulSets','DaemonSets','Jobs','CronJobs','Services','Ingresses','ConfigMaps','Secrets','PersistentVolumeClaims','Events'])
  for (const [width,height] of [[1920,1080],[2560,1440],[3840,2160]]) {
    await page.setViewportSize({width,height})
    for (const expanded of [true,false]) {
      assert.equal(await page.getAttribute('#nav-collapse','aria-expanded'), String(expanded))
      assert.ok(await page.evaluate(() => {
        const rect = sel => document.querySelector(sel).getBoundingClientRect()
        return rect('#sidebar').right <= rect('.resource-nav').left && rect('.resource-nav').right <= rect('.resource-content').left &&
          rect('[data-kind="events"]').bottom <= innerHeight && document.documentElement.scrollWidth <= document.documentElement.clientWidth
      }), `${width} / ${expanded}`)
      await page.click('#nav-collapse')
    }
  }
  await page.setViewportSize({width:1366,height:768})
  const shot = name => process.env.ROCK_DRILL_SCREENSHOTS && page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/${name}.png`})
  await select('overview')
  await page.locator('.namespace-notice').getByText(/Secret/).waitFor()
  await page.locator('.namespace-signals').getByText(pod.name).waitFor()
  await shot('overview')
  await select('panorama')
  const graph = page.locator('.map-viewport')
  await graph.waitFor()
  assert.equal(await graph.locator('polyline').count(),5)
  assert.equal(await graph.locator('button').count(),6)
  await page.locator('.map-isolated').getByText('nightly').waitFor()
  const showIdle = page.getByRole('checkbox',{name:'显示 Idle（2）'})
  assert.equal(await page.locator('.map-node').getByText('Idle').count(),0)
  await showIdle.check()
  assert.equal(await graph.locator('polyline').count(),6)
  await graph.getByText('api-old').waitFor()
  await page.locator('.map-isolated').getByText('paused').waitFor()
  await showIdle.uncheck()
  assert.equal(await graph.locator('polyline').count(),5)
  assert.equal(await page.locator('.map-node').getByText('Idle').count(),0)
  await page.waitForFunction(() => {const el = document.querySelector('.map-viewport'); return el.scrollWidth<=el.clientWidth})
  const zoom = page.getByLabel('重置缩放')
  const percent = parseInt(await zoom.innerText())
  await shot('map')
  await page.getByLabel('放大',{exact:true}).click()
  assert.equal(parseInt(await zoom.innerText()),percent+10)
  await page.getByLabel('搜索全景图').fill('api-7d8')
  assert.equal(await graph.locator('polyline').count(),3)
  await graph.getByText(pod.name).click()
  await page.waitForURL(/pod_uid=current/)
  await page.locator('.workload-detail').waitFor()
  await select('panorama')
  await page.locator('.resource-heading select').selectOption('qa')
  await page.getByText('当前没有可见资源。').waitFor()
  assert.equal(await graph.count(),0)
  await page.locator('.resource-heading select').selectOption('dev')
  await graph.waitFor()
  await select('secrets')
  await page.getByText('访问已拒绝').waitFor()
  await select('jobs')
  await page.waitForURL(/kind=jobs/)
  await select('events')
  await page.getByText('Started').waitFor()
  release()
  await page.getByLabel('搜索事件').fill('worker-current')
  const message = page.locator('.event-message summary')
  assert.equal(await message.count(),1)
  assert.equal(await message.locator('b').count(),0)
  const collapsed = (await message.boundingBox()).height
  await message.click()
  assert.ok((await message.boundingBox()).height>collapsed)
  await page.getByLabel('搜索事件').fill('event-1')
  assert.equal(await page.locator('.list-events tbody tr').count(),1)
  await page.getByLabel('事件类型').selectOption('Warning')
  await page.getByLabel('搜索事件').fill('backoff')
  await page.getByText(pod.name).click()
  await page.getByText(/已删除或重建/).waitFor()
  assert.equal(await page.locator('.workload-detail').count(), 0)
  await page.goBack()
  await page.getByText('Started').waitFor()
  await page.getByLabel('事件类型').selectOption('Normal')
  await page.getByText(pod.name).click()
  await page.getByText('observed-image').waitFor()
  assert.equal(topology, 0)
  await page.getByText('查看关联应用').click()
  await page.getByText('版本 R1').waitFor()
  assert.equal(await page.locator('.resource-binding').count(), 2)
  assert.deepEqual(await page.locator('.resource-binding').first().locator('a').evaluateAll(nodes => nodes.map(a => a.getAttribute('href'))),
    ['/applications?team=a&releases=app','/runtime?team=a&binding=bind'])
  await page.getByText('拓扑',{exact:true}).click()
  await page.getByText('ReplicaSet',{exact:true}).waitFor()
  assert.equal(topology, 1)
  await page.locator('.workload-detail').getByText('详情',{exact:true}).click()
  denied = true
  await page.getByLabel('刷新交付关联').click()
  await page.getByText(/交付关联查询失败/).waitFor()
  assert.equal(await page.locator('.resource-binding').count(), 0)
  await page.getByRole('button', {name:'日志',exact:true}).click()
  await page.getByText(/请检查 get pods\/log 权限/).waitFor()
  logs = ''
  await page.getByRole('button', {name:'重试',exact:true}).click()
  await page.getByText('当前容器没有日志输出。',{exact:true}).waitFor()
  logs = 'api ready'
  await page.getByLabel('刷新日志').click()
  await page.getByText('api ready').waitFor()
  const countLogs = () => reads.filter(r => r.endsWith('/logs/api')).length
  const pre = page.getByLabel('日志内容')
  logs = 'x'.repeat(1200) + '\n' + Array.from({length:130}, (_,i) => `2026-12-23T10:01:30Z INFO request_id=${i} GET /runtime/resources HTTP 200`).join('\n')
  await page.clock.fastForward(5100)
  await pre.filter({hasText:'request_id=129'}).waitFor()
  assert.ok(await pre.evaluate(el => el.clientHeight>360 && el.scrollWidth===el.clientWidth && el.scrollTop>0))
  await page.getByLabel('跳到首行').click()
  await page.getByText('阅读中').waitFor()
  const paused = countLogs()
  logs = 'new lines while reading'
  await page.clock.fastForward(5500)
  const resume = page.getByRole('button',{name:'有新日志，直达最新'})
  await resume.waitFor()
  assert.equal(countLogs(),paused+1)
  assert.equal(await pre.getByText(logs).count(),0)
  await page.getByLabel('自动换行').click()
  assert.ok(await pre.evaluate(el => el.scrollWidth>el.clientWidth && el.scrollTop===0))
  await page.getByLabel('放大日志').click()
  await page.getByRole('dialog',{name:'Pod 日志'}).waitFor()
  assert.ok(await pre.evaluate(el => el.clientHeight>innerHeight*0.72 && el.scrollTop===0))
  const initialViewport = page.viewportSize()
  for (const width of [1920,2560,3840]) {
    const height = width*9/16
    await page.setViewportSize({width,height})
    const dialog = await page.locator('.log-dialog').boundingBox()
    assert.ok(Math.abs(dialog.width-width*0.98)<1 && Math.abs(dialog.height-height*0.98)<1)
    assert.ok(dialog.x>0 && dialog.y>0 && dialog.x+dialog.width<width && dialog.y+dialog.height<height)
  }
  await page.setViewportSize(initialViewport)
  await resume.click()
  await pre.filter({hasText:logs}).waitFor()
  await shot('logs')
  await page.keyboard.press('Escape')
  await page.locator('.log-dialog').waitFor({state:'hidden'})
  logs = 'latest line'
  await page.clock.fastForward(5500)
  await pre.filter({hasText:logs}).waitFor()
  assert.equal(countLogs(),paused+2)
  const visibility = hidden => page.evaluate(value => {
    Object.defineProperty(document,'hidden',{configurable:true,value})
    document.dispatchEvent(new Event('visibilitychange'))
  },hidden)
  await visibility(true)
  await page.clock.fastForward(5500)
  assert.equal(countLogs(),paused+2)
  logs = null
  await visibility(false)
  await page.clock.fastForward(5500)
  await page.getByText(/请检查 get pods\/log 权限/).waitFor()
  assert.equal(await pre.count(),0)
  await page.clock.fastForward(5500)
  assert.equal(countLogs(),paused+3)
  logs = 'restored'
  await page.getByRole('button',{name:'重试',exact:true}).click()
  await pre.filter({hasText:logs}).waitFor()
  await select('events')
  await page.getByText('Started').waitFor()
  await page.clock.fastForward(5500)
  assert.equal(countLogs(),paused+4)
  await page.locator('.resource-heading select').selectOption('qa')
  await page.waitForURL(/namespace=qa&kind=events/)
  await page.getByText('Started').waitFor()
  assert.equal(reads.at(-1), 'qa/events')
  grants = ['dev']
  await page.getByLabel('刷新资源管理').click()
  await page.getByText(/目标 Namespace 未授权/).waitFor()
  assert.equal(await page.locator('table').count(), 0)
  await page.click('#team-switch-trigger')
  const selected = page.locator('#team-switch-list [aria-selected=true]')
  assert.equal(await selected.getAttribute('data-team-option'), 'a')
  assert.equal(await selected.locator('svg, .team-option-check').count(), 0)
  assert.notEqual(await selected.evaluate(n => getComputedStyle(n).backgroundColor),
    await page.locator('[data-team-option="b"]').evaluate(n => getComputedStyle(n).backgroundColor))
  await page.click('[data-team-option="b"]')
  await page.locator('.resource-grants').waitFor()
  assert.equal(new URL(page.url()).search, '')
  assert.equal(await page.locator('table').count(), 0)
  assert.deepEqual(errors, [])
})

test('resource navigation, retry, safe restoration and registration', async t => {
  const requests = [], errors = []
  let status = 503, signedIn = false
  const me = {id:'demo', display_name:'Test', email:'test@example.invalid'}
  const teams = [{team_id:'a', name:'A', role:'admin'}, {team_id:'b', name:'B', role:'viewer'}]
  const server = createServer((req, res) => {
    requests.push(req.url)
    if (status === 401) signedIn = false
    res.writeHead(status, {'Content-Type':'text/html'}).end('<main>Fixture</main>')
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => server.close())
  const base = `http://127.0.0.1:${server.address().port}`
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:base, viewport:{width:1280, height:720}})
  page.setDefaultTimeout(5000)
  page.on('pageerror', e => errors.push(e.message))
  await page.route('**/*', route => {
    const {origin, pathname:path} = new URL(route.request().url())
    if (origin !== base) { errors.push('unexpected origin'); return route.abort() }
    if (path.startsWith('/headlamp/')) return route.continue()
    const data = (data, status = 200) => route.fulfill({status, json:{data}})
    if (path === '/v1/auth/session') return data({session_id:'demo'}, signedIn ? 200 : 401)
    if (path === '/v1/auth/logout') { signedIn = false; return data({}) }
    if (path === '/v1/me') return data(me, signedIn ? 200 : 401)
    if (path === '/v1/me/teams') return data(teams)
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route, path)
  })

  await page.goto('/register')
  await page.waitForURL(base + '/login')
  await page.waitForLoadState('networkidle')
  assert.equal(await page.locator('[href="/register"]').count(), 0)
  await page.reload()
  await page.locator('#login-form').waitFor()
  assert.equal(await page.locator('#register-form,[href="/register"]').count(), 0)

  signedIn = true
  me.native_resources = true
  // A stale session flag must not restore the retired entry or its proxy.
  me.headlamp = true
  for (const path of ['/workbench','/projects']) {
    await page.goto(path)
    await page.locator('#account-display-name').filter({hasText:me.display_name}).waitFor()
    assert.equal(await page.locator('[href="/runtime/headlamp"]').count(),0)
    await page.getByRole('link',{name:'资源管理'}).click()
    await page.locator('[data-page="/runtime/resources"]').waitFor()
  }
  assert.deepEqual(requests, [])
  await page.setViewportSize({width:390,height:844})
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  await page.click('#account-menu-toggle')
  await page.click('#logout-button')
  await page.waitForURL(base + '/login')
  assert.equal(signedIn, false)
  assert.deepEqual(errors, [])
})
