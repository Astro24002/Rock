// Uses the existing console build and the legacy shell directly. All API traffic is intercepted.
const {test} = require('node:test')
const assert = require('node:assert/strict')
const {chromium} = require(process.env.ROCK_PLAYWRIGHT_MODULE || 'playwright')
const routes = require('./dist/routes.json')

function assets(route, path) {
  const entry = routes.find(p => p.path === path)?.entry
  const file = {identity:'/index.html', console:'/console.html', legacy:'/index.html'}[entry] || path
  const dir = entry === 'console' || entry === 'identity' || path.startsWith('/assets/')
    ? '/dist' : '/../backend/internal/controlplane/web/assets'
  return route.fulfill({path:__dirname + dir + file, headers:{'Content-Security-Policy':"default-src 'self'; img-src 'self' data:"}})
}

const id = n => '00000000-0000-4000-8000-' + String(n).padStart(12,'0')
const actor = id(1), alpha = id(2), beta = id(3), dev = id(4), qa = id(5)
const teams = [
  {id:alpha, name:'Alpha', slug:'alpha', status:'active', version:1},
  {id:beta, name:'Beta', slug:'beta', status:'active', version:1},
]
const builtin = {id:dev, name:'开发', slug:'dev', scope:'global', builtin:true, version:1}
const custom = {id:qa, name:'验收', slug:'qa', scope:'teams', team_ids:[], version:4}
const admin = '/v1/admin', team = '/v1/teams/' + alpha
const typesURL = admin + '/environment-types'
const button = (root,name) => root.getByRole('button',{name,exact:true})
const row = (root,text) => root.locator('tbody tr').filter({hasText:text})
const dialog = page => page.getByRole('dialog')

async function fixture(t, {platform = true, role = 'admin', width = 1440} = {}) {
  const browser = await chromium.launch()
  const errors = [], reads = [], writes = [], keys = new Set()
  t.after(async () => {
    await browser.close()
    assert.deepEqual(errors,[])
  })
  const page = await browser.newPage({baseURL:'http://rock.test',viewport:{width,height:900},timezoneId:'Asia/Shanghai'})
  page.setDefaultTimeout(5000)
  page.on('pageerror',error => errors.push(error.stack))
  const handlers = new Map()
  const on = (method,path,handler) => handlers.set(method + ' ' + path,handler)
  const get = (path,fn) => on('GET',path,() => ({data:fn()}))
  get('/v1/auth/session',() => ({session_id:'session'}))
  get('/v1/me',() => ({id:actor,display_name:'测试管理员',platform_admin:platform}))
  get('/v1/me/teams',() => teams.map(t => ({team_id:t.id,name:t.name,role,is_default:t.id === alpha})))
  get(admin + '/teams',() => teams)
  get(admin + '/users',() => ({items:[],has_more:false}))
  for (const team of teams) {
    get(admin + '/teams/' + team.id + '/resources',() => ({counts:{},version:team.version}))
    get(admin + '/settings/project-quotas/' + team.id,() => ({total_limit:20,daily_limit:3,monthly_limit:20}))
  }
  await page.route('**/*',async route => {
    const req = route.request(), method = req.method()
    const {pathname:path,searchParams} = new URL(req.url())
    if (!path.startsWith('/v1/') && !path.endsWith('z')) return assets(route,path)
    const headers = req.headers(), query = Object.fromEntries(searchParams)
    const key = method + ' ' + path
    const handler = handlers.get(key)
    try {
      if (handler) assert.equal(headers['x-active-team-id'],path.match(/^\/v1\/teams\/([^/]+)/)?.[1],key)
      if (method === 'GET') reads.push({path,query})
      else {
        assert.ok(handler,'Unexpected write: ' + key)
        assert.equal(headers['x-rock-csrf'],'1',key)
        const token = headers['idempotency-key']
        assert.ok(token && !keys.has(token),'Missing or repeated idempotency key: ' + key)
        keys.add(token)
        writes.push([method,path,req.postDataJSON()])
      }
      const {status = 200, data, error} = handler ? await handler(query) : {data:[]}
      await route.fulfill({status,json:error ? {error:{message:error}} : {data}})
    } catch (err) {
      errors.push(err.message)
      await route.abort()
    }
  })
  return {page,reads,writes,on,get}
}

