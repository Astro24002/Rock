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
const inventory = page => page.locator('#registry-inventory')
const inventorySearch = page => page.locator('#registry-detail-meta').getByRole('searchbox',{name:'搜索镜像'})
const browseLink = root => root.getByRole('link',{name:'浏览',exact:true})
const backToRegistries = page => page.locator('#registry-trail a[href="/admin/registries"]').click()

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

test('project breadcrumbs use the authorized project name and link back to the list', async t => {
  const {page,get} = await fixture(t,{width:1920})
  const project = {id:id(8),name:'nano-app',team_id:alpha,slug:'r26001',status:'active',default_branch:'dev',repository_url:'https://git.example.com/nano-app.git'}
  get(team+'/projects',()=>[project])
  const url='/projects/detail?team='+alpha+'&project='+project.id+'&view=settings'
  await page.goto(url)
  const trail=page.getByRole('navigation',{name:'当前位置'})
  const current=trail.locator('[aria-current=page]:visible')
  await current.filter({hasText:'项目设置'}).waitFor()
  assert.equal(await trail.locator('#page-group').innerText(),'研发中心')
  assert.equal(await trail.locator('a:visible').count(),2)
  assert.equal(await trail.getByRole('link',{name:'nano-app'}).getAttribute('href'),url.replace('settings','overview'))
  assert.equal(await page.locator('.topbar .breadcrumb').count(),1)
  const headingMetrics=locator=>locator.evaluate(el=>{
    const {x,y,height}=el.getBoundingClientRect()
    return {x,y,height,fontSize:getComputedStyle(el).fontSize}
  })
  const detailTitle=await headingMetrics(page.locator('#project-detail-name'))
  const detailSurface=await page.locator('#project-detail-content').boundingBox()
  await trail.getByRole('link',{name:'工程项目'}).click()
  await page.waitForURL('/projects')
  assert.equal(await current.innerText(),'工程项目')
  const surface=page.locator('#projects-section .work-surface')
  assert.deepEqual(await headingMetrics(page.locator('#projects-section h1')),detailTitle)
  const {x,y}=await surface.boundingBox()
  assert.equal(x,240)
  assert.deepEqual([x,y],[detailSurface.x,detailSurface.y])
  assert.equal(await page.locator('.app-footer').count(),0)
  const tools=await surface.locator('.directory-tools').boundingBox()
  const table=await surface.locator('.directory-table').boundingBox()
  assert.equal(table.x,tools.x)
  assert.equal(table.width,tools.width)
  await page.goBack()
  await trail.getByRole('link',{name:'nano-app'}).waitFor()
  await page.goto(url.replace(project.id,id(9)))
  await page.locator('#project-detail-empty').filter({hasText:'不存在'}).waitFor()
  assert.equal(await current.innerText(),'项目详情')
  assert.ok(!(await trail.innerText()).includes('nano-app'))
})

test('project tabs use a single content surface including long Git addresses',async t=>{
  const {page,get}=await fixture(t,{width:1280})
  const project={id:id(8),team_id:alpha,name:'nano-app',status:'active',repository_url:'https://git.example.com/'+'group/'.repeat(40)+'nano-app.git',default_branch:'dev'}
  get(team+'/projects',()=>[project])
  await page.goto('/projects/detail?team='+alpha+'&project='+project.id)
  const overview=page.locator('#project-overview-view')
  await overview.locator('.po-git').waitFor()
  const surface=page.locator('#project-detail-content.work-surface')
  assert.ok(await surface.evaluate(el=>{
    const style=getComputedStyle(el)
    return style.backgroundColor==='rgb(255, 255, 255)' && style.borderTopWidth==='1px'
  }))
  assert.ok(await surface.locator('.project-detail-tabs').isVisible())
  assert.ok(await surface.evaluate(el=>{
    const tabs=el.querySelectorAll('.project-detail-tabs [role=tab]')
    return tabs.length>0 && [...tabs].every(tab=>{
      const panel=document.getElementById(tab.getAttribute('aria-controls'))
      return panel?.parentElement===el && getComputedStyle(panel).borderTopWidth==='0px'
    })
  }))
  for(const width of [1280,1920,2560,3840]){
    await page.setViewportSize({width,height:900})
    assert.ok(await overview.evaluate(el=>el.scrollWidth<=el.clientWidth))
    assert.ok(await overview.locator('.po-grid section').evaluateAll(sections=>sections.length===3&&sections.every(s=>getComputedStyle(s).borderRightWidth==='0px')))
    assert.ok(await overview.getByRole('button',{name:'复制 Git 地址'}).isVisible())
  }
})

test('application, release and runtime previews keep their titles without loading delivery data',async t=>{
  const {page,reads,writes}=await fixture(t)
  await page.goto('/applications?team='+alpha+'&releases=old')
  for(const [path,title] of [['/applications','应用管理'],['/releases','发布管理'],['/runtime','环境总览']]){
    await page.locator(`.side-link[href="${path}"]`).click()
    const section=page.locator(`[data-page="${path}"]`)
    await section.getByRole('heading',{name:title,level:1}).waitFor()
    assert.equal(await section.locator('.workspace-preview h2').innerText(),'功能正在开发中')
    assert.ok(await section.locator('.workspace-terminal svg').isVisible())
    assert.equal(await section.locator('button:visible,form:visible,.table-pager:visible').count(),0)
    const frame=await section.locator('.workspace-preview').boundingBox()
    assert.equal(Math.round(frame.y+frame.height),page.viewportSize().height-32)
  }
  assert.ok(!reads.some(({path})=>/\/(applications|deployments|runtime|approvals)(\/|$)/.test(path)))
  assert.deepEqual(writes,[])
})

test('topbar gives account and breadcrumbs priority over search as content and viewport change',async t=>{
  const {page,get}=await fixture(t,{width:1280})
  const name='数据处理组'.repeat(10)
  const project={id:id(8),name,team_id:alpha,slug:'r26001',status:'active',default_branch:'dev',repository_url:'https://git.example.com/nano-app.git'}
  get(team+'/projects',()=>[project])
  get('/v1/me',()=>({id:actor,display_name:'平台管理员'.repeat(6),platform_admin:true,platform_version:'v0.6-demo'}))
  await page.goto('/projects/detail?team='+alpha+'&project='+project.id+'&view=settings')
  const trail=page.locator('.topbar .breadcrumb'),search=page.locator('#global-search')
  await trail.getByRole('link',{name}).waitFor()
  await page.evaluate(()=>document.fonts.ready)
  assert.ok(!(await page.locator('.topbar').innerText()).includes('v0.6-demo'))
  for(const [width,visible] of [[1280,false],[960,false],[2560,true],[1280,false]]){
    await page.setViewportSize({width,height:900})
    assert.equal(await search.isVisible(),visible)
    const box=await trail.boundingBox(),account=await page.locator('#account-menu-toggle').boundingBox()
    assert.ok(box.x+box.width <= (visible?(await search.boundingBox()).x:account.x))
    assert.ok(account.x+account.width<=width)
    assert.ok(await trail.evaluate(node=>node.scrollWidth<=node.clientWidth+1))
    await page.click('#account-menu-toggle')
    await page.locator('#identity-link').click({trial:true})
    await page.click('#account-menu-toggle')
  }
  await trail.getByRole('link',{name:'工程项目'}).click()
  await search.waitFor()
})

test('project table fills short screens, pages filtered results and resets when the team changes',async t=>{
  const {page,get}=await fixture(t,{width:1920})
  const projects=Array.from({length:53},(_,i)=>({id:id(100+i),team_id:alpha,name:'project-'+i,slug:'p'+i,status:'active'}))
  get(team+'/projects',()=>projects)
  get('/v1/teams/'+beta+'/projects',()=>[{...projects[0],team_id:beta,name:'other'}])
  await page.goto('/projects')
  const surface=page.locator('#projects-section .work-surface'),pager=surface.locator('.table-pager')
  await pager.getByText('第 1–20 项，共 53 项').waitFor()
  await button(pager,'下一页').click()
  assert.equal(await surface.locator('.directory-name').first().innerText(),'project-20')
  await pager.getByLabel('每页条数').selectOption('50')
  assert.equal(await surface.locator('.directory-name').count(),50)
  await button(pager,'下一页').click()
  assert.equal(await pager.locator('span').innerText(),'第 51–53 项，共 53 项')
  assert.ok(await button(pager,'下一页').isDisabled())
  for(const width of [1920,2560,3840]){
    const height=width*9/16
    await page.setViewportSize({width,height})
    const box=await pager.boundingBox()
    assert.equal(Math.round(box.y+box.height),height-53)
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
  }
  await page.fill('#project-search','project-34')
  assert.equal(await pager.locator('span').innerText(),'第 1–1 项，共 1 项')
  await page.fill('#project-search','absent')
  assert.equal(await pager.locator('span').innerText(),'共 0 项')
  await page.selectOption('#team-select',beta)
  await surface.getByText('other',{exact:true}).waitFor()
  assert.ok(await button(pager,'上一页').isDisabled())
})

test('project directory uses search only, preserves links and resets on team change',async t=>{
  const {page,get}=await fixture(t,{width:1920})
  const at='2026-12-29T07:30:00Z'
  const project={id:id(8),name:'nano-app',team_id:alpha,project_number:'R26001',status:'active',default_branch:'dev',repository_url:'https://git.example.com/adcp/nano-app.git'}
  const image='registry.example.com/platform/nano-app:dev@sha256:'+'f'.repeat(64)
  get(team+'/projects',()=>[
    {...project,description:'应用服务',activity:{code:{value:'feature/'+('v'.repeat(110)),at},integration:{value:'dev',status:'failed',at},deployment:{value:image,at}}},
    {...project,id:id(9),name:'api',project_number:'R26002',repository_url:'https://git.example.com/api.git'}
  ])
  get('/v1/teams/'+beta+'/projects',()=>[{...project,team_id:beta,name:'other-team'}])
  await page.goto('/projects')
  const rows=page.locator('#projects-list .project-entry')
  await rows.nth(1).waitFor()
  assert.equal(await rows.first().locator('.badge').innerText(),'失败')
  assert.equal(await rows.last().locator('.badge').innerText(),'未运行')
  assert.equal(await rows.first().locator('.project-image').getAttribute('title'),image)
  for(const width of [1366,1920,2560,3840]){
    await page.setViewportSize({width,height:1080})
    const [first,second]=await rows.evaluateAll(items=>items.map(item=>item.offsetHeight))
    assert.equal(first,second)
    assert.ok(await rows.first().evaluate(row=>{
      const times=[...row.querySelectorAll('time')]
      return times.length===3 && times.every(time=>time.offsetTop===times[0].offsetTop) &&
        [...row.cells].every(cell=>cell.scrollWidth<=cell.clientWidth)
    }))
  }
  assert.equal(await page.locator('#projects-section .directory-tools select').count(),0)
  await page.fill('#project-search','no-match')
  await page.getByText('没有匹配的工程项目。').waitFor()
  for(const term of ['应用服务','adcp/nano-app.git','nano-app','r26001']){
    await page.fill('#project-search',term)
    assert.equal(await rows.count(),1)
    assert.equal(await rows.locator('.directory-name').innerText(),'nano-app')
  }
  assert.equal(await rows.locator('td:last-child').innerText(),'进入')
  assert.equal(await rows.locator('td').count(),5)
  const info=rows.locator('td:first-child')
  assert.equal(await info.innerText(),'nano-app\nR26001')
  assert.ok(await info.evaluate(cell=>{
    const [name,number]=cell.children
    return number.getBoundingClientRect().top>=name.getBoundingClientRect().bottom &&
      parseFloat(getComputedStyle(name).fontSize)>parseFloat(getComputedStyle(number).fontSize)
  }))
  assert.ok(!(await rows.innerText()).includes(project.repository_url))
  const url=new URL(await rows.getByRole('link',{name:'进入 nano-app'}).getAttribute('href'),page.url())
  assert.equal(url.searchParams.get('project'),project.id)
  assert.equal(url.searchParams.get('view'),null)
  await page.click('#team-switch-trigger')
  await page.click('[data-team-option="'+beta+'"]')
  await rows.filter({hasText:'other-team'}).waitFor()
  assert.equal(await page.inputValue('#project-search'),'')
})

test('shared select clips long values, handles refreshed options and preserves keyboard selection',async t=>{
  const {page}=await fixture(t)
  await page.goto('/admin/users')
  const select=page.locator('#account-role-filter')
  await select.waitFor()
  await page.evaluate(()=>document.fonts.ready)
  const height=(await select.boundingBox()).height
  await select.evaluate(el=>{
    el.style.width='170px'
    el.replaceChildren(new Option('全部',''),new Option('long-role-'.repeat(20),'user'))
  })
  await select.click()
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('Enter')
  assert.equal(await select.inputValue(),'user')
  assert.equal((await select.boundingBox()).height,height)
  assert.ok(await select.evaluate(el=>el.scrollWidth<=el.clientWidth))
  assert.equal(await select.locator('selectedcontent').count(),1)
  await select.click()
  await page.keyboard.press('ArrowUp')
  await page.keyboard.press('Escape')
  assert.equal(await select.inputValue(),'user')
  assert.equal(await page.locator('#team-select selectedcontent').count(),0)
})

test('project creation offers Git and marks archive upload as unavailable',async t=>{
  const {page,on,writes}=await fixture(t)
  on('POST',team+'/projects',()=>({data:{operation_id:id(9)}}))
  await page.goto('/projects')
  await page.click('#open-project-create')
  const source=dialog(page).getByRole('group',{name:'源码来源'})
  assert.equal(await source.getByRole('radio').count(),2)
  assert.ok(await source.getByRole('radio',{name:'Git 仓库'}).isChecked())
  assert.ok(await source.getByRole('radio',{name:/上传压缩包.*功能开发中/}).isDisabled())
  await page.fill('#project-name','数据处理')
  await page.click('#submit-project-create')
  assert.ok(await page.locator('#project-repository').evaluate(input=>input.validity.valueMissing))
  assert.deepEqual(writes,[])
  const repository_url='https://git.example.com/data/engine.git'
  await page.fill('#project-repository',repository_url)
  await page.click('#submit-project-create')
  await dialog(page).waitFor({state:'hidden'})
  assert.deepEqual(writes,[['POST',team+'/projects',{name:'数据处理',repository_url,description:''}]])
})

