// Only run on the disposable rock-r204-check database. Creates users and teams.
'use strict';
const assert = require('node:assert/strict');
const {randomUUID} = require('node:crypto');
const {readFileSync} = require('node:fs');
const {execFileSync} = require('node:child_process');
const {chromium} = require(process.env.ROCK_PLAYWRIGHT_MODULE || 'playwright');
const local = __dirname + '/../../.local/controlplane-dev';
const base = 'http://127.0.0.1:18096';
const password = readFileSync(local + '/login-password.txt', 'utf8').trim();
const {user} = JSON.parse(readFileSync(local + '/bootstrap.json', 'utf8'));
const secret = randomUUID(), suffix = randomUUID().slice(0,8), email = `console-${suffix}@example.invalid`;
const labels = {admin:'团队管理员', developer:'开发人员', release_manager:'发布负责人', viewer:'只读成员'};

(async () => {
  assert.equal(execFileSync('docker', ['port','rock-r204-check-api-1','8090/tcp'], {encoding:'utf8'}).trim(), '127.0.0.1:18096');
  const browser = await chromium.launch();
  try {
    const admin = await browser.newContext();
    const post = async (path, data) => {
      const headers = {Origin:base, 'X-Rock-CSRF':'1', 'Idempotency-Key':randomUUID()};
      const response = await admin.request.post(base + path, {data,headers});
      assert.equal(response.status(), 200, path);
    };
    await post('/v1/auth/login',{email:user.email,password});
    const page = await browser.newPage({viewport:{width:1366,height:768}});
    page.setDefaultTimeout(8000);
    const errors = [], approvals = [], writes = [];
    page.on('pageerror', e => errors.push(e.message));
    page.on('console', m => { if (m.text().includes('Content Security Policy')) errors.push(m.text()); });
    page.on('request', req => {
      const [, team, path] = new URL(req.url()).pathname.match(/^\/v1\/teams\/([^/]+)(\/.*)$/) || [];
      if (!team) return;
      if (req.headers()['x-active-team-id'] !== team) errors.push('team header mismatch');
      if (path === '/approvals/pending') approvals.push(team);
      if (req.method() !== 'GET') writes.push(req);
    });
    await page.goto(base + '/register');
    await page.fill('#register-name','Console check');
    await page.fill('#register-email',email);
    await page.fill('#register-password',secret);
    await page.fill('#register-confirm',secret);
    await page.click('#login-submit');
    await page.getByText('注册成功，请使用邮箱和密码登录。').waitFor();
    const person = (await (await admin.request.get(base + '/v1/admin/users?q=' + encodeURIComponent(email))).json()).data.items[0];
    const ids = {};
    for (const [role,name] of Object.entries(labels)) {
      const slug = `check-${role.replace('_','-')}-${suffix}`;
      await post('/v1/teams',{slug,name});
      const teams = (await (await admin.request.get(base + '/v1/admin/teams')).json()).data;
      const team = ids[role] = teams.find(t => t.slug === slug).id;
      await post(`/v1/teams/${team}/memberships`,{user_id:person.id,role});
    }
    async function login() {
      await page.fill('#login-email',email);
      await page.fill('#login-password',secret);
      await page.click('#login-submit');
      await page.waitForSelector('.wb-chooser');
    }
    await login();
    assert.equal(await page.locator('#admin-entry').count(),0);
    const choose = async id => {
      await page.click('#team-switch-trigger');
      await page.click(`[data-team-option="${id}"]`);
    };
    for (const [role,team] of Object.entries(ids)) {
      await choose(team);
      await page.waitForSelector('.wb-layout');
      assert.equal(await page.textContent('#team-switch-role'), labels[role]);
      assert.equal(await page.locator('.side-link:visible').count(), role === 'admin' ? 18 : 10);
      assert.equal(approvals.includes(team),role === 'release_manager');
      if (role === 'admin') continue;
      const denied = await page.request.post(`${base}/v1/teams/${team}/delivery/environments`,{
        headers:{Origin:base,'X-Rock-CSRF':'1','X-Active-Team-Id':team}, data:{name:'forbidden'},
      });
      assert.equal(denied.status(),403);
      await page.goto(base + '/team/environments?team=' + team);
      await page.waitForURL(base + '/workbench?team=' + team);
      await page.getByText('仅团队管理员可管理环境。').waitFor();
      await page.waitForSelector('.wb-layout');
      assert.equal(await page.locator('#delivery-env-add').count(),0);
    }
    const api = `/v1/teams/${ids.admin}/delivery`;
    await page.goto(base + '/workbench?team=' + ids.admin);
    await page.waitForSelector('.wb-layout');
    await page.click('#global-search');
    await page.fill('#search-input','环境管理');
    await page.press('#search-input','Enter');
    await page.waitForURL(base + '/team/environments');
    await page.waitForSelector('#delivery-env-add:enabled');
    const noCSRF = await page.request.post(base + api + '/environments', {headers:{Origin:base,'X-Active-Team-Id':ids.admin},data:{name:'forbidden'}});
    assert.equal(noCSRF.status(),403);
    await page.click('#delivery-env-add');
    await page.fill('#delivery-name','验收环境');
    await page.selectOption('#delivery-protection','production');
    assert.equal(await page.inputValue('#delivery-access-level'),'approval');
    assert.ok(await page.isDisabled('#delivery-access-level'));
    await page.selectOption('#delivery-protection','test');
    assert.equal(await page.inputValue('#delivery-access-level'),'normal');
    const submitTwice = () => page.locator('#delivery-form').evaluate(f => {f.requestSubmit(); f.requestSubmit();});
    await submitTwice();
    const row = page.locator('#delivery-env-list article');
    await row.filter({hasText:'验收环境'}).waitFor();
    assert.equal(writes.length,1);
    await page.reload();
    await row.getByText('编辑').click();
    await page.fill('#delivery-name','预发联调');
    await page.selectOption('#delivery-protection','staging');
    await page.selectOption('#delivery-access-level','approval');
    await page.screenshot({path:local + '/console-environment.png'});
    await submitTwice();
    await row.filter({hasText:'预发联调'}).waitFor();
    await row.getByText('审批授权').click();
    await page.getByText('需要两名有效的发布负责人。').waitFor();
    await page.click('#policy-cancel');
    await page.click('.side-link[href="/team/deployments"]');
    await page.getByText('暂无部署项').waitFor();
    await page.goBack();
    await row.filter({hasText:'预发联调'}).waitFor();
    await page.goForward();
    await page.getByText('暂无部署项').waitFor();
    await page.click('.side-link[href="/team/environments"]');
    page.once('dialog',d => d.accept());
    await row.getByText('删除').click();
    await page.getByText('暂无环境',{exact:true}).waitFor();
    assert.deepEqual(writes.map(w => w.method()),['POST','PUT','DELETE']);
    assert.ok(writes.every(w => w.headers()['x-rock-csrf'] === '1' && w.headers()['idempotency-key']));
    assert.equal(new Set(writes.map(w => w.headers()['idempotency-key'])).size,3);

    await page.route(base + api + '/environments', r => r.fulfill({status:409,json:{error:{message:'环境冲突'}}}), {times:1});
    await page.click('#delivery-env-add');
    await page.fill('#delivery-name','冲突样本');
    await submitTwice();
    await page.getByText('环境冲突').waitFor();
    assert.equal(await page.inputValue('#delivery-name'),'冲突样本');
    await page.route(base + api + '/environments', r => r.abort(), {times:1});
    await submitTwice();
    await page.locator('#delivery-error').filter({hasText:'结果未知'}).waitFor();
    await submitTwice();
    assert.ok(await page.isDisabled('#delivery-form [type=submit]'));
    assert.equal(writes.length,5);
    await page.click('#delivery-close');
    assert.ok(await page.isDisabled('#delivery-env-add'));
    await page.click('[aria-label="刷新环境列表"]');
    await page.waitForSelector('#delivery-env-add:enabled');
    let release, started;
    const hold = new Promise(resolve => {release=resolve;});
    const pending = new Promise(resolve => {started=resolve;});
    await page.route(base + api, async r => {
      started(); await hold;
      await r.fulfill({json:{data:{environments:[{id:'old',name:'迟到的环境'}],targets:[]}}});
    }, {times:1});
    await page.click('[aria-label="刷新环境列表"]');
    await pending;
    await choose(ids.viewer);
    await page.waitForSelector('.wb-layout');
    await choose(ids.admin);
    await page.click('.side-link[href="/team/environments"]');
    await page.getByText('暂无环境',{exact:true}).waitFor();
    release();
    await page.unrouteAll({behavior:'wait'});
    assert.doesNotMatch(await page.innerText('#delivery-env-list'),/迟到的环境/);
    await page.goto(base + '/workbench?team=' + randomUUID());
    await page.getByText('链接中的团队不可用，请重新选择。').waitFor();
    assert.equal(await page.inputValue('#team-select'),'');
    await choose(ids.admin);
    await page.waitForSelector('.wb-layout');
    await page.context().clearCookies();
    await page.click('[aria-label="刷新工作台"]');
    await page.getByText('登录会话已失效，请重新登录。').waitFor();
    await login();
    await choose(ids.admin);
    await page.click('#account-menu-toggle');
    await page.click('#logout-button');
    await page.waitForSelector('#login-form');
    assert.equal(await page.evaluate(id => sessionStorage.getItem('rock.current-team.'+id), person.id),null);
    assert.deepEqual(errors,[]);
    console.log('Console: registration, four roles, deep links, CRUD, CSRF, failures, team isolation, session expiry and logout passed.');
  } finally { await browser.close(); }
})().catch(e => {console.error(String(e.stack || e).replaceAll(password,'[redacted]').replaceAll(secret,'[redacted]')); process.exitCode=1;});