test('platform account creation defaults to email and reset requires explicit confirmation', async t => {
  const {page,writes,on,get} = await fixture(t)
  const path = admin + '/users/' + id(8)
  const email = 'Ada.Lee@example.com'
  on('POST',admin+'/users',()=>({data:{user_id:id(8)}}))
  get(path,()=>({id:id(8),email,display_name:'Ada.Lee',version:4,status:'active',teams:[],logins:[],events:[]}))
  on('POST',path+'/reset-password',()=>({data:{version:5}}))
  await page.goto('/admin/users')
  await page.click('#open-create-account')
  assert.equal(await page.evaluate(()=>document.activeElement.id),'account-email')
  assert.equal(await dialog(page).locator('input[type=password], [name=resource_username]').count(),0)
  await page.fill('#account-email',email)
  assert.equal(await page.locator('#account-name').getAttribute('placeholder'),'Ada.Lee')
  await page.click('#create-account')
  await dialog(page).waitFor({state:'hidden'})
  assert.deepEqual(writes,[['POST',admin+'/users',{email}]])
  await page.goto('/admin/users/detail?id='+id(8))
  await page.click('#account-open-reset')
  assert.ok((await dialog(page).innerText()).includes(email))
  assert.equal(await dialog(page).locator('input').count(),0)
  assert.equal(await page.evaluate(()=>document.activeElement.id),'account-reset-cancel')
  await page.keyboard.press('Enter')
  await dialog(page).waitFor({state:'hidden'})
  assert.equal(writes.length,1)
  await page.click('#account-open-reset')
  await button(dialog(page),'确认重置').click()
  await dialog(page).waitFor({state:'hidden'})
  assert.deepEqual(writes[1],['POST',path+'/reset-password',{expected_version:4,confirm:true}])
})

test('team slug follows legal names until overridden and never truncates the suggestion', async t => {
  const {page,writes,on} = await fixture(t)
  on('POST','/v1/teams',()=>({data:{}}))
  await page.goto('/admin/teams')
  await page.click('#open-create-team')
  const name = page.locator('#account-team-name'), slug = page.locator('#account-team-slug')
  assert.equal(await page.evaluate(()=>document.activeElement.id),'account-team-name')
  await name.fill('Team-12345678901')
  assert.equal(await slug.inputValue(),'team-12345678901')
  await name.fill('Team-123456789012')
  assert.equal(await slug.inputValue(),'')
  assert.equal(await slug.evaluate(el=>el.checkValidity()),false)
  await name.fill('研发组')
  assert.equal(await slug.inputValue(),'')
  await slug.fill('dev_1')
  assert.equal(await slug.evaluate(el=>el.checkValidity()),false)
  await slug.fill('dev-1')
  await name.fill('A.B')
  assert.equal(await name.evaluate(el=>el.checkValidity()),false)
  await name.fill('Team-B')
  assert.equal(await slug.inputValue(),'dev-1')
  await page.click('#create-account-team')
  await dialog(page).waitFor({state:'hidden'})
  assert.deepEqual(writes[0],['POST','/v1/teams',{name:'Team-B',slug:'dev-1',note:''}])
  await page.click('#open-create-team')
  await name.fill('New-Team')
  assert.equal(await slug.inputValue(),'new-team')
})

test('platform environment types: scope, immutable slug, versioned edit and deletion guards', async t => {
  const {page,writes,on,get} = await fixture(t)
  const types = [builtin,{...custom,in_use:true}]
  const extra = {name:'集成',slug:'integration',note:'验证',scope:'teams',team_ids:[alpha]}
  const edit = {name:'集成测试',note:'验证',scope:'global',team_ids:[],expected_version:1}
  const url = typesURL + '/' + id(6)
  get(typesURL,() => ({types}))
  on('POST',typesURL,() => {
    types.push({...extra,id:id(6),version:1})
    return {status:201,data:{id:id(6)}}
  })
  on('PATCH',url,() => {
    Object.assign(types[2],edit,{version:2})
    return {data:{id:id(6)}}
  })
  on('DELETE',url,() => {
    types.pop()
    return {data:{id:id(6)}}
  })
  await page.goto('/admin/environment-types')
  const table = page.locator('#environment-types')
  for (const name of ['开发','验收']) assert.ok(await button(row(table,name),'删除').isDisabled())
  await page.click('#type-add')
  const form = dialog(page)
  await form.getByLabel('类型名称').fill(' 集成 ')
  await form.getByLabel('类型标识').fill('integration')
  await form.getByLabel('备注').fill(' 验证 ')
  await form.getByLabel(/Alpha/).check()
  await button(form,'保存').click()
  const added = row(table,'integration')
  await added.getByText('Alpha').waitFor()
  await button(added,'编辑').click()
  assert.equal(await form.getByLabel('类型标识').isEditable(),false)
  await form.getByLabel('类型名称').fill(edit.name)
  await form.getByLabel('可用范围').selectOption('global')
  assert.ok(await form.getByLabel(/Alpha/).isHidden())
  await button(form,'保存').click()
  await added.getByText('所有团队').waitFor()
  await button(added,'删除').click()
  await button(form,'确认删除').click()
  await added.waitFor({state:'detached'})
  assert.deepEqual(writes,[['POST',typesURL,extra],['PATCH',url,edit],['DELETE',url,{expected_version:2}]])
})