test('project and main workspace entries share a static preview without loading workspaces',async t=>{
  const {page,get,reads,writes}=await fixture(t)
  get(team+'/projects',()=>[{id:id(8),team_id:alpha,name:'nano-app',project_number:'R26001',status:'active',repository_url:'https://git.example.com/nano-app.git',default_branch:'dev'}])
  await page.goto('/projects')
  await page.getByRole('link',{name:'进入 nano-app'}).click()
  const tab=page.getByRole('tab',{name:'开发空间'})
  await tab.click()
  assert.equal(new URL(page.url()).searchParams.get('view'),'workspaces')
  await page.reload()
  await page.getByRole('tab',{name:'开发空间',selected:true}).waitFor()
  assert.match(await page.locator('.breadcrumb').innerText(),/nano-app[\s\S]*开发空间/)
  const preview=page.locator('.workspace-preview:visible')
  assert.equal(await preview.locator('h2').innerText(),'功能正在开发中')
  assert.ok(await preview.locator('svg').first().isVisible())
  const content=await preview.innerHTML()
  await page.click('.side-link[href="/workspaces"]')
  await page.locator('#workspaces-section').waitFor()
  const heading=page.getByRole('heading',{level:1,name:'开发空间',exact:true})
  const title=await heading.boundingBox(), frame=await preview.boundingBox()
  assert.equal(title.x,frame.x)
  assert.equal(frame.y-title.y-title.height,16)
  assert.equal(Math.round(frame.y+frame.height),page.viewportSize().height-32)
  assert.equal(await preview.innerHTML(),content)
  assert.equal(await page.locator('#workspaces-section :is(form,button,select,input)').count(),0)
  assert.ok(!reads.some(({path})=>/\/(workspaces|workspace-owners)(\/|$)/.test(path)))
  assert.deepEqual(writes,[])
})

test('existing projects without a Git repository can still be opened',async t=>{
  const {page,get,reads,writes}=await fixture(t)
  get(team+'/projects',()=>[{id:id(8),team_id:alpha,name:'数据处理',project_number:'R26001',status:'active',source_kind:'none',repository_url:'',default_branch:''}])
  await page.goto('/projects')
  const project=row(page.locator('#projects-section'),'R26001')
  await project.getByRole('link',{name:'进入 数据处理'}).click()
  await page.locator('#project-overview-view').getByRole('heading',{name:'关联应用',exact:true}).waitFor()
  assert.deepEqual(writes,[])
  assert.equal(await page.locator('#project-detail-number').innerText(),'R26001')
  assert.equal(await page.locator('#project-tab-repository:visible,#project-tab-integration:visible').count(),0)
  await page.click('#project-tab-workspaces')
  assert.ok(await page.locator('#project-workspaces-view .workspace-preview').isVisible())
  await page.click('#project-tab-settings')
  assert.equal(await page.locator('#project-repository-form').isVisible(),false)
  assert.equal(await page.locator('#workspace-project-select').isDisabled(),true)
  assert.ok(!reads.some(({path})=>/\/(repository|ci|build-plans|workspaces)(\/|$)/.test(path)))
})

test('platform badge stays visible and overview occupies the same position as organization management',async t=>{
  const {page}=await fixture(t)
  await page.goto('/admin')
  const trail=page.locator('.topbar .breadcrumb')
  await trail.waitFor()
  assert.equal(await trail.innerText(),'平台概览')
  const badge=page.locator('#platform-label')
  assert.ok(await badge.isVisible())
  const appearance=el=>{
    const style=getComputedStyle(el)
    return [el.getBoundingClientRect().x,style.fontSize,style.fontWeight,style.color]
  }
  await page.evaluate(()=>document.fonts.ready)
  const overview=await trail.locator('#page-title').evaluate(appearance)
  assert.equal(await trail.locator('svg:visible').count(),0)
  await page.locator('#platform-navigation a[href="/admin/users"]').click()
  assert.ok(await badge.isVisible())
  assert.equal(await trail.locator('#page-group').innerText(),'组织管理')
  assert.deepEqual(await trail.locator('#page-group').evaluate(appearance),overview)
  assert.equal(await trail.locator('svg:visible').count(),1)
  await page.goBack()
  await trail.locator('#page-group').waitFor({state:'hidden'})
  assert.ok(await badge.isVisible())
  assert.equal(await trail.innerText(),'平台概览')
})

test('user directory pages by offset even when the server batch is larger',async t=>{
  const {page,on}=await fixture(t)
  const users=Array.from({length:57},(_,i)=>({id:id(i+1),display_name:'user-'+(i+1),email:`u${i}@example.org`,status:'active'}))
  on('GET',admin+'/users',({offset})=>({data:{items:users.slice(+offset,+offset+50),has_more:+offset+50<users.length}}))
  await page.goto('/admin/users')
  const pager=page.locator('#accounts-content .table-pager'),list=page.locator('#accounts-list')
  await list.getByText('user-20',{exact:true}).waitFor()
  assert.equal(await list.locator('tr').count(),20)
  await button(pager,'下一页').click()
  await list.getByText('user-21',{exact:true}).waitFor()
  await pager.getByLabel('每页条数').selectOption('50')
  await list.getByText('user-50',{exact:true}).waitFor()
  assert.ok(await button(pager,'上一页').isDisabled())
  await button(pager,'下一页').click()
  await list.getByText('user-57',{exact:true}).waitFor()
  assert.equal(await list.locator('tr').count(),7)
  assert.ok(await button(pager,'下一页').isDisabled())
})

test('development images are no longer listed but existing bookmarks still resolve',async t=>{
  const {page}=await fixture(t)
  await page.goto('/environments')
  await page.getByRole('heading',{level:1,name:'开发镜像'}).waitFor()
  assert.equal(await page.locator('.side-link[href="/environments"]').count(),0)
  assert.equal(await page.locator('#page-group').innerText(),'研发中心')
  assert.equal(await page.locator('.side-link[href="/team/environments"]').count(),1)
  await page.click('#global-search')
  await page.fill('#search-input','开发镜像')
  assert.equal(await page.locator('#search-results a').count(),0)
})

test('user directory sends search and filters together, including empty results',async t=>{
  const {page,on}=await fixture(t)
  on('GET',admin+'/users',query=>({data:{items:query.q==='lee'&&query.status==='active'&&query.role==='user'?
    [{id:id(8),display_name:'Lee',email:'lee@example.com',status:'active',can_login:true,has_team:false}]:[],has_more:false}}))
  await page.goto('/admin/users')
  await page.selectOption('#account-role-filter','user')
  await page.selectOption('#account-status-filter','active')
  await page.fill('#account-search','lee')
  const row=page.locator('[data-account-user]')
  await row.waitFor()
  assert.match(await row.innerText(),/待分配团队/)
  assert.equal(await row.getByRole('link',{name:'Lee',exact:true}).getAttribute('href'),'/admin/users/detail?id='+id(8))
  await page.fill('#account-search','missing')
  await page.locator('#accounts-list').getByText('没有匹配的用户。').waitFor()
})

test('team breadcrumb follows the selection, list and browser back',async t=>{
  const {page}=await fixture(t)
  await page.goto('/admin/teams')
  await page.locator(`[data-manage-team="${alpha}"]`).click()
  const trail=page.locator('.breadcrumb')
  await trail.locator('#page-title').filter({hasText:'Alpha'}).waitFor()
  await trail.getByRole('link',{name:'团队管理'}).click()
  await page.locator('#account-teams-list').waitFor()
  assert.equal(await trail.locator('#page-title').innerText(),'团队管理')
  await page.goBack()
  await trail.locator('#page-title').filter({hasText:'Alpha'}).waitFor()
})

test('platform settings have independent routes, requests and browser history', async t => {
  const {page,get,reads,on,writes} = await fixture(t)
  const base = '/admin/settings', api = '/v1' + base
  const security = {session_hours:24,min_password_length:8,max_failed_attempts:5,lockout_minutes:15,version:1}
  get(api+'/security',() => security)
  on('PUT',api+'/security',() => ({data:security}))
  get(api+'/general',() => ({name:'Rock',timezone:'Asia/Shanghai',language:'zh-CN',project_defaults:{total_limit:20,daily_limit:3,monthly_limit:20},announcement:{enabled:false,text:'',level:'info'},version:1}))
  get(api+'/retention',() => ({login_days:90,audit_days:180,version:1}))
  get(api+'/resource-history',() => ({versions:10,days:14,deleted_days:7}))
  get(api+'/argo',() => ({configuration:null}))
  get(admin+'/deployment-keys',() => [])
  const tabs = page.getByRole('navigation',{name:'系统配置分区'})
  async function check(path,name,forms) {
    await page.waitForURL(base+path)
    await page.locator('#'+forms[0]+' input:enabled').first().waitFor()
    assert.equal(await tabs.locator('[aria-current=page]').innerText(),name)
    assert.equal(await page.locator('#platform-navigation a.active').getAttribute('href'),base)
    assert.deepEqual(await page.locator('#system-config-content form:visible').evaluateAll(nodes => nodes.map(n=>n.id)),forms)
  }
  await page.goto(base+'/security')
  await check('/security','安全设置',['platform-security'])
  assert.equal(await page.locator('.breadcrumb #page-group').innerText(),'系统管理')
  assert.equal(await page.locator('.breadcrumb').getByRole('link',{name:'系统配置'}).getAttribute('href'),base)
  assert.equal(await page.locator('.breadcrumb #page-title').innerText(),'安全设置')
  await page.reload()
  await check('/security','安全设置',['platform-security'])
  assert.deepEqual(reads.filter(r=>r.path.startsWith(api)||r.path===admin+'/deployment-keys').map(r=>r.path),[api+'/security',api+'/security'])
  await button(page,'保存安全设置').click()
  await page.getByText('安全设置已保存。',{exact:true}).waitFor()
  assert.equal(writes[0][1],api+'/security')
  await tabs.getByText('数据保留').click()
  await check('/retention','数据保留',['platform-retention','history-settings'])
  await tabs.getByText('服务集成').click()
  await check('/integrations','服务集成',['system-argo-form'])
  await page.locator('#open-deployment-key').waitFor()
  await page.locator('#system-argo-token').fill('temporary')
  await page.goBack()
  await check('/retention','数据保留',['platform-retention','history-settings'])
  assert.equal(await page.locator('#system-argo-token').inputValue(),'')
  await page.goForward()
  await check('/integrations','服务集成',['system-argo-form'])
  await tabs.getByText('基本设置').click()
  await check('','基本设置',['platform-general','project-quota-form'])
})

const registry = {key:'prod',name:'发布中心',endpoint:'https://registry.example:5000',version:1,health:'unknown'}
const grant = {id:id(21),registry_key:'prod',team_id:alpha,namespace:'release',writable:true}
const source = 'registry.example:5000/source/api:v1', target = 'registry.example:5000/release/api:v2'
const copyTask = {id:id(22),team_id:alpha,source,target,status:'queued',created_at:'2026-12-25T01:23:45Z'}
const registryURL = admin+'/platform-registries', teamRegistryURL = team+'/platform-registries'
const unhealthy = {...registry,health:'unhealthy',health_code:'TIMEOUT',checked_at:'2026-12-25T02:30:00Z',unhealthy_since:'2026-12-25T01:00:00Z'}
const snapshot = {syncing:false,synced_at:'2026-12-25T01:00:00Z',items:[
  {repository:'source/api',tags:['v1','v2']},
  {repository:'release/api',tags:['stable']},
  {repository:'release2/private',tags:['rc1']},
  {repository:'base',tags:[]}
]}

function checkSnapshotTraffic(t,page,reads,base) {
  const external = []
  page.on('request',req=>{
    if (new URL(req.url()).origin!=='http://rock.test') external.push(req.url())
  })
  t.after(()=>{
    assert.deepEqual(external,[])
    for (const {path,query} of reads.filter(r=>r.path.includes('/platform-registries/'))) {
      if (path.startsWith(base+'/copies/')) continue
      assert.equal(path,base+'/prod/snapshot')
      assert.deepEqual(query,{})
    }
  })
}

test('registry forms explain OCI-only Helm support and reject chart references before submission',async t=>{
  const {page,get,writes} = await fixture(t)
  get(registryURL,()=>({registries:[],grants:[]}))
  get(team+'/artifact-registry',()=>[])
  for (const [url,selector] of [['/admin/registries','#platform-registries'],['/team/artifacts','[data-page="/team/artifacts"]']]) {
    await page.goto(url)
    await button(page.locator(selector),'新增仓库').click()
    const modal = dialog(page)
    const endpoint = modal.getByLabel('仓库地址',{exact:true})
    await modal.getByLabel('仓库分类').selectOption('helm')
    await modal.getByText(/Helm Charts 仅支持 OCI 仓库/).waitFor()
    for (const value of ['https://charts.example.com/index.yaml','oci://harbor.example.com/demo/app']) {
      await endpoint.fill(value)
      assert.match(await endpoint.evaluate(el=>el.validationMessage),/仓库根地址/)
    }
    await endpoint.fill('https://harbor.example.com')
    assert.equal(await endpoint.evaluate(el=>el.validationMessage),'')
  }
  assert.deepEqual(writes,[])
})

