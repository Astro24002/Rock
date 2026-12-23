// Read-only against a running control plane, or --preferences for offline checks after frontend-build.
'use strict';
const fs = require('node:fs'), path = require('node:path'), assert = require('node:assert/strict');
const {chromium} = require(process.env.ROCK_PLAYWRIGHT_MODULE || 'playwright');
const local = process.env.ROCK_NAV_FIXTURE || path.resolve(__dirname, '../../.local/controlplane-dev');
const offline = process.argv.includes('--preferences');
const base = offline ? 'http://nav.test' : process.env.ROCK_CONSOLE_URL || 'http://127.0.0.1:8090';
let password;
const routes = ['/workbench', '/releases', '/projects', '/workspaces', '/environments', '/team/members', '/team/environments', '/team/discovery', '/runtime', '/observability', '/settings/models', '/settings/credentials', '/settings/ssh-keys', '/settings/identity', '/admin', '/admin/users', '/admin/teams', '/admin/settings', '/system/status', '/system/commands', '/system/requests'];

async function assertVisiblePage(page, route) {
  await page.waitForURL(base + route);
  // The resource section uses display:contents when its directory is present.
  const section = `[data-page="${route}"]`;
  await page.locator(route === '/runtime/resources' ? `${section} .resource-heading` : `${section}:visible`).first().waitFor();
  const visible = page.locator('[data-page]:not(.resource-workspace):visible, .resource-workspace:has(.resource-heading:visible)');
  assert.deepEqual(await visible.evaluateAll(nodes => [...new Set(nodes.map(node => node.dataset.page))]), [route]);
}

async function assertNav(page, collapsed) {
  const {width, height} = page.viewportSize();
  const button = page.getByRole('button', {name:collapsed ? '展开主导航' : '收起主导航', exact:true});
  await button.waitFor();
  assert.equal(await button.getAttribute('aria-expanded'), String(!collapsed));
  assert.equal(await button.getAttribute('aria-controls'), 'main-nav');
  assert.equal(await page.locator('#sidebar-toggle').isVisible(), false);
  const side = await page.locator('#sidebar').boundingBox(), main = await page.locator('#main').boundingBox();
  assert.equal(side.width, collapsed ? 56 : width <= 1200 ? 195 : 208);
  assert.equal(main.x, side.width);
  assert.equal(main.x + main.width, width);
  const box = await button.boundingBox();
  assert.ok(box.y + box.height <= height && box.y + box.height >= height - 8);
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
}

async function checkDesktop(page) {
  const links = page.locator('.side-link:visible');
  const icons = await links.evaluateAll(nodes => nodes.map(n => n.querySelector('svg[aria-hidden="true"]').innerHTML));
  assert.equal(icons.length, 20);
  assert.equal(new Set(icons).size, icons.length, 'each destination needs a distinct icon');
  const button = page.locator('#nav-collapse');
  let toggles = 0;
  for (const [width,height] of [[1200,720],[1280,720],[1366,768],[1440,900],[1920,1080]]) {
    await page.setViewportSize({width,height});
    for (const collapsed of [false,true]) {
      await assertNav(page, collapsed);
      assert.equal(await links.count(), icons.length);
      assert.equal(await page.locator('.nav-group-title:visible').count(), collapsed ? 0 : 5);
      assert.ok(await page.locator('#main-nav').evaluate(nav => nav.scrollHeight <= nav.clientHeight && nav.scrollWidth <= nav.clientWidth),
        `navigation overflow at ${width}x${height}, collapsed=${collapsed}`);
      assert.equal(await page.locator('.side-link.active[aria-current="page"]').count(), 1);
      await links.last().focus();
      await page.keyboard.press('Tab');
      assert.ok(await button.evaluate(node => node === document.activeElement));
      await page.keyboard.press(collapsed ? 'Space' : 'Enter');
      toggles++;
    }
  }
  await button.click();
  const resource = page.getByRole('navigation', {name:'主导航'}).getByRole('link', {name:'资源管理'});
  await resource.hover();
  const tip = resource.locator('.side-label');
  assert.ok((await tip.boundingBox()).x > 56);
  await page.mouse.move(400, 80);
  await page.locator('.side-link[href="/runtime"]').focus();
  await page.keyboard.press('Tab');
  assert.ok(await resource.evaluate(node => node === document.activeElement));
  assert.ok((await tip.boundingBox()).x > 56);
  await page.setViewportSize({width:390,height:844});
  await page.click('#sidebar-toggle');
  await page.locator('.nav-group-title').first().waitFor();
  assert.equal(await button.isVisible(), false);
  await page.keyboard.press('Escape');
  await page.locator('#sidebar').waitFor({state:'hidden'});
  await page.setViewportSize({width:1280,height:720});
  await assertNav(page, true);
  assert.equal(await page.evaluate(() => window.navWrites), toggles + 1, 'only manual toggles write preferences');
}