test('team detail grants only explicit types and creates a type for the selected team atomically', async t => {
  const {page,reads,writes,get,on} = await fixture(t)
  const types = [builtin,{...custom}]
  const grant = admin + '/teams/' + alpha + '/environment-types'
  const extra = {name:'演练',slug:'drill',scope:'teams',team_ids:[alpha],note:''}
  get(typesURL,() => ({types}))
  on('PUT',grant,() => {
    types[1].team_ids = [alpha]
    return {data:{id:alpha}}
  })
  on('POST',typesURL,() => {
    types.push({...extra,id:id(6),version:1})
    return {status:201,data:{id:id(6)}}
  })
  await page.goto('/admin/teams')
  await page.click('[data-manage-team="' + alpha + '"]')
  const section = page.locator('#team-env-types'), form = dialog(page)
  await section.getByText('全局可用：开发').waitFor()
  await button(section,'选择环境类型').click()
  assert.equal(await form.getByRole('checkbox').count(),1)
  await form.getByLabel(/验收/).check()
  await button(form,'保存').click()
  await section.getByText('单独授权：验收').waitFor()
  await button(section,'新增并授权').click()
  await form.getByText('仅授权给 Alpha').waitFor()
  assert.equal(await form.getByRole('checkbox').count(),0)
  await form.getByLabel('类型名称').fill(extra.name)
  await form.getByLabel('类型标识').fill(extra.slug)
  await button(form,'保存').click()
  await section.getByText('单独授权：验收、演练').waitFor()
  assert.deepEqual(writes,[['PUT',grant,{type_ids:[qa]}],['POST',typesURL,extra]])
  await page.click('#close-team-detail')
  await page.click('[data-manage-team="' + beta + '"]')
  await section.getByText('单独授权：无').waitFor()
  get(admin + '/audit',() => ({items:[]}))
  await page.locator('.audit-history').click()
  await page.locator('#platform-audit').getByText('没有符合条件的记录。').waitFor()
  assert.deepEqual(reads.find(r => r.path === admin + '/audit').query,{team_id:beta})
})