test('platform registries: credentials, timer, grant, browse and read-only task history',async t=>{
  const {page,get,on,writes,reads} = await fixture(t)
  const root = page.locator('#platform-registries'), modal = dialog(page)
  const data = {registries:[],grants:[],copies:[{...copyTask,status:'succeeded'}]}
  const path = registryURL+'/prod'
  get(registryURL,()=>data)
  const save = ()=>{
    data.registries = [{...registry,username:writes.at(-1)[2].username,version:writes.at(-1)[2].expected_version+1}]
    return {data:{}}
  }
  on('POST',registryURL,save)
  on('PUT',path,save)
  on('PATCH',path+'/grants',()=>{
    data.grants = writes.at(-1)[2].revoke_ids.includes(grant.id)?[]:[grant]
    return {data:{}}
  })
  on('DELETE',path,()=>{data.registries=[];return {data:{}}})
  get(path+'/snapshot',()=>snapshot)
  get(path+'/content',()=>({items:['source/api','release/web/ui','release/api','base']}))
  get(admin+'/teams',()=>[...teams,{id:id(99),name:'Disabled',status:'disabled'}])
  await page.clock.install({time:new Date('2026-12-25T02:30:00Z')})
  await page.goto('/admin/registries')
  await button(root,'新增仓库').click()
  assert.equal(await button(modal,'删除仓库').count(),0)
  assert.equal(await modal.getByLabel('仓库分类').inputValue(),'image')
  assert.equal(await modal.getByLabel('仓库标识').isEditable(),false)
  await modal.getByLabel('仓库名称').fill(registry.name)
  await modal.getByLabel('仓库地址').fill('https://harbor.zhejianglab.com')
  assert.equal(await modal.getByLabel('仓库标识').inputValue(),'harbor.zhejianglab.com')
  await modal.getByLabel('仓库地址').fill('http://harbor.zhejianglab.com:32443')
  assert.equal(await modal.getByLabel('仓库标识').inputValue(),'harbor.zhejianglab.com:32443')
  assert.equal(await modal.getByLabel('仓库密码').isEnabled(),false)
  await modal.getByLabel('仓库地址').fill('https://registry.example/path')
  await button(modal,'保存配置').click()
  await modal.getByRole('alert').getByText(/HTTPS/).waitFor()
  assert.equal(writes.length,0)
  await modal.getByLabel('仓库地址').fill(registry.endpoint)
  await modal.getByLabel('访问账号').fill('robot')
  await modal.getByLabel('仓库密码').fill('fixture')
  await button(modal,'保存配置').click()
  await button(root,'编辑').click()
  assert.deepEqual(writes[0],['POST',registryURL,{category:'image',name:registry.name,endpoint:registry.endpoint,username:'robot',password:'fixture',sync_namespaces:[],expected_version:0}])
  assert.equal(await modal.getByLabel('Namespace',{exact:true}).inputValue(),'')
  assert.equal(await modal.locator('.oci-chip').count(),0)
  await row(root,registry.name).locator('[data-label="同步范围"]').getByText('ALL',{exact:true}).waitFor()
  await root.getByText('registry.example:5000',{exact:true}).waitFor()
  assert.equal(await modal.getByLabel('仓库地址').isEditable(),false)
  assert.equal(await modal.getByLabel('仓库密码').inputValue(),'')
  await button(modal,'保存配置').click()
  await modal.waitFor({state:'hidden'})
  assert.deepEqual(writes[1][2],{...writes[0][2],password:'',expected_version:1})
  const health = row(root,registry.name).locator('[data-label="健康状态"]')
  await health.getByText('—',{exact:true}).waitFor()
  assert.equal(await health.locator('.success,.error,.warning').count(),0)
  Object.assign(data.registries[0],{...unhealthy,version:2})
  const checks = reads.filter(r=>r.path===registryURL).length
  await Promise.all([
    page.waitForResponse(r=>r.url().endsWith(registryURL) && r.request().method()==='GET'),
    page.clock.fastForward(60000)
  ])
  assert.ok(reads.filter(r=>r.path===registryURL).length>checks)
  assert.equal(writes.length,2)
  const badge = health.getByText('异常',{exact:true})
  await badge.waitFor()
  assert.equal(await health.textContent(),'异常')
  assert.match(await badge.getAttribute('title'),/1小时 31分钟.*2026\/12\/25 09:00:00/)
  await page.clock.fastForward(15000)
  await badge.hover()
  assert.match(await badge.getAttribute('title'),/1小时 31分钟 1\d秒/)
  const actions = row(root,registry.name).locator('[data-label="操作"]')
  assert.deepEqual(await actions.locator('a,button').allTextContents(),['浏览','授权','编辑'])
  data.registries[0].health='healthy'
  await page.clock.fastForward(60000)
  await health.getByText('健康',{exact:true}).waitFor()
  assert.equal(await health.textContent(),'健康')
  assert.equal(await health.locator('[title]').count(),0)
  assert.equal(writes.length,2)
  await button(actions,'授权').click()
  const teamList = modal.locator('.oci-team-row span')
  assert.deepEqual(await teamList.allTextContents(),['Alpha','Beta'])
  assert.equal(await button(modal,'Alpha').getAttribute('aria-pressed'),'true')
  const empty = modal.getByText('NULL',{exact:true})
  await empty.waitFor()
  assert.ok(await button(modal,'确认授权').isDisabled())
  assert.equal(writes.length,2)
  const namespace = modal.getByLabel('搜索命名空间',{exact:true})
  await button(modal,'添加 release').waitFor()
  assert.deepEqual(await modal.locator('.oci-option').allTextContents(),['release','source'])
  await namespace.fill('sou')
  assert.deepEqual(await modal.locator('.oci-option').allTextContents(),['source'])
  await button(modal,'添加 source').click()
  assert.ok(await empty.isHidden())
  await button(modal,'移除 source').click()
  await empty.waitFor()
  await button(modal,'添加 release').click()
  assert.equal(await modal.locator('.oci-chip code').innerText(),'release')
  assert.equal(await modal.getByRole('checkbox').count(),0)
  await button(modal,'确认授权').click()
  assert.equal(writes.length,2)
  await modal.locator('.oci-target').getByText('Alpha').waitFor()
  await modal.locator('.oci-adding').getByText('release').waitFor()
  await button(modal,'确认生效').click()
  await row(root,registry.name).locator('.oci-team').getByText('Alpha').waitFor()
  assert.deepEqual(writes[2],['PATCH',path+'/grants',{team_id:alpha,namespaces:['release'],revoke_ids:[]}])
  await button(root,'编辑').click()
  assert.ok(await button(modal,'删除仓库').isDisabled())
  await button(modal,'取消').click()
  assert.equal(await button(root,'复制镜像').count(),0)
  await browseLink(root).click()
  await inventory(page).getByText('stable',{exact:true}).waitFor()
  assert.equal(await modal.count(),0)
  assert.equal(await page.locator('#registry-current').innerText(),registry.name)
  assert.equal(await page.getByLabel('切换 Container Registry（镜像仓库）').count(),0)
  assert.deepEqual(reads.filter(r=>r.path===path+'/snapshot').map(r=>r.query),[{}])
  await backToRegistries(page)
  const access = row(root,registry.name).locator('[data-label="团队 / 命名空间"]')
  await access.getByText('Alpha',{exact:true}).click()
  await access.getByText('release',{exact:true}).click()
  assert.equal(await access.locator('button,a,input,select,[role="button"],[contenteditable]').count(),0)
  assert.equal(await modal.count(),0)
  await button(root,'授权').click()
  await button(modal,'Alpha').click()
  await button(modal,'移除 release').click()
  await button(modal,'确认授权').click()
  await modal.locator('.oci-revoking').getByText('release').waitFor()
  assert.equal(writes.length,3)
  await button(modal,'确认生效').click()
  await root.getByText('未授权').waitFor()
  await button(root,'编辑').click()
  const remove = button(modal.locator('header'),'删除仓库')
  assert.equal(await remove.textContent(),'删除仓库')
  assert.ok((await remove.boundingBox()).x > (await modal.getByRole('heading').boundingBox()).x)
  await remove.click()
  await button(modal,'取消').click()
  assert.equal(writes.length,4)
  await button(root,'编辑').click()
  await remove.click()
  await button(modal,'确认删除').click()
  await root.getByText('暂无平台仓库。').waitFor()
  assert.deepEqual(writes.slice(3),[
    ['PATCH',path+'/grants',{team_id:alpha,namespaces:[],revoke_ids:[grant.id]}],
    ['DELETE',path,{expected_version:2}]
  ])
})

test('platform registries: grant offers scoped namespaces and accepts custom paths without a catalog',async t=>{
  const {page,get,on,writes,reads} = await fixture(t)
  const root = page.locator('#platform-registries'), modal = dialog(page)
  const path = registryURL+'/prod'
  let scope = ['nano-space','adcp-space']
  get(registryURL,()=>({registries:[{...registry,sync_namespaces:scope}]}))
  on('GET',path+'/content',()=>({status:503,error:'unavailable'}))
  on('PATCH',path+'/grants',()=>({data:{}}))
  await page.goto('/admin/registries')
  await button(root,'授权').click()
  const namespace = modal.getByLabel('搜索命名空间',{exact:true})
  assert.ok(await button(modal,'添加 nano-space').isEnabled())
  assert.deepEqual(await modal.locator('.oci-option').allTextContents(),['adcp-space','nano-space'])
  assert.equal(reads.some(r=>r.path===path+'/content'),false)
  await button(modal,'取消').click()
  scope = []
  await Promise.all([
    page.waitForResponse(r=>r.url().endsWith(registryURL)),
    button(root,'刷新').click()
  ])
  await root.locator('[data-label="同步范围"]').getByText('ALL').waitFor()
  await button(root,'授权').click()
  assert.ok(await button(modal,'确认授权').isDisabled())
  assert.equal(writes.length,0)
  await modal.getByLabel('搜索团队').fill('be')
  await button(modal,'Beta').click()
  await modal.getByText(/本地目录读取失败/).waitFor()
  await namespace.fill('custom/project')
  await namespace.press('Enter')
  assert.equal(await modal.locator('.oci-chip code').innerText(),'custom/project')
  await button(modal,'确认授权').click()
  await button(modal,'确认生效').click()
  await modal.waitFor({state:'hidden'})
  assert.deepEqual(writes,[['PATCH',path+'/grants',{team_id:beta,namespaces:['custom/project'],revoke_ids:[]}]])
})

test('platform registries: pending tags move between lists, reset by team and submit together',async t=>{
  const {page,get,on,writes} = await fixture(t)
  const root = page.locator('#platform-registries'), modal = dialog(page)
  const path = registryURL+'/prod/grants'
  const scope = ['adcp-space','nano-space','release']
  get(registryURL,()=>({registries:[{...registry,sync_namespaces:scope}],grants:[grant]}))
  on('PATCH',path,()=>writes.length===1 ? {status:409,error:'授权冲突'} : {data:[]})
  await page.goto('/admin/registries')
  await button(root,'授权').click()
  const granted = modal.locator('.oci-granted'), options = modal.locator('.oci-option')
  await button(modal,'Alpha').click()
  await granted.getByText('release').waitFor()
  assert.deepEqual(await options.allTextContents(),['adcp-space','nano-space'])
  await button(modal,'添加 adcp-space').click()
  await granted.getByText('待新增').waitFor()
  await button(modal,'Beta').click()
  assert.equal(await granted.locator('.oci-chip').count(),0)
  assert.deepEqual(await options.allTextContents(),scope)
  await granted.getByText('NULL').waitFor()
  await button(modal,'Alpha').click()
  await button(modal,'添加 adcp-space').click()
  await button(modal,'添加 nano-space').click()
  assert.deepEqual(await granted.locator('code').allTextContents(),['release','adcp-space','nano-space'])
  assert.equal(await granted.getByText('待新增').count(),2)
  assert.equal(await options.count(),0)
  await button(granted,'移除 nano-space').click()
  await button(modal,'添加 nano-space').click()
  await button(granted,'移除 release').click()
  await options.getByText('待撤销').waitFor()
  await button(modal,'添加 release').click()
  await granted.locator('.oci-active').getByText('release').waitFor()
  await button(granted,'移除 release').click()
  await button(modal,'确认授权').click()
  assert.deepEqual(await modal.locator('.oci-adding code').allTextContents(),['adcp-space','nano-space'])
  await modal.locator('.oci-revoking').getByText('release').waitFor()
  await button(modal,'返回修改').click()
  assert.equal(await granted.getByText('待新增').count(),2)
  await options.getByText('待撤销').waitFor()
  assert.equal(writes.length,0)
  await button(modal,'确认授权').click()
  await button(modal,'确认生效').click()
  await modal.getByText('授权冲突').waitFor()
  await button(modal,'确认生效').click()
  await modal.waitFor({state:'hidden'})
  assert.deepEqual(writes[1],['PATCH',path,{team_id:alpha,namespaces:['adcp-space','nano-space'],revoke_ids:[grant.id]}])
})

test('platform registries: stack sync namespaces and group interleaved grants by team',async t=>{
  const {page,get,writes} = await fixture(t)
  const sync_namespaces = ['dev','qa','prod']
  const grants = [
    {...grant,namespace:'dev'},
    {...grant,id:id(22),team_id:beta,namespace:'qa'},
    {...grant,id:id(23),namespace:'prod'}
  ]
  get(registryURL,()=>({registries:[{...registry,sync_namespaces}],grants}))
  await page.goto('/admin/registries')
  const entry = row(page.locator('#platform-registries'),registry.name)
  const scope = entry.locator('.oci-projects code'), teams = entry.locator('.oci-grants .oci-team')
  await teams.first().waitFor()
  assert.deepEqual(await scope.allTextContents(),sync_namespaces)
  assert.deepEqual(await teams.allTextContents(),['Alpha','Beta'])
  const groups = entry.locator('.oci-grant-namespaces')
  assert.deepEqual(await groups.nth(0).locator('code').allTextContents(),['dev','prod'])
  assert.deepEqual(await groups.nth(1).locator('code').allTextContents(),['qa'])
  for (const fields of [scope,teams]) {
    assert.ok(await fields.evaluateAll(els=>els.every((el,i)=>!i ||
      el.getBoundingClientRect().top>=els[i-1].getBoundingClientRect().bottom)))
  }
  assert.deepEqual(writes,[])
})

test('platform registries: legacy permissions show the same namespace tags without changes',async t=>{
  const {page,get,writes} = await fixture(t)
  const modal = dialog(page)
  const second = {...grant,id:id(88),namespace:'docs',writable:false}
  get(registryURL,()=>({registries:[{...registry,sync_namespaces:['release','docs']}],grants:[grant,second]}))
  await page.goto('/admin/registries')
  await button(page.locator('#platform-registries'),'授权').click()
  assert.deepEqual(await modal.locator('.oci-active code').allTextContents(),['release','docs'])
  assert.equal(await modal.getByRole('checkbox').count(),0)
  assert.doesNotMatch(await modal.innerText(),/只读|COPY/)
  assert.ok(await button(modal,'确认授权').isDisabled())
  assert.equal(writes.length,0)
})