// Isolate account and role changes from the live development fixture. No extra users or teams required.
async function checkPreferences(browser) {
  const page = await browser.newPage(), errors = [];
  page.on('pageerror', e => errors.push(e.message));
  if (offline) {
    const dist = path.resolve(__dirname, '../../frontend/dist');
    const legacy = path.resolve(__dirname, '../../backend/internal/controlplane/web/assets');
    await page.route('**/*', route => {
      const {origin, pathname} = new URL(route.request().url());
      if (origin !== base) return route.abort();
      if (pathname === '/healthz' || pathname === '/readyz') return route.fulfill({json:{}});
      if (pathname === '/login') return route.fulfill({path:dist + '/index.html'});
      if (pathname === '/workbench' || pathname === '/runtime/resources') return route.fulfill({path:dist + '/console.html'});
      if (pathname === '/projects') return route.fulfill({path:legacy + '/index.html'});
      return route.fulfill({path:(pathname.startsWith('/assets/') ? dist : legacy) + pathname});
    });
  }
  const teams = ['admin','developer','release_manager','viewer'].map(role => ({team_id:role, name:role, role}));
  let id = 'first', signedIn = true;
  await page.route('**/v1/**', route => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/v1/auth/logout') signedIn = false;
    if (path === '/v1/auth/login') signedIn = true;
    if (path === '/v1/auth/session' && !signedIn) return route.fulfill({status:401, json:{}});
    const data = path === '/v1/auth/session' ? {session_id:'nav'} : path === '/v1/me/teams' ? teams :
      path === '/v1/me' ? {id, display_name:id, headlamp:id === 'first'} : [];
    return route.fulfill({json:{data}});
  });
  await page.addInitScript(() => {
    window.navWrites = 0;
    const set = Storage.prototype.setItem;
    Storage.prototype.setItem = function(key, value) {
      if (key.startsWith('rock.nav.collapsed.v1.')) window.navWrites++;
      return set.call(this, key, value);
    };
  });
  const read = key => page.evaluate(key => localStorage.getItem('rock.nav.collapsed.v1.' + key), key);
  async function switchAccount(next) {
    await page.click('#account-menu-toggle');
    await page.click('#logout-button');
    await page.waitForURL(base + '/login');
    assert.equal(signedIn, false);
    id = next;
    await page.fill('#login-email', `${id}@example.invalid`);
    await page.fill('#login-password', 'fixture');
    await page.click('#login-submit');
    await assertVisiblePage(page, '/workbench');
    await page.locator('#account-display-name').filter({hasText:id}).waitFor();
  }
  async function visit(path) {
    await page.goto(base + path);
    await assertVisiblePage(page, path);
    await page.locator('#account-display-name').filter({hasText:id}).waitFor();
    await page.locator('#nav-collapse:enabled').waitFor();
  }
  async function select(role) {
    await page.click('#team-switch-trigger');
    await page.click(`[data-team-option="${role}"]`);
    assert.equal(await page.locator('#team-select').inputValue(), role);
    assert.equal(await page.locator('#team-admin-navigation').isVisible(), role === 'admin');
  }
  for (const path of ['/workbench','/projects']) {
    await visit(path);
    await assertNav(page, false);
    await select('admin');
    await checkDesktop(page);
    assert.equal(await read(id), 'true');
    const writes = await page.evaluate(() => window.navWrites);
    for (const role of ['viewer','developer','release_manager','admin']) {
      await select(role);
      await assertNav(page, true);
    }
    assert.equal(await page.evaluate(() => window.navWrites), writes, 'team changes must not write preferences');
    await page.reload();
    await assertNav(page, true);
    assert.equal(await page.evaluate(() => window.navWrites), 0, 'reload must not write preferences');
    await page.click('#nav-collapse');
    assert.equal(await read(id), 'false');
  }
  await page.click('#nav-collapse');
  for (const route of ['/runtime/resources','/workbench','/projects']) {
    await page.click(`.side-link[href="${route}"]`);
    await assertVisiblePage(page, route);
    await assertNav(page, true);
    assert.equal(await page.locator('#team-select').inputValue(), 'admin');
    if (route === '/runtime/resources') {
      assert.equal(await page.evaluate(() => window.navWrites), 0);
      await page.reload();
      await assertVisiblePage(page, route);
      await assertNav(page, true);
      await page.click('#nav-collapse');
      await assertNav(page, false);
      await page.locator('.resource-nav').waitFor();
      await page.click('#nav-collapse');
      await assertNav(page, true);
      assert.ok(await page.locator('.resource-nav').isVisible());
    }
  }
  await switchAccount('second');
  await assertNav(page, false);
  assert.equal(await read(id), null);
  assert.equal(await page.locator('.side-link[href="/runtime/headlamp"]').isVisible(), false);
  await page.evaluate(() => localStorage.setItem('rock.nav.collapsed.v1.second', 'broken'));
  for (const path of ['/projects','/workbench']) {
    await visit(path);
    await assertNav(page, false);
    assert.equal(await read(id), 'broken');
  }
  await page.click('#nav-collapse');
  await page.click('#nav-collapse');
  assert.equal(await read(id), 'false');
  await switchAccount('first');
  await assertNav(page, true);
  await visit('/projects');
  await assertNav(page, true);
  await page.addInitScript(() => {
    Object.defineProperty(window, 'localStorage', {get() { throw new DOMException('Blocked', 'SecurityError'); }});
  });
  for (const path of ['/workbench','/projects']) {
    await visit(path);
    await assertNav(page, false);
    await page.click('#nav-collapse');
    await select('viewer');
    await assertNav(page, true);
    await page.click('#nav-collapse');
    await assertNav(page, false);
  }
  await page.close();
  assert.deepEqual(errors, []);
}