test('team admin creates a generated namespace, retires the environment and leaves reclamation to the platform', async t => {
  const {page,reads,writes,get,on} = await fixture(t,{platform:false})
  const name = 'alpha-qa', url = team + '/delivery/environments'
  const env = {id:id(7),name,type_id:qa,status:'active',version:7,note:'仅用于验收',access_level:'direct'}
  let active = false, pending = false
  get(team + '/delivery',() => ({
    environments:active ? [env] : [],
    targets:active ? [{environment_id:env.id,namespace:name}] : [],
  }))
  get(team + '/environment-types',() => ({types:[
    {...builtin,occupied:true,namespace:'alpha-dev'},
    {...custom,occupied:active,namespace:name},
  ]}))
  on('POST',url,() => {
    if (pending) return {status:409,error:'环境创建异常：命名空间已存在，请联系平台管理员'}
    active = true
    return {status:201,data:{id:env.id,operation_id:id(8),status:'active'}}
  })
  on('DELETE',url + '/' + env.id,() => {
    active = false
    pending = true
    return {data:{id:env.id,operation_id:id(9),status:'pending'}}
  })
  await page.goto('/team/environments?team=' + alpha)
  const list = page.locator('#delivery-env-list'), form = dialog(page)
  const add = page.locator('#delivery-env-add')
  await add.click()
  assert.ok(await form.locator('option[value="' + dev + '"]').evaluate(option => option.disabled))
  const submit = form.locator('[type=submit]')
  assert.ok(await submit.isDisabled())
  await form.getByLabel('环境类型').selectOption(qa)
  const ns = form.getByLabel('Namespace')
  assert.equal(await ns.inputValue(),name)
  assert.equal(await ns.isEditable(),false)
  await form.getByLabel('备注').fill('  ' + env.note + '  ')
  await submit.click()
  await list.getByText('Namespace · ' + name).waitFor()
  await list.getByText(env.note).waitFor()
  assert.ok(await add.isDisabled())
  await button(list,'删除').click()
  const confirm = form.getByLabel(/输入环境名称/)
  await confirm.fill('alpha-dev')
  assert.ok(await submit.isDisabled())
  await confirm.fill(name)
  await submit.click()
  await list.getByText('暂无环境').waitFor()
  await page.locator('#delivery-env-status').filter({hasText:'Namespace 保留在平台资源回收站'}).waitFor()
  // Logical deletion frees the type but the original Namespace can still exist.
  await add.click()
  await form.getByLabel('环境类型').selectOption(qa)
  await submit.click()
  await page.locator('#delivery-env-status').filter({hasText:'命名空间已存在'}).waitFor()
  await list.getByText('暂无环境').waitFor()
  assert.deepEqual(writes,[
    ['POST',url,{type_id:qa,note:env.note}],
    ['DELETE',url + '/' + env.id,{expected_version:env.version,confirm_name:name}],
    ['POST',url,{type_id:qa,note:''}],
  ])
  assert.ok(!reads.some(r => r.path.startsWith(admin + '/')))
})

test('platform admin with only viewer membership cannot open team environments or team audit', async t => {
  const {page,reads,writes} = await fixture(t,{role:'viewer'})
  for (const path of ['/team/environments?team=' + alpha,'/team/audit']) {
    await page.goto(path)
    await page.waitForURL(url => url.pathname === '/workbench')
    await page.locator('.wb-layout').waitFor()
    assert.equal(await page.locator('#delivery-env-add:visible,#team-audit:visible').count(),0)
  }
  assert.deepEqual(reads.filter(r => /\/(environment-types|delivery|audit|logins)$/.test(r.path)),[])
  assert.deepEqual(writes,[])
})

test('namespace grants: ownership states, local filtering and exclusive assignment to one active team', async t => {
  const {page,reads,writes,get,on} = await fixture(t)
  const url = admin + '/namespaces', path = admin + '/namespace-grants/shared-data'
  const free = {name:'shared-data',uid:id(31),source:'external',status:'available'}
  const items = [free,
    {name:'alpha-dev',uid:id(32),source:'environment',status:'managed',team_name:'Alpha',environment_name:'开发',revision:id(41)},
    {name:'kube-system',uid:id(33),source:'reserved',status:'reserved',revision:id(42)},
    {name:'alpha-old',uid:id(34),source:'environment',status:'pending'},
    {name:'archived',uid:id(35),source:'external',status:'protected'},
    {name:'no-revision',uid:id(36),source:'external',status:'assigned',team_name:'Beta'}]
  get(url,()=>({items,discovery:'ok'}))
  get(admin+'/teams',()=>[teams[0],{...teams[1],status:'disabled'}])
  on('PUT',path,()=>{
    Object.assign(free,{status:'assigned',team_id:alpha,team_name:'Alpha',revision:id(43)})
    return {data:{}}
  })
  on('DELETE',path,()=>{
    Object.assign(free,{status:'available',team_id:null,team_name:null,revision:null})
    return {data:{}}
  })
  await page.goto('/admin/namespaces')
  const root = page.locator('#platform-namespaces'), entry = row(root,free.uid), form = dialog(page)
  await entry.getByText('未授权').waitFor()
  const nav = page.locator('#platform-navigation .nav-group').filter({hasText:'平台服务'})
  assert.deepEqual(await nav.locator('.side-label').allTextContents(),['环境类型','命名空间管理','资源回收站'])
  assert.deepEqual(await root.locator('th').allTextContents(),['命名空间 / UID','归属状态','所属团队','关联环境','操作'])
  assert.deepEqual(await root.locator('tbody .badge').allTextContents(),['未授权','已绑定环境','系统保留','待回收','受保护','已授权团队'])
  const managed = await row(root,'alpha-dev').locator('td').allTextContents()
  assert.deepEqual(managed.slice(2,4),['Alpha','开发'])
  assert.equal(await root.locator('tbody button').count(),1)
  await root.getByLabel('归属状态').selectOption('pending')
  assert.equal(await root.locator('tbody tr').count(),1)
  await row(root,'alpha-old').waitFor()
  await button(root,'重置').click()
  await button(entry,'分配团队').click()
  assert.equal(reads.filter(r=>r.path===url).length,1)
  const select = form.getByRole('combobox')
  await select.locator('option[value="'+alpha+'"]').waitFor({state:'attached'})
  assert.deepEqual(await select.locator('option').allTextContents(),['请选择团队','Alpha'])
  assert.equal(await form.locator('input').count(),0)
  assert.ok(await button(form,'确认分配').isDisabled())
  await select.selectOption(alpha)
  await button(form,'确认分配').click()
  await entry.getByText('已授权团队').waitFor()
  assert.equal(await button(entry,'分配团队').count(),0)
  assert.deepEqual(writes,[['PUT',path,{uid:free.uid,team_id:alpha}]])
  await button(entry,'解除授权').click()
  assert.match(await form.innerText(),/Alpha.*不会删除 Kubernetes 命名空间/)
  await page.keyboard.press('Enter')
  await form.waitFor({state:'hidden'})
  assert.equal(writes.length,1)
  await button(entry,'解除授权').click()
  await button(form,'确认解除授权').click()
  await entry.getByText('未授权').waitFor()
  assert.deepEqual(writes[1],['DELETE',path,{revision:id(43)}])
})