test('platform registries: long team and namespace lists scroll independently of the confirmation bar',async t=>{
  const {page,get,writes} = await fixture(t,{width:1280})
  const modal = dialog(page)
  const manyTeams = Array.from({length:30},(_,i)=>({id:id(100+i),name:'Engineering-'+i,slug:'eng-'+i,status:'active'}))
  const names = Array.from({length:120},(_,i)=>'namespace-'+String(i).padStart(3,'0'))
  names.unshift('a'.repeat(200))
  const grants = names.slice(0,15).map((namespace,i)=>({...grant,namespace,id:id(200+i),team_id:manyTeams[0].id}))
  get(admin+'/teams',()=>manyTeams)
  get(registryURL,()=>({registries:[{...registry,sync_namespaces:names}],grants}))
  await page.setViewportSize({width:1280,height:720})
  await page.goto('/admin/registries')
  await button(page.locator('#platform-registries'),'授权').click()
  const confirm = button(modal,'确认授权')
  const initial = await confirm.boundingBox()
  for (const selector of ['.oci-team-list','.oci-granted','.oci-options']) {
    assert.ok(await modal.locator(selector).evaluate(el=>el.scrollWidth<=el.clientWidth && el.scrollHeight>el.clientHeight))
  }
  await modal.getByLabel('搜索命名空间').fill('119')
  await button(modal,'添加 namespace-119').click()
  assert.deepEqual(await confirm.boundingBox(),initial)
  assert.ok(await modal.evaluate(el=>el.scrollHeight<=el.clientHeight && el.scrollWidth<=el.clientWidth))
  await modal.getByLabel('搜索团队').fill('eng-29')
  await button(modal,'Engineering-29').click()
  assert.ok(await confirm.isDisabled())
  await button(modal,'关闭').click()
  assert.equal(writes.length,0)
})

test('platform registries: revocation outside sync scope requires explicit confirmation',async t=>{
  const {page,get,on,writes} = await fixture(t)
  const root = page.locator('#platform-registries'), modal = dialog(page)
  get(registryURL,()=>({registries:[{...registry,sync_namespaces:['nano-space']}],grants:[grant]}))
  const path = registryURL+'/prod/grants'
  on('PATCH',path,()=>({data:[]}))
  await page.goto('/admin/registries')
  await button(root,'授权').click()
  await button(modal,'Alpha').click()
  await button(modal,'移除 release').click()
  await modal.locator('.oci-granted').getByText('NULL').waitFor()
  await button(modal,'添加 release').waitFor()
  await button(modal,'确认授权').click()
  await modal.locator('.oci-review-list').getByText('撤销').waitFor()
  assert.equal(writes.length,0)
  await button(modal,'确认生效').click()
  await modal.waitFor({state:'hidden'})
  assert.deepEqual(writes,[['PATCH',path,{team_id:alpha,namespaces:[],revoke_ids:[grant.id]}]])
})

test('platform registries: create, edit and clear Harbor sync scope independently of team grants',async t=>{
  const {page,get,on,writes} = await fixture(t)
  const root = page.locator('#platform-registries'), modal = dialog(page)
  const projects = modal.getByLabel('Namespace',{exact:true})
  const chips = modal.locator('.oci-chip code')
  const scope = row(root,registry.name).locator('[data-label="同步范围"]')
  const grants = row(root,registry.name).locator('[data-label="团队 / 命名空间"]')
  const path = registryURL+'/prod'
  let registries = []
  get(registryURL,()=>({registries,grants:[grant],copies:[]}))
  const save = ()=>{
    const {sync_namespaces,expected_version} = writes.at(-1)[2]
    registries = [{...registry,sync_namespaces,version:expected_version+1}]
    return {data:{}}
  }
  on('POST',registryURL,save)
  on('PUT',path,save)
  await page.setViewportSize({width:1280,height:720})
  await page.goto('/admin/registries')
  await button(root,'新增仓库').click()
  assert.equal(await modal.getByRole('radio').count(),0)
  const add = button(modal,'添加 Namespace')
  const all = modal.getByText('ALL',{exact:true})
  await all.waitFor()
  assert.ok(await all.evaluate(el=>el.tagName==='CODE' && !el.isContentEditable))
  assert.equal(await button(modal,'移除 ALL').count(),0)
  assert.ok(await projects.isHidden())
  const hint = modal.getByText('（留空就同步全部命名空间）',{exact:true})
  await hint.waitFor()
  assert.ok(await hint.evaluate(el=>el.previousElementSibling.textContent==='Namespace'))
  assert.ok(await all.evaluate(el=>el.nextElementSibling.title==='添加 Namespace' && !el.classList.contains('inactive')))
  await modal.getByLabel('仓库名称').fill(registry.name)
  await modal.getByLabel('仓库地址').fill(registry.endpoint)
  assert.ok(await modal.evaluate(el=>el.scrollWidth<=el.clientWidth && el.scrollHeight<=el.clientHeight))
  await add.click()
  assert.ok(await projects.evaluate(el=>el===document.activeElement))
  await projects.fill('discard')
  await projects.press('Escape')
  assert.ok(await modal.isVisible())
  assert.ok(await projects.isHidden())
  await add.click()
  for (const invalid of ['nano-space/api', 'nano-space, ADCP', '-demo', 'a..b', 'demo_', 'a'.repeat(201)]) {
    await projects.fill(invalid)
    await button(modal,'保存配置').click()
    await modal.getByRole('alert').getByText(/Namespace/).waitFor()
    assert.equal(await projects.inputValue(),invalid)
    assert.equal(await chips.count(),0)
    assert.equal(writes.length,0)
  }
  const names = ['nano-space','adcp-space','qa_2','dev.1','stage','prod']
  await projects.fill('nano-space')
  await projects.press('Enter')
  assert.ok(await all.isVisible())
  assert.ok(await all.evaluate(el=>getComputedStyle(el).textDecorationLine==='line-through'))
  assert.ok(await add.evaluate(el=>el.previousElementSibling.classList.contains('oci-chip')))
  await add.click()
  await projects.fill('adcp-space')
  await button(modal,'确认添加').click()
  assert.deepEqual(await chips.allTextContents(),names.slice(0,2))
  await add.click()
  await projects.evaluate(input=>{
    const clipboardData = new DataTransfer()
    clipboardData.setData('text/plain','nano-space，qa_2\ndev.1, adcp-space nano-space')
    input.dispatchEvent(new ClipboardEvent('paste',{clipboardData,bubbles:true,cancelable:true}))
  })
  assert.deepEqual(await chips.allTextContents(),names.slice(0,4))
  await projects.fill('stage')
  await projects.blur()
  assert.deepEqual(await chips.allTextContents(),names.slice(0,5))
  assert.equal(writes.length,0)
  await add.click()
  await projects.fill('prod')
  await button(modal,'保存配置').click()
  await scope.getByText('prod',{exact:true}).waitFor()
  assert.deepEqual(await scope.locator('code').allTextContents(),names)
  assert.deepEqual(writes[0],['POST',registryURL,{category:'image',name:registry.name,endpoint:registry.endpoint,
    username:'',password:'',sync_namespaces:names,expected_version:0}])
  assert.equal(await grants.locator('code').textContent(),grant.namespace)
  await button(root,'编辑').click()
  assert.deepEqual(await chips.allTextContents(),names)
  for (const name of names.slice(2)) await button(modal,'移除 '+name).click()
  await button(modal,'保存配置').click()
  await scope.getByText('prod',{exact:true}).waitFor({state:'hidden'})
  assert.deepEqual(await scope.locator('code').allTextContents(),names.slice(0,2))
  assert.deepEqual(writes[1],['PUT',path,{...writes[0][2],sync_namespaces:names.slice(0,2),expected_version:1}])
  await page.setViewportSize({width:390,height:844})
  await button(root,'编辑').click()
  assert.ok(await modal.evaluate(el=>el.scrollWidth<=el.clientWidth))
  await button(modal,'移除 nano-space').click()
  assert.ok(await all.evaluate(el=>el.classList.contains('inactive')))
  await button(modal,'移除 adcp-space').click()
  await all.waitFor()
  assert.ok(await all.evaluate(el=>!el.classList.contains('inactive')))
  assert.equal(await chips.count(),0)
  await hint.waitFor()
  await button(modal,'保存配置').click()
  await scope.getByText('ALL',{exact:true}).waitFor()
  assert.equal(await scope.textContent(),'ALL')
  assert.deepEqual(writes[2],['PUT',path,{...writes[0][2],sync_namespaces:[],expected_version:2}])
  assert.equal(await grants.locator('code').textContent(),grant.namespace)
})

test('platform registries: Namespace limits count unique tags including pending input',async t=>{
  const {page,get,on,writes} = await fixture(t)
  const names = Array.from({length:127},(_,i)=>'space-'+i)
  get(registryURL,()=>({registries:[{...registry,sync_namespaces:names}]}))
  on('PUT',registryURL+'/prod',()=>({data:{}}))
  await page.goto('/admin/registries')
  await button(page.locator('#platform-registries'),'编辑').click()
  const modal = dialog(page), projects = modal.getByLabel('Namespace',{exact:true})
  const longest = 'x'.repeat(200)
  await button(modal,'添加 Namespace').click()
  await projects.fill('space-0 '+longest)
  await projects.press('Enter')
  assert.equal(await modal.locator('.oci-chip').count(),128)
  assert.ok(await modal.evaluate(el=>el.scrollWidth<=el.clientWidth && el.scrollHeight<=el.clientHeight))
  await button(modal,'添加 Namespace').click()
  await projects.fill('extra')
  await button(modal,'保存配置').click()
  await modal.getByRole('alert').getByText(/128/).waitFor()
  assert.equal(writes.length,0)
  await projects.fill('space-0')
  await button(modal,'保存配置').click()
  await modal.waitFor({state:'hidden'})
  assert.deepEqual(writes[0][2].sync_namespaces,[...names,longest])
})

test('platform inventory: category overview and copy polling belong to separate pages',async t=>{
  const {page,get,reads,writes} = await fixture(t)
  const root = page.locator('#platform-registries'), list = page.locator('#image-registries')
  const task = {...copyTask}
  const registries = [{...registry,health:'healthy'},{...unhealthy,key:'west',name:'West'},{...registry,key:'backup',name:'Backup'}]
  const grants = [grant,{...grant,namespace:'docs'},{...grant,registry_key:'west',team_id:beta}]
  get(registryURL,()=>({registries,grants,copies:[task]}))
  get(registryURL+'/prod/snapshot',()=>snapshot)
  await page.clock.install()
  await page.goto('/admin/registries')
  const summary = root.locator('.oci-category-summary[data-category=image]')
  await summary.waitFor()
  assert.deepEqual(await summary.locator('div strong').allTextContents(),['3','1','1','1','2'])
  assert.equal(await root.locator('.oci-task').count(),0)
  const calls = ()=>reads.filter(r=>r.path===registryURL).length
  const initial = calls()
  await page.clock.fastForward(3200)
  assert.equal(calls(),initial)
  await summary.getByRole('link',{name:'Container Registry（镜像仓库）'}).click()
  await list.getByText('排队中').waitFor()
  assert.equal(await list.locator('.oci-task').count(),1)
  await list.getByText('任务详情').click()
  await list.getByText(task.id,{exact:true}).waitFor()
  assert.equal(await button(list,'取消任务').count(),0)
  task.status='succeeded'
  await page.clock.fastForward(3200)
  await list.getByText('已完成').waitFor()
  await list.getByText(task.id,{exact:true}).waitFor()
  task.status='running'
  await button(list,'刷新复制任务').click()
  await list.getByText('复制中').waitFor()
  await list.getByRole('link',{name:registry.name}).click()
  await inventory(page).getByText('stable',{exact:true}).waitFor()
  assert.equal(await inventory(page).locator('.oci-task').count(),0)
  const after = calls()
  await page.clock.fastForward(3200)
  assert.equal(calls(),after)
  assert.deepEqual(writes,[])
})

test('platform inventory: dedicated route, registry picker, history and unknown keys',async t=>{
  const {page,get,reads} = await fixture(t)
  const images = '/admin/registries/images'
  const second = {...registry,key:'backup',name:'备用 Harbor',endpoint:'https://backup.example'}
  get(registryURL,()=>({registries:[registry,second]}))
  get(registryURL+'/prod/snapshot',()=>snapshot)
  get(registryURL+'/backup/snapshot',()=>({...snapshot,items:[{repository:'dev/backup',tags:['v1']}]}))
  const list = page.locator('#image-registries')
  await page.goto('/admin/registries')
  await page.locator('#platform-registries').getByRole('link',{name:'Container Registry（镜像仓库）'}).click()
  await list.getByRole('link',{name:registry.name}).waitFor()
  assert.equal(new URL(page.url()).pathname,images)
  assert.equal(await page.locator('h1:visible').innerText(),'Container Registry（镜像仓库）')
  assert.equal(await page.locator('#registry-list-title').isVisible(),true)
  assert.ok(!reads.some(r=>r.path.endsWith('/snapshot')))
  await list.getByRole('link',{name:registry.name}).click()
  const content = inventory(page), picker = page.getByLabel('切换 Container Registry（镜像仓库）')
  await content.getByText('stable',{exact:true}).waitFor()
  assert.equal(new URL(page.url()).pathname,images+'/detail')
  assert.equal(await page.locator('h1:visible').innerText(),registry.name)
  assert.ok(await list.isHidden())
  assert.equal(await page.locator('#page-group').innerText(),'平台服务')
  assert.deepEqual(await page.locator('#registry-trail a').allTextContents(),['制品仓库管理','Container Registry（镜像仓库）'])
  assert.equal(await page.locator('#platform-navigation .active').innerText(),'制品仓库管理')
  await picker.selectOption('backup')
  await content.getByRole('cell',{name:'backup',exact:true}).waitFor()
  assert.equal(await page.locator('h1:visible').innerText(),second.name)
  assert.equal(new URL(page.url()).search,'?registry_key=backup')
  assert.equal(await content.getByText('stable',{exact:true}).count(),0)
  await page.reload()
  await content.getByRole('cell',{name:'backup',exact:true}).waitFor()
  assert.equal(await picker.inputValue(),'backup')
  await page.goBack()
  await content.getByText('stable',{exact:true}).waitFor()
  await page.goForward()
  await content.getByRole('cell',{name:'backup',exact:true}).waitFor()
  await page.locator('#registry-trail a').last().click()
  await list.getByText('备用 Harbor').waitFor()
  assert.equal(await browseLink(list).count(),2)
  assert.ok(await content.isHidden())
  assert.equal(new URL(page.url()).pathname,images)
  assert.equal(await picker.count(),0)
  await page.goto(images+'?registry_key=missing')
  await content.getByText('Container Registry（镜像仓库） 不存在或已移除。').waitFor()
  assert.equal(new URL(page.url()).pathname,images+'/detail')
  assert.ok(!reads.some(r=>r.path.includes('/missing/snapshot')))
})