(async () => {
  const browser = await chromium.launch({headless: true, args: ['--no-sandbox']});
  try {
    if (offline) {
      await checkPreferences(browser);
      console.log('Passed: offline navigation preferences in both shells.');
      return;
    }
    password = fs.readFileSync(local + '/login-password.txt', 'utf8').trim();
    const {team,user} = JSON.parse(fs.readFileSync(local + '/bootstrap.json', 'utf8'));
    const page = await browser.newPage({viewport: {width: 1440, height: 1000}}), errors = [];
    page.on('pageerror', error => errors.push(error.message));
    async function assertPage(route) {
      await assertVisiblePage(page, route);
      if(route==='/admin')await page.locator('#admin-content').waitFor();
      if(route.startsWith('/admin/'))await page.locator(route==='/admin/users'?'#accounts-content':route==='/admin/teams'?'#teams-content':'#system-config-content').waitFor();
      assert.equal(await page.locator('h1:visible').count(), 1);
      if(route==='/settings/identity'){assert.equal(await page.locator('.side-link[aria-current="page"]').count(),0);assert.equal(await page.locator('#identity-link').getAttribute('aria-current'),'page');}
      else if(route==='/admin'||route.startsWith('/admin/')){assert.equal(await page.locator('.side-link[aria-current="page"]').count(),0);assert.equal(await page.locator('.admin-tabs a[aria-current="page"]').getAttribute('href'),route);}
      else if(route==='/system/status')assert.equal(await page.locator('.side-link[href="/system/status"]').getAttribute('href'),route);
      else if(route.startsWith('/settings/')||route.startsWith('/system/'))assert.equal(await page.locator('.workspace-tabs:visible a[aria-current="page"]').getAttribute('href'),route);
      else assert.equal(await page.locator('.side-link[aria-current="page"]').getAttribute('href'), route);
      assert.equal(await page.title(), (await page.locator('h1:visible').innerText()) + ' · Rock');
      const inAdmin=route==='/admin'||route.startsWith('/admin/');
      assert.equal(await page.locator('#team-switch-trigger').isVisible(), true);
      assert.equal(await page.locator('#sidebar-toggle').isVisible(),false);
      assert.equal(await page.locator('.topbar #account-menu-toggle').isVisible(),true);
      await page.locator('#account-display-name').filter({hasText:user.display_name}).waitFor();
      assert.equal(await page.locator('#account-email-label').textContent(),user.email);
      assert.equal(await page.locator('.topbar #team-select').count(), 1);
      // The nav content scrolls inside the sidebar on compact desktop screens.
      await page.waitForFunction(() => {
        const sidebar = document.querySelector('.side-nav').getBoundingClientRect();
        const active = document.querySelector('.side-link[aria-current="page"]')?.getBoundingClientRect();
        return document.querySelector('#team-switch-trigger').getBoundingClientRect().bottom <= sidebar.top &&
          (!active || (active.top >= sidebar.top && active.bottom <= sidebar.bottom + 1));
      }, null, {timeout: 3000});
      assert.equal(await page.locator('#admin-top').isVisible(),inAdmin);
      // The admin shell becomes visible before the asynchronous rows arrive.
      if (route === '/admin/users') {
        await page.locator('#open-create-account').waitFor();
        await page.locator('#accounts-list').waitFor();
      }
      if (route === '/admin/teams') {
        await page.locator('#open-create-team').waitFor();
        await page.locator('#account-teams-list').waitFor();
      }
      assert.equal(await page.locator('.admin-dialog:visible').count(),0);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), route + ' overflows the viewport');
    }
    await page.goto(base+'/login');
    assert.equal(await page.locator('.sidebar,.topbar,#token-input').count(), 0);
    await page.locator('#login-email').fill(user.email);
    await page.locator('#login-password').fill(password);
    const identity = page.waitForResponse(base + '/v1/me');
    await page.locator('#login-submit').click();
    await assertPage('/workbench');
    const me = (await (await identity).json()).data;
    const headlamp = me.headlamp === true;
    const preference = () => page.evaluate(id => localStorage.getItem('rock.nav.collapsed.v1.' + id), me.id);
    await assertNav(page, false);
    assert.equal(await preference(), null);
    routes.splice(routes.indexOf('/runtime') + 1, 0, '/runtime/resources', ...(headlamp ? ['/runtime/headlamp'] : []));
    const chooser=page.locator('.wb-chooser');
    await chooser.waitFor();
    assert.equal((await chooser.boundingBox()).width,(await page.locator('#wb-body').boundingBox()).width);
    const labels = ['工作台','工程项目','开发空间','开发镜像','制品仓库','应用管理','发布管理','环境总览','资源管理',...(headlamp ? ['Headlamp兼容'] : []),'应用观测','服务状态'];
    assert.deepEqual(await page.locator('.side-nav > .side-link, .side-nav > .nav-group:not(#team-admin-navigation) .side-link').allTextContents(), labels);
    await page.click('.side-link[href="/projects"]');
    await assertPage('/projects');
    assert.ok(await page.locator('.side-link[href="/runtime/resources"]').isVisible());
    assert.equal(await page.locator('.side-link[href="/runtime/headlamp"]').isVisible(), headlamp);
    await page.locator('#account-menu-toggle').click();await page.locator('#admin-entry').waitFor();assert.equal(await page.locator('#identity-link').isVisible(),true);assert.equal(await page.locator('#logout-button').isVisible(),true);await page.screenshot({path:local+'/account-menu-desktop.png'});await page.keyboard.press('Escape');assert.equal(await page.locator('#account-menu').evaluate(node=>node.open),false);assert.equal(await page.evaluate(()=>document.activeElement.id),'account-menu-toggle');await page.locator('#account-menu-toggle').click();await page.locator('#main').click({position:{x:520,y:5}});assert.equal(await page.locator('#account-menu').evaluate(node=>node.open),false);
    assert.equal(await page.locator('#token-input,#token-form').count(), 0);
    await page.locator(`#team-select option[value="${team.id}"]`).waitFor({state: 'attached'});
    assert.equal(await page.locator('#team-switch-name').textContent(),'选择团队');assert.equal(await page.locator('#team-switch-role').textContent(),'尚未选择');
    const projects = page.waitForResponse(response => response.url() === base + '/v1/teams/' + team.id + '/projects' && response.status() === 200);
    await page.locator('#team-switch-trigger').click();await page.getByRole('listbox',{name:'切换团队'}).waitFor();assert.equal(await page.locator('#team-switch-trigger').getAttribute('aria-expanded'),'true');assert.deepEqual(await page.locator('#team-switch-list [role="option"]').evaluateAll(nodes=>nodes.map(node=>node.dataset.teamOption)),await page.evaluate(()=>state.teams.map(value=>value.team_id)));assert.equal(await page.getByText('不选择团队',{exact:true}).count(),0);await page.locator(`[data-team-option="${team.id}"]`).focus();await page.keyboard.press('Enter');
    await projects;
    const selectedTeam=await page.evaluate(()=>state.teams.find(value=>value.team_id===document.querySelector('#team-select').value));
    assert.equal(await page.locator('#team-switch-name').textContent(),selectedTeam.name);
    assert.equal(await page.locator('#team-switch-role').textContent(),await page.evaluate(()=>RockRoles.labels(selectedMembership())));
    assert.equal(await page.getByRole('button',{name:/当前团队/}).count(),1);
    await page.locator('#team-switch-trigger').click();assert.equal(await page.locator(`[data-team-option="${team.id}"]`).getAttribute('aria-selected'),'true');await page.screenshot({path:local+'/team-selector-open-desktop.png'});await page.keyboard.press('Escape');assert.equal(await page.locator('#team-switch-list').isVisible(),false);assert.equal(await page.evaluate(()=>document.activeElement.id),'team-switch-trigger');
    await page.locator('#team-switch-trigger').press('ArrowDown');await page.keyboard.press('End');assert.equal(await page.evaluate(()=>document.activeElement.dataset.teamOption),await page.evaluate(()=>state.teams.at(-1).team_id));await page.keyboard.press('Home');assert.equal(await page.evaluate(()=>document.activeElement.dataset.teamOption),await page.evaluate(()=>state.teams[0].team_id));await page.locator('#main').click({position:{x:520,y:5}});assert.equal(await page.locator('#team-switch-list').isVisible(),false);
    await page.locator('#team-switch-trigger').focus();assert.equal(await page.evaluate(()=>document.activeElement.id),'team-switch-trigger');await page.screenshot({path:local+'/team-selector-desktop.png'});
    await page.evaluate(()=>{const selected=state.teams.find(value=>value.team_id===document.querySelector('#team-select').value);window.testTeamName=selected.name;selected.name='很长的团队名称'.repeat(12);updateTeamSelects();});
    assert.ok((await page.locator('#team-select').getAttribute('title')).includes('很长的团队名称'));
    assert.ok(await page.locator('#team-switch-name').evaluate(element=>element.scrollWidth>element.clientWidth));
    await page.locator('#team-switch-trigger').click();assert.ok((await page.locator(`[data-team-option="${team.id}"]`).getAttribute('title')).includes('很长的团队名称'));await page.keyboard.press('Escape');
    await page.evaluate(()=>{state.teams.find(value=>value.team_id===document.querySelector('#team-select').value).name=window.testTeamName;delete window.testTeamName;updateTeamSelects();});
    await page.locator('.side-link[href="/projects"]:visible').click();
    await page.locator('#open-project-create').click();
    await page.locator('#project-name').fill('unsaved-navigation-check');
    await page.locator('#project-description').fill('Preserve this draft while switching pages.');
    await page.locator('#cancel-project-create').click();
    // Drafts are scoped to the legacy document, never persisted across full page transitions.
    await page.click('.side-link[href="/workspaces"]');
    await page.click('.side-link[href="/projects"]');
    await page.locator('#open-project-create').click();
    assert.equal(await page.locator('#project-name').inputValue(), 'unsaved-navigation-check');
    assert.equal(await page.locator('#project-description').inputValue(), 'Preserve this draft while switching pages.');
    await page.locator('#cancel-project-create').click();
    for (const route of routes) {
      if(route.startsWith('/settings/')){
        await page.locator('#account-menu-toggle').click();
        await page.locator('#identity-link').click();
        await page.locator(`.workspace-tabs a[href="${route}"]`).click();
      }
      else if(route==='/system/status')await page.locator('.side-link[href="/system/status"]').click();
      else if(route.startsWith('/system/')){
        await page.locator('#account-menu-toggle').click();
        await page.locator('#debug-link').click();
        await page.locator(`.workspace-tabs a[href="${route}"]`).click();
      }
      else if(route==='/admin'){await page.locator('#account-menu-toggle').click();await page.locator('#admin-entry').click();}
      else if(route.startsWith('/admin/'))await page.locator(`.admin-tabs a[href="${route}"]`).click();
      else await page.locator(`.side-link[href="${route}"]:visible`).click();
      await assertPage(route);
      if(route==='/workbench'){
        await page.locator('.wb-layout').waitFor();
        await page.screenshot({path:local+'/workbench-local.png'});
        const app=page.locator('.wb-item[href^="/applications?"]').first();
        if(await app.count()){
          const title=await app.locator('strong').innerText();
          await app.click();
          await page.locator('#release-title').filter({hasText:title}).waitFor();
          await page.keyboard.press('Escape');
        }
      }
      if(route==='/releases')await page.locator('#wb-releases .wb-row').waitFor();
      if(route==='/admin'){assert.equal(await page.locator('.side-nav').isVisible(),true);const tabs=await page.locator('#admin-top .admin-tabs').boundingBox(),status=await page.locator('.admin-tabs a[href="/admin"]').boundingBox(),teams=await page.locator('.admin-tabs a[href="/admin/teams"]').boundingBox(),users=await page.locator('.admin-tabs a[href="/admin/users"]').boundingBox(),settings=await page.locator('.admin-tabs a[href="/admin/settings"]').boundingBox();assert.ok(status.x<teams.x&&teams.x<users.x&&users.x<settings.x);assert.ok(Math.abs((status.x+settings.x+settings.width)/2-(tabs.x+tabs.width/2))<2);await page.locator('#admin-health-status').filter({hasText:'在线'}).waitFor();await page.locator('#admin-ready-status').filter({hasText:'就绪'}).waitFor();await page.screenshot({path:local+'/admin-home-desktop.png'});await page.route('**/readyz',route=>route.fulfill({status:503,contentType:'application/json',body:'{"error":{"code":"TEST_UNAVAILABLE"}}'}));await page.locator('#refresh-admin-health').click();await page.locator('#admin-ready-status').filter({hasText:'未就绪'}).waitFor();await page.unroute('**/readyz');await page.locator('#refresh-admin-health').click();await page.locator('#admin-ready-status').filter({hasText:'就绪'}).waitFor();}
      if(route==='/admin'){
        let release,started;const blocked=new Promise(resolve=>release=resolve),first=new Promise(resolve=>started=resolve);let count=0;
        await page.route('**/readyz',async request=>{if(++count===1){started();await blocked;await request.fulfill({status:503,contentType:'application/json',body:'{"error":{"code":"TEST_OLD"}}'});}else await request.continue();});
        await page.locator('#refresh-admin-health').click();await first;await page.locator('#refresh-admin-health').click();await page.locator('#admin-ready-status').filter({hasText:'就绪'}).waitFor();const oldResponse=page.waitForResponse(response=>response.url().endsWith('/readyz')&&response.status()===503);release();await oldResponse;await page.waitForTimeout(200);assert.equal(await page.locator('#admin-ready-status').innerText(),'就绪');await page.unroute('**/readyz');
      }
      assert.equal(await page.locator('#team-select').inputValue(), team.id);
    }
    await page.locator('.side-link[href="/projects"]:visible').click();
    await page.locator('#open-project-create').click();
    assert.equal(await page.locator('#project-name').inputValue(), '');
    assert.equal(await page.locator('#project-description').inputValue(), '');
    await page.locator('#cancel-project-create').click();
    await page.locator('.side-link[href="/workspaces"]').click();
    await page.goBack(); await assertPage('/projects');
    await page.goForward(); await assertPage('/workspaces');
    await page.reload(); await assertPage('/workspaces');
    await page.locator('#account-display-name').filter({hasText:user.display_name}).waitFor();
    await page.goto(base + '/#models-section'); await assertPage('/settings/models');
    await page.evaluate(() => { location.hash = 'environments-section'; });
    await assertPage('/environments');

    for (const viewport of [{width: 1440, height: 1000}, {width: 1280, height: 800}]) {
      await page.setViewportSize(viewport);
      for (const route of routes) {
        const response = await page.goto(base + route);
        assert.equal(response.status(), 200, 'direct route must load');
        await assertPage(route);
      }
      await page.locator('.side-link[href="/projects"]:visible').click();
      await page.screenshot({path: local + '/navigation-' + (viewport.width === 1280 ? 'compact' : 'desktop') + '.png'});
    }
    for(const width of [1440,1920,2560]){
      await page.setViewportSize({width,height:1080});
      const side=await page.locator('#sidebar').boundingBox(),main=await page.locator('#main').boundingBox();
      assert.equal(main.x,side.x+side.width);
      assert.equal(main.x+main.width,width);
      for(const [route,content,limit] of [['/workbench','.wb-layout',1360],['/releases','#wb-releases .wb-row',1520],['/projects','#projects-section',1360]]){
        await page.locator(`.side-link[href="${route}"]`).click();
        await assertPage(route);
        await page.locator(content).waitFor();
        const heading=await page.locator('.breadcrumb').boundingBox();
        assert.equal(heading.width,Math.min(main.width-56,limit),`${route} content width at ${width}`);
        assert.equal(heading.x-main.x,width-heading.x-heading.width);
        const body=await page.locator(content).boundingBox();
        assert.equal(body.x,heading.x);
        assert.equal(body.width,heading.width);
        assert.equal((await page.locator('.app-footer span').first().boundingBox()).x,heading.x);
        if(width===1920){
          await page.mouse.move(400,80);
          await page.screenshot({path:local+(route==='/projects'?'/navigation':route)+'-wide.png'});
        }
      }
    }
    const groups=page.locator('.nav-group-title:visible');
    assert.deepEqual(await groups.allTextContents(),['研发中心','应用中心','运行环境','可观测性','团队管理']);
    assert.equal(await page.locator('.side-nav button,.side-nav [aria-expanded]').count(),0);
    assert.ok(await page.locator('.side-link:visible').evaluateAll(links=>links.every(link=>link.querySelector('svg[aria-hidden="true"]'))));
    for(const [width,height] of [[1440,900],[1366,768],[1280,720]]){
      await page.setViewportSize({width,height});
      await page.evaluate(()=>document.fonts.ready);
      assert.equal(await page.locator('.side-link:visible').count(),labels.length + 8);
      assert.ok(await groups.evaluateAll(nodes=>nodes.every(node=>node.offsetHeight<=20)));
      assert.ok(await page.locator('#main-nav').evaluate(side=>side.scrollHeight<=side.clientHeight),`sidebar overflows at ${width}x${height}`);
      if(height===768)await page.screenshot({path:local+'/navigation-expanded.png'});
    }
    await page.locator('#nav-dev [href="/workspaces"]').click();
    await assertPage('/workspaces');
    assert.equal(await page.locator('#page-group').textContent(),'研发中心');
    await page.locator('#global-search').click();
    await page.locator('#search-input').fill('发布管理');
    assert.equal(await page.locator('#search-results a[href$="/releases"] small').textContent(),'应用中心');
    await page.locator('#search-input').press('Enter');
    await assertPage('/releases');
    assert.equal(await page.locator('.side-link:visible').count(),labels.length + 8);
    assert.equal(await preference(), null, 'navigation, team selection and resizing must not initialize a preference');
    await page.click('#nav-collapse');
    assert.equal(await preference(), 'true');
    for (const route of ['/runtime/resources','/workbench','/projects']) {
      await page.click(`.side-link[href="${route}"]`);
      await assertPage(route);
      await assertNav(page, true);
      assert.equal(await page.locator('#team-select').inputValue(), team.id);
      if (route === '/runtime/resources') {
        await page.reload();
        await assertPage(route);
        await assertNav(page, true);
        await page.mouse.move(400, 80);
        await page.screenshot({path:local+'/navigation-collapsed.png'});
      }
    }
    await page.locator('#account-menu-toggle').click();await page.locator('#logout-button').click();
    await page.waitForURL(base+'/login');
    await page.locator('#login-form').waitFor();
    assert.equal(await page.locator('.sidebar,.topbar,#token-input').count(), 0);
    await page.goto(base+'/projects');
    await page.waitForURL(base+'/login');
    await page.locator('#login-form').waitFor();
    assert.equal(await preference(), 'true');
    await page.fill('#login-email', user.email);
    await page.fill('#login-password', password);
    await page.click('#login-submit');
    await assertPage('/workbench');
    await assertNav(page, true);
    await page.click('#nav-collapse');
    await page.click('.side-link[href="/projects"]');
    await assertPage('/projects');
    await assertNav(page, false);
    assert.equal(await preference(), 'false');
    await page.click('.side-link[href="/workbench"]');
    await assertPage('/workbench');
    await page.click('#account-menu-toggle');
    await page.click('#logout-button');
    await page.waitForURL(base+'/login');
    assert.equal(await preference(), 'false');
    assert.deepEqual(errors, []);
    await checkPreferences(browser);
    console.log(`Passed: email login, topbar profile, administrator workspace tabs and ${routes.length} routes, direct links, reload, back/forward, legacy anchors, shared team, preserved drafts, logout guard and per-account desktop navigation in both shells.`);
  } finally {
    await browser.close();
  }
})().catch(error => {
  const message = String(error.stack || error);
  console.error(password ? message.replaceAll(password, '[redacted]') : message);
  process.exitCode = 1;
});