test('namespace grants: offline records, exact lookup, conflict reload and failed commands on mobile', async t => {
  const {page,reads,writes,on} = await fixture(t,{width:390})
  const url = admin + '/namespaces', name = 'reports-' + 'a'.repeat(55), path = admin + '/namespace-grants/' + name
  const grant = {name,uid:id(37),source:'external',team_name:'Alpha',revision:id(44),status:'unknown'}
  let discovery = 'unavailable'
  on('GET',url,query=>({data:{discovery,items:query.name ? [{name,uid:id(38),source:'external',status:'available'}] : [grant]}}))
  on('DELETE',path,()=>{
    grant.revision = id(45)
    grant.status = 'stale'
    discovery = 'forbidden'
    return {status:409,error:'conflict'}
  })
  const failures = [403,400,422,503,409]
  on('PUT',path,()=>{
    const status = failures.shift()
    return {status,error:status===403 ? '服务账号无权核实此命名空间。' : status===503 ? undefined : '参数错误'}
  })
  await page.goto('/admin/namespaces')
  const root = page.locator('#platform-namespaces'), form = dialog(page)
  await root.getByText(/暂时无法连接集群/).waitFor()
  const identity = row(root,grant.uid).locator('td').first()
  assert.ok(await identity.evaluate(cell=>cell.clientWidth>=cell.closest('table').clientWidth-1))
  await button(row(root,grant.uid),'解除授权').click()
  await button(form,'确认解除授权').click()
  await row(root,grant.uid).getByText('已失效').waitFor()
  await root.getByText(/无权列出.*精确查询/).waitFor()
  assert.deepEqual(writes,[['DELETE',path,{revision:id(44)}]])
  await root.getByLabel('命名空间名称').fill(name)
  await button(root,'查询').click()
  await button(row(root,id(38)),'分配团队').click()
  await form.getByRole('combobox').selectOption(beta)
  assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
  for (const text of ['无权核实','参数错误','参数错误','暂不可用']) {
    await button(form,'确认分配').click()
    await form.getByRole('alert').filter({hasText:text}).waitFor()
  }
  discovery = 'limit'
  await button(form,'确认分配').click()
  await form.waitFor({state:'hidden'})
  await root.getByText(/超出上限/).waitFor()
  await root.getByText(/授权已变更/).waitFor()
  assert.deepEqual(reads.filter(r=>r.path===url).map(r=>r.query),[{},{},{name},{name}])
  assert.equal(writes.length,6)
})

test('namespace grants: a team admin without platform access cannot load the directory', async t => {
  const {page,reads,writes} = await fixture(t,{platform:false})
  await page.goto('/admin/namespaces')
  await page.waitForURL(url=>url.pathname==='/workbench')
  assert.equal(reads.some(r=>r.path===admin+'/namespaces'),false)
  assert.deepEqual(writes,[])
})