test('platform inventory: browse all snapshot paths, search and read tags without live reads',async t=>{
  const {page,get,reads,writes} = await fixture(t)
  checkSnapshotTraffic(t,page,reads,registryURL)
  get(registryURL,()=>({registries:[registry],grants:[grant],copies:[]}))
  get(registryURL+'/prod/snapshot',()=>snapshot)
  await page.goto('/admin/registries')
  assert.ok(!routes.some(r=>r.path==='/admin/artifacts'))
  assert.equal(await page.locator('[href="/admin/artifacts"],[data-page="/admin/artifacts"]').count(),0)
  assert.equal(await page.getByText('制品中心',{exact:true}).count(),0)
  await browseLink(page.locator('#platform-registries')).click()
  const content = inventory(page), search = inventorySearch(page)
  await content.getByRole('cell',{name:'private',exact:true}).waitFor()
  assert.equal(await content.locator('details, tbody select').count(),0)
  const filter = content.getByRole('combobox',{name:'筛选镜像命名空间'})
  const names = content.getByRole('combobox',{name:'筛选镜像名称'})
  assert.deepEqual(await content.locator('.oci-inventory-bar :is(select,input):visible').evaluateAll(
    fields=>fields.map(field=>field.getAttribute('aria-label'))),
  ['筛选镜像命名空间','筛选镜像名称'])
  assert.deepEqual(await filter.locator('option').allTextContents(),['全部命名空间','1 · release','1 · release2','2 · source'])
  assert.deepEqual(await names.locator('option').allTextContents(),['全部镜像名称','3 · api','1 · private'])
  assert.deepEqual(await content.locator('.oci-overview strong').allTextContents(),['3','4','3'])
  await content.getByText('v2',{exact:true}).waitFor()
  assert.equal(await content.locator('tbody tr').count(),4)
  await filter.selectOption('release')
  assert.deepEqual(await names.locator('option').allTextContents(),['全部镜像名称','1 · api'])
  await names.selectOption('api')
  assert.equal(await content.locator('tbody tr').count(),1)
  await search.fill('rc1')
  await content.getByText('没有匹配的镜像。').waitFor()
  await filter.selectOption('release2')
  assert.equal(await names.inputValue(),'')
  assert.deepEqual(await names.locator('option').allTextContents(),['全部镜像名称','1 · private'])
  await content.getByRole('cell',{name:'private',exact:true}).waitFor()
  await filter.selectOption('')
  await search.fill('BASE')
  await content.getByText('没有匹配的镜像。').waitFor()
  assert.equal(await button(content,'复制仓库路径').count(),0)
  await search.fill('rc1')
  assert.equal(await content.locator('tbody tr').count(),1)
  await content.getByRole('cell',{name:'private',exact:true}).waitFor()
  await content.getByText('rc1',{exact:true}).waitFor()
  assert.equal(await button(content,'复制 rc1').count(),0)
  await search.fill('missing')
  await content.getByText('没有匹配的镜像。').waitFor()
  assert.equal(reads.filter(r=>r.path.endsWith('/snapshot')).length,1)
  assert.deepEqual(writes,[])
})

test('platform inventory: empty tags never create a row, latest is visible only when present',async t=>{
  const {page,get} = await fixture(t)
  const items = [{repository:'demo/archive/base',tags:['',null,'  ']},{repository:'demo/web',tags:null}]
  get(registryURL,()=>({registries:[registry]}))
  get(registryURL+'/prod/snapshot',()=>({...snapshot,items}))
  await page.goto('/admin/registries/images/detail?registry_key=prod')
  const content = inventory(page)
  await content.getByText('暂无带 Tag 的镜像。').waitFor()
  assert.deepEqual(await content.locator('.oci-overview strong').allTextContents(),['0','0','0'])
  assert.equal(await button(content,'复制镜像地址').count(),0)
  assert.ok(await content.getByLabel('筛选镜像子路径').isHidden())
  items.push({repository:'base',tags:['','latest','  ']})
  await page.reload()
  await content.getByText('latest',{exact:true}).waitFor()
  await content.getByLabel('筛选镜像命名空间').selectOption('/')
  assert.deepEqual(await content.locator('td').allTextContents(),['—','base','latest',''])
  assert.deepEqual(await content.locator('.oci-overview strong').allTextContents(),['1','1','0'])
})

test('platform inventory: one row per tag with a separate copyable image address',async t=>{
  const {page,get,reads} = await fixture(t)
  checkSnapshotTraffic(t,page,reads,registryURL)
  const items = [
    {repository:'astro/services/backend',artifact_count:4,tags:['main','1.1','1.2','1.3','1.4']},
    {repository:'astro/web',artifact_count:0,tags:null},
    {repository:'demo/api',artifact_count:2,tags:[],pending:true}
  ]
  get(registryURL,()=>({registries:[registry],grants:[],copies:[]}))
  get(registryURL+'/prod/snapshot',()=>({...snapshot,items}))
  await page.goto('/admin/registries')
  await browseLink(page.locator('#platform-registries')).click()
  const content = inventory(page), search = inventorySearch(page)
  const ref = 'registry.example:5000/astro/services/backend:1.4'
  await content.getByText('main',{exact:true}).waitFor()
  const counts = content.locator('.oci-overview strong')
  assert.deepEqual(await counts.allTextContents(),['1','5','1'])
  assert.deepEqual(await content.locator('th').allTextContents(),['镜像命名空间','镜像名称','镜像 Tag','镜像'])
  assert.equal(await content.locator('tbody tr').count(),5)
  await page.locator('#registry-detail-meta').getByText(/1 项标签待同步/).waitFor()
  assert.deepEqual(await content.getByLabel('筛选镜像名称').locator('option').allTextContents(),['全部镜像名称','5 · backend'])
  await content.getByLabel('筛选镜像命名空间').selectOption('astro')
  const subpaths = content.getByLabel('筛选镜像子路径')
  assert.deepEqual(await subpaths.locator('option').allTextContents(),['全部子路径','5 · services'])
  await subpaths.selectOption('services')
  assert.deepEqual(await content.getByLabel('筛选镜像名称').locator('option').allTextContents(),['全部镜像名称','5 · backend'])
  await content.getByLabel('筛选镜像名称').selectOption('backend')
  assert.deepEqual(await content.locator('td:nth-child(3)').allTextContents(),items[0].tags)
  assert.equal(await button(content,'复制镜像地址').count(),5)
  await search.fill(ref)
  assert.deepEqual(await content.locator('td').allTextContents(),['astro','services/backend','1.4',''])
  const widths = await content.locator('td').evaluateAll(cells=>cells.map(cell=>cell.offsetWidth))
  assert.ok(widths[3]<=100 && widths[1]>widths[3]*3 && widths[2]>widths[3]*3)
  assert.equal(await content.locator('.oci-image-tag').getAttribute('title'),'1.4')
  await page.evaluate(()=>Object.defineProperty(navigator,'clipboard',{value:{writeText:async value=>{window.copied=value}}}))
  await button(content,'复制镜像地址').click()
  assert.equal(await page.evaluate(()=>window.copied),ref)
  await content.getByText('已复制',{exact:true}).waitFor()
  assert.deepEqual(await content.locator('td').evaluateAll(cells=>cells.map(cell=>cell.offsetWidth)),widths)
  assert.deepEqual(await counts.allTextContents(),['1','5','1'])
  assert.equal(reads.filter(r=>r.path.endsWith('/snapshot')).length,1)
})

test('platform inventory: copy fallback reports the actual result and restores the button',async t=>{
  const {page,get} = await fixture(t)
  get(registryURL,()=>({registries:[registry]}))
  get(registryURL+'/prod/snapshot',()=>snapshot)
  await page.clock.install()
  await page.goto('/admin/registries/images/detail?registry_key=prod')
  const content = inventory(page), copy = button(row(content,'v1'),'复制镜像地址')
  await copy.waitFor()
  await page.evaluate(()=>{
    Object.defineProperty(navigator,'clipboard',{value:undefined})
    document.execCommand = cmd=>{
      window.copied = document.activeElement.value
      return cmd==='copy'
    }
  })
  await copy.click()
  await copy.getByText('已复制',{exact:true}).waitFor()
  assert.equal(await page.evaluate(()=>window.copied),source)
  assert.equal(await content.locator('textarea').count(),0)
  await page.clock.fastForward(2000)
  assert.equal(await copy.innerText(),'')
  await page.evaluate(()=>{document.execCommand=()=>false})
  await copy.click()
  await copy.getByText('复制失败',{exact:true}).waitFor()
  assert.equal(await content.locator('textarea').count(),0)
})

test('platform inventory: namespace, complete subpath and terminal name count tags',async t=>{
  const {page,get,reads} = await fixture(t)
  checkSnapshotTraffic(t,page,reads,registryURL)
  const items = [
    {repository:'docker.io/library/nginx',tags:['latest']},
    {repository:'public/docker.io/library/nginx',tags:['v1','v2']},
    {repository:'public/docker.io/library/redis',tags:['7']},
    {repository:'public/nginx',tags:['main']},
    {repository:'demo/web',tags:['stable']}
  ]
  get(registryURL,()=>({registries:[registry]}))
  get(registryURL+'/prod/snapshot',()=>({...snapshot,items}))
  await page.goto('/admin/registries/images/detail?registry_key=prod')
  const content = inventory(page)
  await content.getByText('library/nginx',{exact:true}).waitFor()
  const ns = content.getByLabel('筛选镜像命名空间'), paths = content.getByLabel('筛选镜像子路径')
  const names = content.getByLabel('筛选镜像名称')
  const labels = select=>select.locator('option').allTextContents()
  assert.deepEqual(await labels(ns),['全部命名空间','1 · demo','1 · docker.io','4 · public'])
  assert.deepEqual(await labels(paths),['全部子路径','3 · docker.io/library','1 · library'])
  assert.deepEqual(await labels(names),['全部镜像名称','4 · nginx','1 · redis','1 · web'])
  await ns.selectOption('docker.io')
  assert.deepEqual(await labels(paths),['全部子路径','1 · library'])
  assert.deepEqual(await labels(names),['全部镜像名称','1 · nginx'])
  await paths.selectOption('library')
  await ns.selectOption('public')
  assert.equal(await paths.inputValue(),'')
  assert.deepEqual(await labels(paths),['全部子路径','3 · docker.io/library'])
  assert.deepEqual(await labels(names),['全部镜像名称','3 · nginx','1 · redis'])
  await paths.selectOption('docker.io/library')
  assert.deepEqual(await labels(names),['全部镜像名称','2 · nginx','1 · redis'])
  await names.selectOption('nginx')
  assert.equal(await content.locator('tbody tr').count(),2)
  await inventorySearch(page).fill(':v2')
  assert.deepEqual(await content.locator('.oci-image-name').allTextContents(),['docker.io/library/nginx'])
  await inventorySearch(page).fill('')
  await ns.selectOption('demo')
  assert.ok(await paths.isHidden())
  assert.equal(await names.inputValue(),'')
  assert.deepEqual(await content.locator('.oci-image-name').allTextContents(),['web'])
  assert.equal(reads.filter(r=>r.path.endsWith('/snapshot')).length,1)
})

test('platform inventory: counts have fixed width and cap only the displayed number',async t=>{
  const {page,get} = await fixture(t)
  const items = [
    {repository:'astro/services/jobs/worker',tags:Array.from({length:1001},(_,i)=>'v'+i)},
    {repository:'astro/web',tags:['main']}
  ]
  get(registryURL,()=>({registries:[registry]}))
  get(registryURL+'/prod/snapshot',()=>({...snapshot,items}))
  await page.goto('/admin/registries/images/detail?registry_key=prod')
  const content = inventory(page), names = content.getByLabel('筛选镜像名称')
  await content.getByText('services/jobs/worker',{exact:true}).first().waitFor()
  await names.selectOption('web')
  const badge = names.locator('selectedcontent .oci-filter-count')
  const width = (await badge.boundingBox()).width
  assert.ok(width>0)
  await names.selectOption('worker')
  assert.equal(await badge.innerText(),'999')
  assert.equal((await badge.boundingBox()).width,width)
  assert.equal(await names.getAttribute('title'),'1,001 · worker')
  for (const [level,key,total] of [['命名空间','astro','1,002'],['子路径','services/jobs','1,001']]) {
    const select = content.getByLabel('筛选镜像'+level)
    await select.selectOption(key)
    assert.equal(await select.locator('selectedcontent').textContent(),'999 · '+key)
    assert.equal((await select.locator('selectedcontent .oci-filter-count').boundingBox()).width,width)
    assert.equal(await select.getAttribute('title'),total+' · '+key)
  }
  await inventorySearch(page).fill(':v1000')
  assert.equal(await content.locator('.oci-image-tag').innerText(),'v1000')
})

test('platform inventory: size filters for the widest option and align search and sync to the right',async t=>{
  const {page,get} = await fixture(t)
  const keys = ['long-project-namespace-name','journey/production/services','rock-server-testing-long-repo']
  const items = [{repository:keys.join('/'),tags:['v1']},{repository:'public/library/nginx',tags:['latest']}]
  get(registryURL,()=>({registries:[registry]}))
  get(registryURL+'/prod/snapshot',()=>({...snapshot,items}))
  await page.goto('/admin/registries/images/detail?registry_key=prod')
  const content = inventory(page), filters = content.locator('.oci-inventory-filter')
  await content.getByText('library/nginx',{exact:true}).waitFor()
  await page.evaluate(()=>document.fonts.ready)
  const widths = ()=>filters.evaluateAll(els=>els.map(el=>el.offsetWidth))
  const initial = await widths()
  const header = page.locator('#registry-detail-meta')
  for (const [i,key] of keys.entries()) await filters.nth(i).selectOption(key)
  assert.deepEqual(await widths(),initial)
  for (const width of [1440,1280]) {
    await page.setViewportSize({width,height:900})
    const sync = await button(header,'手动同步').boundingBox()
    const overview = await content.locator('.oci-overview').boundingBox()
    const search = await header.locator('.oci-search').boundingBox()
    assert.ok(sync.y+sync.height<=overview.y)
    assert.ok(Math.abs(search.y-sync.y)<=1 && search.x+search.width<=sync.x)
    assert.ok(sync.x-search.x-search.width<=12)
    assert.ok(search.width>=160 && search.width<=190)
    assert.ok(await filters.evaluateAll(els=>els.every(el=>{
      const text = el.querySelector('selectedcontent .oci-filter-value')
      return el.offsetHeight===36 && text.scrollWidth<=text.clientWidth && text.clientHeight<=24
    })))
  }
  await filters.first().selectOption('public')
  const scoped = await widths()
  assert.ok(scoped[1]<initial[1] && scoped[2]<initial[2])
})

test('platform inventory: search covers a large local snapshot beyond the visible batch',async t=>{
  const {page,get,reads} = await fixture(t)
  checkSnapshotTraffic(t,page,reads,registryURL)
  const items = Array.from({length:13000},(_,i)=>({repository:'demo/app-'+i,tags:['v1'],pending:true}))
  items[12999]={repository:'demo/edge',tags:['latest-build']}
  get(registryURL,()=>({registries:[registry],grants:[],copies:[]}))
  get(registryURL+'/prod/snapshot',()=>({...snapshot,items}))
  await page.goto('/admin/registries')
  await browseLink(page.locator('#platform-registries')).click()
  const content = inventory(page)
  await content.getByRole('cell',{name:'app-0',exact:true}).waitFor()
  await content.getByText('标签待同步',{exact:true}).first().waitFor()
  assert.equal(await content.locator('.oci-overview strong').first().innerText(),'13,000')
  assert.equal(await content.locator('tbody tr').count(),20)
  await content.getByLabel('每页条数').selectOption('100')
  await button(content,'下一页').click()
  assert.equal(await content.locator('tbody tr').count(),100)
  assert.equal(await content.locator('tbody tr').first().locator('td').nth(1).innerText(),'app-100')
  await inventorySearch(page).fill('latest-build')
  await content.getByRole('cell',{name:'edge',exact:true}).waitFor()
  await content.getByText('latest-build',{exact:true}).waitFor()
  assert.equal(await content.locator('tbody tr').count(),1)
  assert.equal(reads.filter(r=>r.path.endsWith('/snapshot')).length,1)
})

test('platform inventory: admin sync polls until completion, keeps filters and stops on leave',async t=>{
  const {page,get,on,reads,writes} = await fixture(t)
  checkSnapshotTraffic(t,page,reads,registryURL)
  const path = registryURL+'/prod', content = inventory(page)
  get(registryURL,()=>({registries:[registry],grants:[],copies:[]}))
  let polls = 0
  on('GET',path+'/snapshot',()=>{
    polls++
    if (polls===1) return {status:503,error:'暂时不可用'}
    if (polls===2) return {data:{...snapshot,sync_error:'仓库离线'}}
    if (polls===4) return {data:{...snapshot,items:[...snapshot.items,{repository:'release/new',tags:['latest']}]}}
    return {data:{...snapshot,syncing:true}}
  })
  on('POST',path+'/sync',()=>({status:202,data:{}}))
  await page.clock.install()
  await page.goto('/admin/registries')
  const browse = browseLink(page.locator('#platform-registries'))
  await browse.click()
  await content.getByText(/暂时不可用/).waitFor()
  await button(content,'重试').click()
  await content.getByText('仓库离线').waitFor()
  await content.getByLabel('筛选镜像命名空间').selectOption('release')
  await content.getByLabel('筛选镜像名称').selectOption('api')
  await inventorySearch(page).fill('release/')
  await content.getByText('stable',{exact:true}).waitFor()
  const header = page.locator('#registry-detail-meta'), sync = button(header,'手动同步')
  await sync.click()
  await header.getByText(/同步中/).waitFor()
  assert.equal(await sync.isDisabled(),true)
  assert.deepEqual(writes,[['POST',path+'/sync',{}]])
  await Promise.all([page.waitForResponse(r=>r.url().endsWith('/snapshot')),page.clock.fastForward(2100)])
  await content.getByText('stable',{exact:true}).waitFor()
  assert.equal(polls,3)
  assert.equal(await content.getByLabel('筛选镜像名称').inputValue(),'api')
  await content.getByLabel('筛选镜像名称').selectOption('')
  await page.clock.fastForward(2100)
  await content.getByRole('cell',{name:'new',exact:true}).waitFor()
  assert.equal(await content.getByLabel('筛选镜像命名空间').inputValue(),'release')
  assert.equal(await sync.isEnabled(),true)
  assert.equal(await content.locator('tbody tr').count(),2)
  await content.getByText('stable',{exact:true}).waitFor()
  await page.clock.fastForward(6000)
  assert.equal(polls,4)
  await backToRegistries(page)
  await browse.click()
  await header.getByText(/同步中/).waitFor()
  await backToRegistries(page)
  await page.clock.fastForward(6000)
  assert.equal(polls,5)
})

test('platform Helm connections have independent listings, grants and Chart references', async t=>{
  const {page,get,on,writes} = await fixture(t)
  const chart = {...registry,category:'helm',key:'helm-prod',name:'生产 Charts'}
  const data = {registries:[registry],grants:[grant],copies:[copyTask]}
  get(registryURL,()=>data)
  on('POST',registryURL,()=>{data.registries.push(chart);return {data:chart,status:201}})
  get(registryURL+'/helm-prod/snapshot',()=>({...snapshot,items:[{repository:'release/api',tags:['1.2.3']}] }))
  await page.goto('/admin/registries')
  const root = page.locator('#platform-registries'), modal=dialog(page)
  await button(root,'新增仓库').click()
  await modal.getByLabel('仓库分类').selectOption('helm')
  await modal.getByLabel('仓库名称').fill(chart.name)
  await modal.getByLabel('仓库地址',{exact:true}).fill(chart.endpoint)
  await button(modal,'保存配置').click()
  await row(root,chart.name).getByText('未授权').waitFor()
  assert.equal(writes[0][2].category,'helm')
  await root.getByRole('link',{name:'Helm Chart Registry'}).click()
  const list = page.locator('#image-registries')
  await list.getByText(chart.name).waitFor()
  assert.equal(await list.locator('tbody tr').count(),1)
  await browseLink(list).click()
  await inventory(page).getByText('1.2.3').waitFor()
  await page.evaluate(()=>Object.defineProperty(navigator,'clipboard',{value:{writeText:async value=>{window.copied=value}}}))
  await button(inventory(page),'使用方式').click()
  await button(modal,'复制下载命令').click()
  assert.equal(await page.evaluate(()=>window.copied),'helm pull oci://registry.example:5000/release/api --version 1.2.3')
  await button(modal,'关闭').click()
  await page.locator('#registry-list-link').click()
  await list.getByText(chart.name).waitFor()
  assert.equal(await list.getByText(registry.name).count(),0)
})

test('team Helm usage offers only registry login and Chart download',async t=>{
  const {page,get,writes} = await fixture(t,{platform:false,role:'viewer'})
  get(teamRegistryURL,()=>({registries:[],grants:[]}))
  get(team+'/artifact-registry',()=>[{registry_key:'charts',category:'helm',endpoint:'https://registry-1.docker.io'}])
  get(team+'/artifact-registry/content',()=>[{repository:'bitnamicharts/postgresql',tags:['18.12.34']}])
  await page.goto('/artifacts')
  const root = page.locator('#artifact-live'), modal = dialog(page)
  await button(root,'使用方式').click()
  const ref = 'oci://registry-1.docker.io/bitnamicharts/postgresql --version 18.12.34'
  const commands = modal.locator('.oci-command code')
  assert.deepEqual(await commands.allTextContents(),['helm registry login registry-1.docker.io','helm pull '+ref])
  assert.equal(await modal.getByLabel('Release 名称').count(),0)
  assert.equal(await modal.getByText('安装 Chart').count(),0)
  await page.evaluate(()=>{
    Object.defineProperty(navigator,'clipboard',{value:undefined})
    document.execCommand = action=>{
      if (action!=='copy') return false
      window.copied = document.activeElement.value
      return true
    }
  })
  await button(modal,'复制下载命令').click()
  await modal.getByText('已复制').waitFor()
  assert.equal(await page.evaluate(()=>window.copied),'helm pull '+ref)
  await page.keyboard.press('Escape')
  await modal.waitFor({state:'hidden'})
  assert.deepEqual(writes,[])
})

test('Helm usage preserves HTTP, decodes OCI build metadata and rejects malformed tags',async t=>{
  const {page,get} = await fixture(t,{platform:false,role:'viewer'})
  get(teamRegistryURL,()=>({registries:[],grants:[]}))
  get(team+'/artifact-registry',()=>[{registry_key:'charts',category:'helm',endpoint:'http://registry.example:5000'}])
  get(team+'/artifact-registry/content',()=>[{repository:'release/db',tags:['1.0.0-rc.1_build.7','latest']}])
  await page.goto('/artifacts')
  const root = page.locator('#artifact-live'), modal = dialog(page)
  await button(row(root,'1.0.0-rc.1_build.7'),'使用方式').click()
  const ref = 'oci://registry.example:5000/release/db --version 1.0.0-rc.1+build.7 --plain-http'
  assert.deepEqual(await modal.locator('.oci-command code').allTextContents(),['helm pull '+ref])
  await button(modal,'关闭').click()
  await button(row(root,'latest'),'使用方式').click()
  await modal.getByText(/无法生成 Helm 命令/).waitFor()
  assert.equal(await modal.locator('.oci-command').count(),0)
})

test('team registries: unified tagged artifacts with type totals, source and scoped copy',async t=>{
  const {page,get,on,writes,reads} = await fixture(t,{platform:false,role:'developer'})
  const base = team+'/artifact-registry'
  get(base,()=>['default','release','charts'].map(registry_key=>({registry_key,category:registry_key==='charts'?'helm':'image',endpoint:registry_key==='release'?'https://registry.example:5443':registry.endpoint})))
  get(teamRegistryURL,()=>({registries:[registry],grants:[grant]}))
  get(teamRegistryURL+'/prod/snapshot',()=>snapshot)
  on('GET',base+'/content',({registry_key,view})=>{
    assert.equal(view,'inventory')
    if (registry_key==='charts') return {data:[{repository:'docker.io/library/nginx',tags:['chart']}]}
    if (registry_key==='release') return {data:[{repository:'release/backend',tags:['v3']}]}
    return {data:[{repository:'docker.io/library/nginx',tags:['latest','stable']},{repository:'apps/api',tags:['v1','v1']}]}
  })
  await page.goto('/artifacts')
  const root = page.locator('#artifact-live')
  await page.getByText(/读取时间/).waitFor()
  assert.deepEqual(await root.locator('.oci-overview strong').allTextContents(),['6','5','1'])
  assert.deepEqual(await root.locator('th').allTextContents(),['制品种类','制品','操作'])
  assert.equal(await root.locator('tbody tr').count(),6)
  assert.equal(await root.locator('.oci-artifact-path[title="平台 · 发布中心"]').count(),1)
  assert.equal(await root.locator('.oci-artifact-path[title="团队 · default"]').count(),3)
  assert.equal(await root.locator('.oci-artifact-path').filter({hasText:'registry.example:5000/'}).count(),5)
  assert.equal(await root.getByRole('button',{name:/创建镜像复制任务/}).count(),0)
  assert.equal(await root.getByText('private').count(),0)
  const requests = reads.length
  const kind = root.getByLabel('筛选制品种类'), address = root.getByLabel('筛选来源地址')
  assert.equal(await root.locator('.oci-overview button,.oci-overview [aria-pressed]').count(),0)
  await root.getByText('制品总数',{exact:true}).click()
  assert.equal(await root.locator('tbody tr').count(),6)
  assert.deepEqual(await kind.locator('option').allTextContents(),['全部制品种类','5 · Container Images','1 · Helm Charts'])
  assert.deepEqual(await address.locator('option').allTextContents(),['全部来源地址','5 · registry.example:5000','1 · registry.example:5443'])
  await address.selectOption('registry.example:5443')
  assert.deepEqual(await root.locator('.oci-image-tag').allTextContents(),['v3'])
  await kind.selectOption('helm')
  assert.equal(await address.inputValue(),'')
  assert.deepEqual(await root.locator('.oci-image-tag').allTextContents(),['chart'])
  assert.deepEqual(await address.locator('option').allTextContents(),['全部来源地址','1 · registry.example:5000'])
  assert.deepEqual(await root.locator('.oci-overview strong').allTextContents(),['6','5','1'])
  await kind.selectOption('')
  await address.selectOption('registry.example:5000')
  const bar = root.locator('.oci-inventory-bar')
  assert.deepEqual(await bar.locator('select').evaluateAll(nodes=>nodes.map(n=>n.getAttribute('aria-label'))),['筛选制品种类','筛选来源地址'])
  const search = bar.getByRole('searchbox',{name:'搜索制品'})
  const barBox = await bar.boundingBox(), searchBox = await bar.locator('.oci-search').boundingBox()
  assert.ok(Math.abs((await address.boundingBox()).y-searchBox.y)<5)
  assert.ok(Math.abs(barBox.x+barBox.width-searchBox.x-searchBox.width)<1)
  await search.fill('docker.io/library/nginx:stable')
  assert.equal(await root.locator('tbody tr').count(),1)
  assert.equal(reads.length,requests)
  await page.evaluate(()=>Object.defineProperty(navigator,'clipboard',{value:{writeText:async value=>{window.copied=value}}}))
  await button(root,'复制镜像地址').click()
  await root.getByText('已复制').waitFor()
  assert.equal(await root.locator('.oci-artifact-path').innerText(),'registry.example:5000/docker.io/library/nginx:stable')
  assert.equal(await page.evaluate(()=>window.copied),'registry.example:5000/docker.io/library/nginx:stable')
  await kind.selectOption('image')
  await page.getByRole('searchbox',{name:'搜索制品'}).fill('发布中心')
  await button(root,'复制镜像地址').click()
  await root.getByText('已复制').waitFor()
  assert.equal(await page.evaluate(()=>window.copied),'registry.example:5000/release/api:stable')
  assert.deepEqual(writes,[])
})