test('recycle filters, preflight, PVC warning, exact confirmation, and completion after refresh', async t => {
  const {page,reads,writes,on} = await fixture(t)
  const reclaim = {id:id(10),team_id:alpha,team_name:'Alpha',environment_id:id(7),name:'alpha-qa',uid:id(11),
    deleted_by:actor,deleted_at:'2026-12-25T08:00:00Z',status:'pending',version:2}
  const url = admin + '/reclaims', path = url + '/' + reclaim.id
  on('GET',url,query => {
    const show = (!query.team_id || query.team_id === alpha) && (!query.status || query.status === reclaim.status)
    return {data:{reclaims:show ? [reclaim] : []}}
  })
  let expired = true
  on('POST',path + '/preflight',() => ({data:{
    plan_id:expired ? id(12) : id(13),name:reclaim.name,counts:{pods:2,persistentvolumeclaims:1},pvc_risk:true,
    expires_at:new Date(Date.now() + (expired ? -60000 : 60000)).toISOString(),
  }}))
  on('POST',path + '/confirm',() => {
    reclaim.status = 'reclaiming'
    return {status:202,data:{id:reclaim.id,operation_id:id(14),status:reclaim.status}}
  })
  await page.goto('/admin/reclaims')
  const list = page.locator('#environment-reclaims')
  await list.getByLabel('所属团队').selectOption(beta)
  await list.getByText('暂无记录').waitFor()
  await list.getByLabel('所属团队').selectOption(alpha)
  await row(list,reclaim.uid).waitFor()
  await list.getByLabel('回收状态').selectOption('completed')
  await list.getByText('暂无记录').waitFor()
  assert.deepEqual(reads.filter(r => r.path === url).at(-1).query,{team_id:alpha,status:'completed'})
  await list.getByLabel('回收状态').selectOption('')
  const entry = row(list,reclaim.uid), form = dialog(page)
  const preflight = button(entry,'回收预检'), confirm = button(form,'确认回收')
  await preflight.click()
  await form.getByText(/包含 PVC/).waitFor()
  await form.getByText('pods · 2').waitFor()
  await form.getByText('UID: ' + reclaim.uid).waitFor()
  const input = form.getByLabel(/输入完整名称/)
  await input.fill(reclaim.name)
  await confirm.click()
  await form.getByRole('alert').filter({hasText:'过期'}).waitFor()
  assert.deepEqual(writes,[['POST',path + '/preflight',{}]])
  await button(form,'取消').click()
  expired = false
  await preflight.click()
  await input.fill('alpha-dev')
  assert.ok(await confirm.isDisabled())
  await input.fill(reclaim.name)
  await confirm.click()
  await entry.getByText('回收中').waitFor()
  assert.equal(await preflight.count(),0)
  reclaim.status = 'completed'
  await page.click('#reclaim-refresh')
  await entry.getByText('已回收').waitFor()
  assert.equal(await preflight.count(),0)
  assert.deepEqual(writes,[
    ['POST',path + '/preflight',{}],['POST',path + '/preflight',{}],
    ['POST',path + '/confirm',{plan_id:id(13),confirm_name:reclaim.name}],
  ])
})

const record = {
  id:'event:' + id(15),actor_id:actor,actor:'林一',created_at:'2026-12-25T08:30:00Z',
  action:'settings.resource_history',result:'succeeded',phase:'result',ip:'192.0.2.4',request_id:id(16),
}