test('team artifact list loads 100 at a time and searches all tags without pagination',async t=>{
  const {page,get}=await fixture(t)
  get(teamRegistryURL,()=>({registries:[],grants:[]}))
  get(team+'/artifact-registry',()=>[{registry_key:'default',category:'image',endpoint:registry.endpoint}])
  get(team+'/artifact-registry/content',()=>[{repository:'demo/api',tags:Array.from({length:152},(_,i)=>'v'+i)}])
  await page.goto('/artifacts')
  const root=page.locator('#artifact-live'),rows=root.locator('tbody tr'),more=button(root,'加载更多制品')
  await more.waitFor()
  assert.equal(await rows.count(),100)
  assert.equal(await root.locator('.table-pager').count(),0)
  await page.evaluate(()=>document.fonts.ready)
  const list=root.locator('.oci-list')
  for(const width of [1280,1920,2560,3840]){
    const height=width*9/16
    await page.setViewportSize({width,height})
    assert.equal(await page.evaluate(()=>document.scrollingElement.scrollHeight),height)
    const frame=await page.locator('[data-page="/artifacts"] .work-surface').boundingBox()
    assert.equal(Math.round(frame.y+frame.height),height-32)
    assert.ok(await list.evaluate(el=>el.scrollHeight>el.clientHeight))
  }
  await list.evaluate(el=>el.scrollTop=el.scrollHeight)
  assert.ok(await list.evaluate(el=>el.scrollTop>0))
  assert.equal(await page.evaluate(()=>scrollY),0)
  const search=root.getByRole('searchbox',{name:'搜索制品'})
  await search.fill('v151')
  assert.equal(await rows.count(),1)
  assert.equal(await list.evaluate(el=>el.scrollHeight-el.clientHeight),0)
  await search.fill('')
  await more.click()
  assert.equal(await rows.count(),152)
  assert.equal(await page.evaluate(()=>document.scrollingElement.scrollHeight-innerHeight),0)
  assert.equal(await more.count(),0)
  await search.fill('demo')
  assert.equal(await rows.count(),100)
  await page.locator('.catalog-tabs a[href="/artifacts?view=registries"]').click()
  await page.locator('#team-platform-registries').waitFor()
  assert.equal(await page.locator('#artifact-list').count(),0)
  await page.locator('.catalog-tabs a[href="/artifacts"]').click()
  await more.waitFor()
  assert.equal(await page.evaluate(()=>document.scrollingElement.scrollHeight-innerHeight),0)
})

test('team inventory: summary follows available categories even for empty registries and revoked grants',async t=>{
  const {page,get,reads} = await fixture(t,{platform:false,role:'viewer'})
  const helm = {...registry,key:'charts',category:'helm'}
  let grants = [grant,{...grant,registry_key:'charts'}]
  get(teamRegistryURL,()=>({registries:[registry,helm],grants}))
  get(teamRegistryURL+'/prod/snapshot',()=>snapshot)
  get(teamRegistryURL+'/charts/snapshot',()=>({...snapshot,items:[]}))
  get(team+'/artifact-registry',()=>[{registry_key:'legacy',category:'other'},{registry_key:'unclassified',category:'unknown'}])
  await page.goto('/artifacts')
  const root = page.locator('#artifact-live'), summary = root.locator('.oci-stat')
  await root.locator('.oci-image-tag').filter({hasText:'stable'}).waitFor()
  assert.deepEqual(await summary.allTextContents(),['制品总数1','Container Images1','Helm Charts0'])
  await root.getByLabel('筛选制品种类').selectOption('helm')
  assert.equal(await root.locator('tbody tr').count(),0)
  grants = [grant]
  await page.locator('.oci-inventory-sync button').click()
  await root.locator('.oci-image-tag').waitFor()
  assert.deepEqual(await summary.allTextContents(),['制品总数1','Container Images1'])
  assert.equal(await root.getByLabel('筛选制品种类').inputValue(),'')
  assert.deepEqual(await root.getByLabel('筛选制品种类').locator('option').allTextContents(),['全部制品种类','1 · Container Images'])
  assert.equal(reads.filter(r=>r.path.endsWith('/charts/snapshot')).length,1)
  assert.ok(!reads.some(r=>r.path.endsWith('/artifact-registry/content')))
  assert.equal(await summary.first().evaluate(el=>el.offsetWidth),await summary.last().evaluate(el=>el.offsetWidth))
})

test('team inventory: failures stay local, refresh rechecks permissions and clears revoked entries',async t=>{
  const {page,get,on,reads} = await fixture(t,{platform:false,role:'viewer'})
  let grants = [grant]
  get(teamRegistryURL,()=>({registries:[registry],grants}))
  get(teamRegistryURL+'/prod/snapshot',()=>snapshot)
  get(team+'/artifact-registry',()=>[{registry_key:'offline',endpoint:'https://offline.example'}])
  on('GET',team+'/artifact-registry/content',()=>({status:502,error:'offline'}))
  await page.goto('/artifacts')
  const root = page.locator('#artifact-live')
  await root.getByText(/来源读取或同步异常/).waitFor()
  assert.deepEqual(await root.locator('.oci-image-tag').allTextContents(),['stable'])
  assert.equal(await root.getByRole('button',{name:/创建镜像复制任务/}).count(),0)
  grants = []
  await page.locator('.oci-inventory-sync button').click()
  await root.getByText('暂无带 Tag 的制品。').waitFor()
  assert.equal(reads.filter(r=>r.path.endsWith('/snapshot')).length,1)
  assert.equal(await root.locator('.oci-artifact-path').count(),0)
})


test('team inventory: switching teams removes the previous grant and stops snapshot polling',async t=>{
  const {page,get,reads} = await fixture(t,{platform:false,role:'developer'})
  get(teamRegistryURL,()=>({registries:[registry],grants:[grant]}))
  get(teamRegistryURL+'/prod/snapshot',()=>({...snapshot,syncing:true}))
  get('/v1/teams/'+beta+'/platform-registries',()=>({registries:[registry],grants:[]}))
  await page.clock.install()
  await page.goto('/artifacts?view=platform&registry_key=prod')
  const root = page.locator('#team-platform-registries')
  await root.getByText('stable',{exact:true}).waitFor()
  await page.selectOption('#team-select',beta)
  await root.getByText(/不存在或已移除|暂无已授权/).waitFor()
  await page.clock.fastForward(4500)
  assert.equal(await root.locator('.oci-inventory').count(),0)
  assert.deepEqual(reads.filter(r=>r.path.endsWith('/snapshot')).map(r=>r.path),[teamRegistryURL+'/prod/snapshot'])
})

test('platform registries: scoped browse on mobile only offers image addresses',async t=>{
  const {page,get,reads,writes} = await fixture(t,{platform:false,role:'developer',width:390})
  const root = page.locator('#team-platform-registries'), modal = dialog(page)
  get(teamRegistryURL,()=>({registries:[registry],grants:[{...grant,namespace:'source',writable:false},grant],copies:[copyTask]}))
  checkSnapshotTraffic(t,page,reads,teamRegistryURL)
  get(teamRegistryURL+'/prod/snapshot',()=>snapshot)
  await page.clock.install()
  await page.goto('/artifacts?team='+alpha+'&view=platform')
  await browseLink(root).click()
  await root.getByText('v1',{exact:true}).waitFor()
  assert.equal(await modal.count(),0)
  assert.equal(await root.getByText(source,{exact:true}).count(),1)
  assert.deepEqual(await root.locator('.oci-artifact-path strong').allTextContents(),['api','api','api'])
  assert.deepEqual(await root.locator('.oci-overview strong').allTextContents(),['2','3','2'])
  assert.equal(await button(root,'手动同步').count(),0)
  assert.ok(await root.evaluate(el=>el.scrollWidth<=el.clientWidth))
  assert.equal(await root.locator('.oci-inventory-bar select').count(),0)
  await root.locator('.oci-inventory-bar').getByRole('searchbox').fill('source/api:v1')
  assert.equal(await root.locator('tbody tr').count(),1)
  await button(root,'复制镜像地址').waitFor()
  assert.equal(await root.getByRole('button',{name:/创建镜像复制任务/}).count(),0)
  assert.deepEqual(writes,[])
  assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
  assert.ok(!reads.some(r=>r.path.includes('/artifact-registry/content') || r.path===registryURL))
})

test('platform registries: viewers cannot create or cancel copies',async t=>{
  const {page,get,reads,writes} = await fixture(t,{platform:false,role:'viewer'})
  checkSnapshotTraffic(t,page,reads,teamRegistryURL)
  let current = unhealthy
  get(teamRegistryURL,()=>({registries:[current],grants:[grant],copies:[copyTask]}))
  get(teamRegistryURL+'/prod/snapshot',()=>snapshot)
  await page.clock.install()
  await page.goto('/artifacts?view=platform')
  const root = page.locator('#team-platform-registries')
  await browseLink(root).waitFor()
  assert.equal(await root.getByText('排队中').count(),1)
  assert.deepEqual(await root.getByRole('button').allTextContents(),[])
  const health = row(root,registry.name).locator('[data-label="健康状态"]')
  assert.equal(await health.textContent(),'异常')
  assert.match(await health.locator('.badge').getAttribute('title'),/开始时间/)
  current = {...registry,health:'healthy'}
  await page.clock.fastForward(60000)
  await health.getByText('健康').waitFor()
  await browseLink(root).click()
  await root.getByText('stable',{exact:true}).waitFor()
  assert.equal(await root.locator('tbody tr').count(),1)
  assert.equal(await root.getByRole('button',{name:/创建镜像复制任务/}).count(),0)
  await button(root,'复制镜像地址').waitFor()
  await button(root,'刷新').click()
  await root.locator('button:enabled').filter({hasText:'刷新'}).waitFor()
  assert.equal(reads.filter(r=>r.path.endsWith('/snapshot')).length,2)
  await root.getByRole('link',{name:'Container Registry（镜像仓库）'}).click()
  await browseLink(root).waitFor()
  assert.deepEqual(writes,[])
})

test('registry directory groups both sources, browses duplicate keys and polls only current team copies',async t=>{
  const {page,get,reads,writes} = await fixture(t,{platform:false,role:'developer'})
  const root = page.locator('#team-platform-registries')
  const task = {...copyTask}
  get(teamRegistryURL,()=>({registries:[registry],grants:[grant],copies:[task,{...copyTask,team_id:beta,source:'private'}]}))
  get(team+'/artifact-registry',()=>[{registry_key:'prod',category:'helm',namespace:'charts',endpoint:'https://team.example',version:3}])
  get(team+'/artifact-registry/content',()=>[{repository:'charts/db',tags:['1.0.2']}])
  get(teamRegistryURL+'/prod/snapshot',()=>snapshot)
  await page.clock.install()
  await page.goto('/artifacts?view=registries')
  const tabs = page.getByRole('navigation',{name:'制品视图'})
  await tabs.waitFor()
  assert.deepEqual(await tabs.locator('a').allTextContents(),['制品清单','制品仓库'])
  assert.equal(await tabs.locator('[aria-current]').innerText(),'制品仓库')
  await root.getByText('排队中').waitFor()
  assert.deepEqual(await root.locator('h2').allTextContents(),['平台仓库1','团队仓库1','复制任务1'])
  assert.equal(await root.getByText('private').count(),0)
  assert.ok(!reads.some(r=>/\/(snapshot|content)$/.test(r.path)))
  assert.equal(await button(root,'复制镜像').count(),0)
  await root.getByText('任务详情').click()
  task.status='succeeded'
  await page.clock.fastForward(3100)
  await root.getByText('已完成').waitFor()
  await root.locator('details[open]').getByText(copyTask.id).waitFor()
  await page.clock.fastForward(10000)
  assert.equal(reads.filter(r=>r.path===teamRegistryURL).length,2)
  await browseLink(row(root,'team.example')).click()
  await root.getByText('team.example/charts/db:1.0.2',{exact:true}).waitFor()
  assert.equal(reads.filter(r=>r.path.endsWith('/snapshot')).length,0)
  await button(root,'使用方式').click()
  await dialog(page).getByText('helm pull oci://team.example/charts/db --version 1.0.2').waitFor()
  await button(dialog(page),'关闭').click()
  await tabs.getByText('制品仓库').click()
  await browseLink(row(root,registry.name)).click()
  await root.getByText('stable',{exact:true}).waitFor()
  await tabs.getByText('制品清单').click()
  await page.locator('#artifact-live').getByText('stable',{exact:true}).waitFor()
  assert.equal(await root.isVisible(),false)
  assert.equal(await tabs.locator('[aria-current]').innerText(),'制品清单')
  assert.deepEqual(writes,[])
})