test('platform audit preserves filters across cursors, limits the diff and follows user login links', async t => {
  const {page,reads,writes,get,on} = await fixture(t)
  const url = admin + '/audit', logins = admin + '/logins'
  const change = {...record,id:'team:' + id(17),team_id:alpha,team:'Alpha',action:'team.update'}
  const login = {...record,id:'account:' + id(18),action:'login',device:'Firefox / Linux',result:'failed'}
  on('GET',url,q => ({data:q.cursor ? {items:[{...change,id:'team:' + id(19),actor:'陈二'}]} :
    q.team_id ? {items:[change],next_cursor:'next-page'} : {items:[record]}}))
  get(url + '/' + encodeURIComponent(record.id),() => ({
    ...record,before:{days:14,password:5555},after:{days:7,token:7777},
  }))
  get(logins,() => ({items:[login]}))
  await page.goto('/admin/audit')
  const root = page.locator('#platform-audit'), form = root.locator('form')
  const detail = row(root,'资源历史设置').getByRole('button')
  await detail.press('Enter')
  const drawer = dialog(page)
  await drawer.getByText(record.request_id).waitFor()
  await drawer.getByText(record.ip).waitFor()
  assert.deepEqual(await drawer.locator('tbody tr > *').allTextContents(),['保留天数','14','7'])
  assert.doesNotMatch(await drawer.innerText(),/password|token|5555|7777/)
  await page.keyboard.press('Escape')
  assert.ok(await detail.evaluate(el => document.activeElement === el))
  await form.locator('[name=from]').fill('2026-12-25T08:00')
  await form.locator('[name=until]').fill('2026-12-26T08:00')
  await form.locator('[name=user]').fill('林')
  await form.locator('[name=team]').fill(alpha)
  await form.locator('[name=type]').fill('team.update')
  await form.locator('[name=result]').selectOption('succeeded')
  await button(form,'查询').click()
  await row(root,'更新团队').waitFor()
  const filters = {from:'2026-12-25T00:00:00.000Z',until:'2026-12-26T00:00:00.000Z',
    user:'林',team_id:alpha,type:'team.update',result:'succeeded'}
  await button(root,'下一页').click()
  await row(root,'陈二').waitFor()
  assert.ok(await button(root,'下一页').isDisabled())
  await button(root,'上一页').click()
  await row(root,'林一').waitFor()
  assert.deepEqual(reads.filter(r => r.path === url).map(r => r.query),
    [{},filters,{...filters,cursor:'next-page'},filters])

  await page.goto('/admin/audit?view=logins&actor_id=' + actor)
  await row(root,login.device).getByText('失败').waitFor()
  assert.equal(await form.locator('[name=team]').count(),0)
  assert.deepEqual(reads.filter(r => r.path === logins).at(-1).query,{actor_id:actor})
  const cleared = page.waitForResponse(r => new URL(r.url()).pathname === logins)
  await button(form,'重置').click()
  await cleared
  await row(root,login.device).waitFor()
  assert.deepEqual(reads.filter(r => r.path === logins).at(-1).query,{})
  await root.getByRole('link',{name:'操作记录'}).click()
  await row(root,'资源历史设置').waitFor()
  assert.deepEqual(writes,[])
})

test('mobile team audit switches scopes and clears records when detail access is revoked', async t => {
  const {page,reads,writes,get,on} = await fixture(t,{platform:false,width:390})
  const first = team + '/audit', second = '/v1/teams/' + beta + '/audit'
  const event = {...record,action:'secret.reveal',result:'denied',target_id:id(22),team:'Alpha',team_id:alpha}
  const other = {...event,id:'event:' + id(23),team:'Beta',team_id:beta}
  get(first,() => ({items:[event]}))
  get(first + '/' + encodeURIComponent(event.id),() => event)
  get(second,() => ({items:[other]}))
  on('GET',second + '/' + encodeURIComponent(other.id),() => ({status:403,error:'权限已撤销'}))
  await page.goto('/team/audit')
  const root = page.locator('#team-audit')
  await row(root,'Alpha').getByRole('button').click()
  await dialog(page).getByText(event.target_id).waitFor()
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth &&
    document.querySelector('dialog[open]').scrollWidth <= innerWidth))
  await button(dialog(page),'关闭详情').click()
  assert.equal(await root.locator('[name=team],.audit-tabs').count(),0)
  // The first team's delayed search must not replace the second team's results.
  const delayed = Promise.withResolvers()
  on('GET',first,() => delayed.promise)
  const search = page.waitForRequest(r => new URL(r.url()).pathname === first)
  await root.locator('[name=user]').fill('林')
  await button(root,'查询').click()
  const inflight = await search
  await page.click('#team-switch-trigger')
  await page.click('[data-team-option="' + beta + '"]')
  await row(root,'Beta').waitFor()
  delayed.resolve({data:{items:[event]}})
  await (await inflight.response()).finished()
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(resolve)))
  assert.equal(await row(root,'Alpha').count(),0)
  await row(root,'Beta').getByRole('button').click()
  await root.getByText('当前账号无权查看这些记录。').waitFor()
  assert.equal(await root.locator('tbody,dialog[open]').count(),0)
  assert.deepEqual(reads.filter(r => r.path.includes('/audit')).map(r => r.path),[
    first,first + '/' + encodeURIComponent(event.id),first,second,second + '/' + encodeURIComponent(other.id),
  ])
  assert.deepEqual(writes,[])
})