test('registry source failures are isolated and changing teams clears previous tasks',async t=>{
  const {page,get,on} = await fixture(t,{platform:false,role:'viewer'})
  get(teamRegistryURL,()=>({registries:[registry],grants:[grant],copies:[copyTask]}))
  on('GET',team+'/artifact-registry',()=>({status:503,error:'unavailable'}))
  on('GET','/v1/teams/'+beta+'/platform-registries',()=>({status:503,error:'unavailable'}))
  get('/v1/teams/'+beta+'/artifact-registry',()=>[{registry_key:'beta',category:'image',endpoint:'https://beta.example'}])
  const root = page.locator('#team-platform-registries')
  await page.goto('/artifacts?view=registries')
  await root.getByText('团队仓库读取失败。').waitFor()
  await root.getByText('排队中').waitFor()
  await page.selectOption('#team-select',beta)
  await root.getByText('beta.example').waitFor()
  await root.getByText('平台仓库读取失败。').waitFor()
  assert.equal(await root.getByText('排队中').count(),0)
  assert.equal(await root.getByText(registry.name).count(),0)
})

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
  assert.equal(await page.locator('.breadcrumb #page-title').innerText(),'Ada.Lee')
  assert.equal(await page.locator('#page-parent a').getAttribute('href'),'/admin/users')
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
  const edit = {name:'集成测试',note:'验证',scope:'teams',team_ids:[alpha,beta],expected_version:1}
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
  assert.equal(await form.locator('select').count(),0)
  assert.equal(await form.locator('.platform-env-fields > :last-child textarea').count(),1)
  await form.getByLabel('类型标识').fill('integration')
  await form.getByLabel('备注').fill(' 验证 ')
  await form.getByLabel(/Alpha/).check()
  await button(form,'保存').click()
  const added = row(table,'integration')
  await added.getByText('Alpha').waitFor()
  await button(added,'编辑').click()
  assert.equal(await form.getByLabel('类型标识').isEditable(),false)
  await form.getByLabel('类型名称').fill(edit.name)
  assert.ok(await form.getByLabel(/Alpha/).isChecked())
  await form.getByLabel(/Beta/).check()
  await button(form,'保存').click()
  await added.getByText('Alpha、Beta').waitFor()
  await button(added,'删除').click()
  await button(form,'确认删除').click()
  await added.waitFor({state:'detached'})
  assert.deepEqual(writes,[['POST',typesURL,extra],['PATCH',url,edit],['DELETE',url,{expected_version:2}]])
})

test('built-in environment types need no selector and legacy global custom types show existing teams',async t=>{
  const {page,get,on,writes} = await fixture(t)
  const url = typesURL+'/'+dev
  get(typesURL,()=>({types:[builtin,{...custom,scope:'global',team_ids:[]}]}))
  on('PATCH',url,()=>({data:{id:dev}}))
  on('PATCH',typesURL+'/'+qa,()=>({data:{id:qa}}))
  await page.goto('/admin/environment-types')
  const table = page.locator('#environment-types'), form = dialog(page)
  await button(row(table,'开发'),'编辑').click()
  assert.equal(await form.locator('select,input[type=checkbox]').count(),0)
  await form.getByLabel('备注').fill('测试')
  await button(form,'保存').click()
  await form.waitFor({state:'hidden'})
  assert.deepEqual(writes,[['PATCH',url,{name:'开发',scope:'global',team_ids:[],note:'测试',expected_version:1}]])
  await button(row(table,'验收'),'编辑').click()
  assert.equal(await form.locator('input:checked').count(),2)
  await form.getByLabel(/Beta/).uncheck()
  await button(form,'保存').click()
  await form.waitFor({state:'hidden'})
  assert.deepEqual(writes[1],['PATCH',typesURL+'/'+qa,{name:'验收',scope:'teams',team_ids:[alpha],note:'',expected_version:custom.version}])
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
  assert.deepEqual(reads.find(r => r.path === admin + '/audit').query,{team_id:beta,limit:'20'})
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

test('namespace grants: separate environment ownership from independent team grants and revocations', async t => {
  const {page,reads,writes,get,on} = await fixture(t)
  const url = admin + '/namespaces', path = admin + '/namespace-grants/shared-data'
  const shared = {name:'shared-data',uid:id(31),source:'external',status:'available',grants:[]}
  const owner = {team_id:alpha,team_name:'Alpha'}
  const grants = [{...owner,revision:id(41)},{team_id:beta,team_name:'Beta',revision:id(42)}]
  const items = [shared,
    {name:'alpha-dev',uid:id(32),source:'environment',status:'managed',...owner,environment_id:dev,environment_name:'开发',grants:[owner]},
    {name:'kube-system',uid:id(33),source:'reserved',status:'reserved',grants:[]},
    {name:'alpha-old',uid:id(34),source:'environment',status:'pending',...owner,environment_id:qa,environment_name:'验收',grants:[]},
    {name:'archived',uid:id(35),source:'external',status:'protected',grants:[]}]
  get(url,()=>({items,discovery:'ok'}))
  get(admin+'/teams',()=>[...teams,{id:id(36),name:'Disabled',status:'disabled'}])
  on('PUT',path,()=>{
    shared.grants.push(grants.find(g=>g.team_id===writes.at(-1)[2].team_id))
    shared.status = 'assigned'
    return {data:{}}
  })
  on('DELETE',path,()=>{
    shared.grants = shared.grants.filter(g=>g.revision!==writes.at(-1)[2].revision)
    if (!shared.grants.length) shared.status = 'available'
    return {data:{}}
  })
  await page.goto('/admin/namespaces')
  const root = page.locator('#platform-namespaces'), entry = row(root,shared.name)
  const panel = root.locator('#namespace-panel'), form = root.locator('.admin-dialog')
  await entry.getByText('未授权').waitFor()
  const nav = page.locator('#platform-navigation .nav-group').filter({hasText:'平台服务'})
  assert.deepEqual(await nav.locator('.side-label').allTextContents(),['环境类型','命名空间管理','制品仓库管理','资源回收站'])
  assert.deepEqual(await root.locator('th').allTextContents(),['命名空间','归属状态','所属团队 / 环境','授权团队','操作'])
  assert.deepEqual(await root.locator('tbody .namespace-status').allTextContents(),['未授权','已绑定环境','系统保留','待回收','受保护'])
  const managed = row(root,'alpha-dev')
  assert.deepEqual(await managed.locator('.namespace-owner span').allTextContents(),['Alpha','开发'])
  assert.equal(await managed.locator('.namespace-grants').innerText(),'Alpha')
  await button(managed,'查看详情').click()
  await panel.getByText('随环境绑定').waitFor()
  assert.equal(await panel.getByRole('button',{name:/授权/}).count(),0)
  await button(panel,'关闭').click()
  await root.getByLabel('归属状态').selectOption('pending')
  assert.equal(await root.locator('tbody tr').count(),1)
  await row(root,'alpha-old').waitFor()
  await button(root,'重置').click()
  const query = root.getByLabel('命名空间名称')
  await query.fill('ALPHA')
  assert.equal(await root.locator('tbody tr').count(),2)
  await query.fill('开发')
  assert.equal(await root.locator('tbody tr').count(),1)
  await query.fill('')
  await root.locator('.namespace-filters button').filter({hasText:'未授权'}).click()
  assert.equal(await root.locator('tbody tr').count(),1)
  await button(root,'重置').click()
  const manage = button(entry,'管理授权'), confirm = button(form,'确认授权')
  await button(entry,'添加团队').click()
  assert.equal(reads.filter(r=>r.path===url).length,1)
  await panel.getByText(shared.uid).waitFor()
  await panel.getByText('Beta').waitFor()
  assert.deepEqual(await panel.locator('#namespace-candidates strong').allTextContents(),['Alpha','Beta'])
  await panel.getByLabel('搜索团队').fill('alph')
  assert.equal(await panel.getByText('Beta').count(),0)
  await button(panel,'授权：Alpha').click()
  assert.match(await form.innerText(),/Alpha/)
  assert.equal(writes.length,0)
  await confirm.click()
  await entry.getByText('已授权',{exact:true}).waitFor()
  await manage.click()
  await button(panel,'授权：Beta').waitFor()
  assert.deepEqual(await panel.locator('#namespace-candidates strong').allTextContents(),['Beta'])
  await button(panel,'授权：Beta').click()
  await confirm.click()
  const auth = entry.locator('.namespace-grants')
  await auth.getByText('Beta').waitFor()
  assert.deepEqual(await auth.locator('span').allTextContents(),['Alpha','Beta'])
  assert.equal(await entry.locator('.namespace-owner').count(),0)
  assert.deepEqual(writes,[['PUT',path,{uid:shared.uid,team_id:alpha}],['PUT',path,{uid:shared.uid,team_id:beta}]])
  await manage.click()
  await panel.getByText(/暂无可添加/).waitFor()
  await button(panel,'解除授权：Beta').click()
  assert.match(await form.innerText(),/Beta.*不影响其他团队.*不会删除 Kubernetes 命名空间/)
  await page.keyboard.press('Enter')
  await form.waitFor({state:'hidden'})
  assert.equal(writes.length,2)
  await button(panel,'解除授权：Beta').click()
  await button(form,'确认解除授权').click()
  await panel.waitFor({state:'hidden'})
  await auth.getByText('Alpha').waitFor()
  assert.equal(await auth.getByText('Beta').count(),0)
  await entry.getByText('已授权',{exact:true}).waitFor()
  await manage.click()
  await button(panel,'解除授权：Alpha').click()
  await button(form,'确认解除授权').click()
  await entry.getByText('未授权').waitFor()
  assert.deepEqual(writes.slice(2),[['DELETE',path,{revision:id(42)}],['DELETE',path,{revision:id(41)}]])
})

test('namespace grants: compact tags, search hidden grants and copy UID from the panel', async t => {
  const {page,get,writes} = await fixture(t,{width:1100})
  await page.addInitScript(()=>Object.defineProperty(navigator,'clipboard',{value:{writeText:async text=>{window.copied=text}}}))
  const grants = ['Alpha','Beta','数据中台','平台研发组'].map((team_name,i)=>({team_name,team_id:id(i+2),revision:id(i+40)}))
  get(admin+'/namespaces',()=>({discovery:'ok',items:[
    {name:'data',uid:id(31),source:'external',status:'assigned',grants},
    {name:'other',uid:id(32),source:'external',status:'available',grants:[]}
  ]}))
  await page.goto('/admin/namespaces')
  const root = page.locator('#platform-namespaces'), panel = root.locator('#namespace-panel')
  const entry = row(root,'data')
  await entry.waitFor()
  assert.deepEqual(await entry.locator('.namespace-grants span').allTextContents(),['Alpha','Beta'])
  assert.equal(await entry.evaluate(el=>el.clientHeight),await row(root,'other').evaluate(el=>el.clientHeight))
  await root.getByLabel('命名空间名称').fill('数据中台')
  assert.equal(await root.locator('tbody tr').count(),1)
  await button(entry,'+2').click()
  assert.deepEqual(await panel.locator('#namespace-current strong').allTextContents(),grants.map(g=>g.team_name))
  await button(panel,'复制 UID').click()
  assert.equal(await page.evaluate(()=>window.copied),id(31))
  await page.keyboard.press('Escape')
  await panel.waitFor({state:'hidden'})
  assert.equal(writes.length,0)
})

test('namespace grants: offline records, exact lookup, conflict reload and failed commands on mobile', async t => {
  const {page,reads,writes,on} = await fixture(t,{width:390})
  const url = admin + '/namespaces', name = 'reports-' + 'a'.repeat(55), path = admin + '/namespace-grants/' + name
  const grant = {name,uid:id(37),source:'external',status:'unknown',grants:[{team_id:alpha,team_name:'Alpha',revision:id(44)}]}
  let discovery = 'unavailable'
  on('GET',url,query=>({data:{discovery,items:query.name ? [{name,uid:id(38),source:'external',status:'available',grants:[]}] : [grant]}}))
  on('DELETE',path,()=>{
    grant.grants[0].revision = id(45)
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
  const root = page.locator('#platform-namespaces'), form = root.locator('.admin-dialog')
  const panel = root.locator('#namespace-panel'), entry = row(root,name)
  await root.getByText(/暂时无法连接集群/).waitFor()
  const identity = entry.locator('td').first()
  assert.ok(await identity.evaluate(cell=>cell.clientWidth>=cell.closest('table').clientWidth-1))
  await button(entry,'管理授权').click()
  assert.ok(await panel.getByLabel('搜索团队').isHidden())
  await button(panel,'解除授权：Alpha').click()
  await button(form,'确认解除授权').click()
  await entry.getByText('已失效').waitFor()
  await button(entry,'管理授权').click()
  assert.ok(await panel.getByLabel('搜索团队').isHidden())
  await button(panel,'解除授权：Alpha').click()
  await button(form,'确认解除授权').click()
  await form.waitFor({state:'hidden'})
  await root.getByText(/无权列出.*精确查询/).waitFor()
  assert.deepEqual(writes,[['DELETE',path,{revision:id(44)}],['DELETE',path,{revision:id(45)}]])
  await root.getByLabel('命名空间名称').fill(name)
  await button(root,'查询').click()
  await button(entry,'添加团队').click()
  await button(panel,'授权：Beta').click()
  assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
  for (const text of ['无权核实','参数错误','参数错误','暂不可用']) {
    await button(form,'确认授权').click()
    await form.getByRole('alert').filter({hasText:text}).waitFor()
  }
  discovery = 'limit'
  await button(form,'确认授权').click()
  await form.waitFor({state:'hidden'})
  await root.getByText(/超出上限/).waitFor()
  await root.getByText(/授权已变更/).waitFor()
  assert.deepEqual(reads.filter(r=>r.path===url).map(r=>r.query),[{},{},{},{name},{name}])
  assert.equal(writes.length,7)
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
  const filters = {limit:'20',from:'2026-12-25T00:00:00.000Z',until:'2026-12-26T00:00:00.000Z',
    user:'林',team_id:alpha,type:'team.update',result:'succeeded'}
  await button(root,'下一页').click()
  await row(root,'陈二').waitFor()
  assert.ok(await button(root,'下一页').isDisabled())
  await button(root,'上一页').click()
  await row(root,'林一').waitFor()
  assert.deepEqual(reads.filter(r => r.path === url).map(r => r.query),
    [{limit:'20'},filters,{...filters,cursor:'next-page'},filters])

  await page.goto('/admin/audit?view=logins&actor_id=' + actor)
  await row(root,login.device).getByText('失败').waitFor()
  assert.equal(await form.locator('[name=team]').count(),0)
  assert.deepEqual(reads.filter(r => r.path === logins).at(-1).query,{actor_id:actor,limit:'20'})
  const cleared = page.waitForResponse(r => new URL(r.url()).pathname === logins)
  await button(form,'重置').click()
  await cleared
  await row(root,login.device).waitFor()
  assert.deepEqual(reads.filter(r => r.path === logins).at(-1).query,{limit:'20'})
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
