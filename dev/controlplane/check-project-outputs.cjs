'use strict';
const assert = require('node:assert/strict');
const path = require('node:path');
const {chromium} = require(process.env.ROCK_PLAYWRIGHT_MODULE || 'playwright');
const assets = path.resolve(__dirname, '../../backend/internal/controlplane/web/assets');
const teams = ['alpha', 'beta'].map(name => ({team_id:name, name, slug:name, role:'developer'}));
const projects = ['engine', 'portal'].map(id => ({
  team_id:'alpha', id, name:id, slug:id, status:'active', default_branch:'main',
  repository_url:'https://git.example/' + id + '.git'
}));
const origin = {
  id:'source', project_id:'engine', run_id:'98765432-run', artifact_id:'image',
  image_reference:'registry.example:5000/alpha/engine:v1.2.3', digest:'sha256:' + 'a'.repeat(64),
  workflow_template:'team/publish', definition_version:3, commit_sha:'abcd1234' + 'a'.repeat(32),
  branch:'release/main', created_at:'2026-12-01T10:20:30Z', checked_at:'2026-12-01T10:21:30Z',
  availability:'available', verification_status:'failed', release_blocker:'VERIFY_FAILED'
};
const detail = '/projects/detail?team=alpha&project=engine&view=';
const base = '/v1/teams/alpha/projects/engine/artifact-origins';

(async () => {
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage({viewport:{width:1440,height:900},permissions:['clipboard-read','clipboard-write']});
    page.setDefaultTimeout(5000);
    const errors = [], reads = [], writes = [];
    page.on('pageerror', e => errors.push(e.message));
    let denied = false, hold, release;
    await page.route('**/*', async route => {
      const req = route.request(), url = new URL(req.url()), p = url.pathname;
      if (req.resourceType() === 'document') return route.fulfill({path:path.join(assets,'index.html')});
      if (/^\/[\w.-]+\.(js|css|woff2)$/.test(p)) return route.fulfill({path:path.join(assets,p)});
      if (req.method() !== 'GET') writes.push(req.method() + ' ' + p);
      let data = [];
      if (p === '/v1/auth/session') data = {session_id:'fixture'};
      if (p === '/v1/me') data = {id:'dev', display_name:'开发人员'};
      if (p === '/v1/me/teams') data = teams;
      if (p === '/v1/teams/alpha/projects') data = projects;
      if (p.endsWith('/ci/configuration')) data = {platform_available:true};
      if (p.endsWith('/artifact-origins')) {
        reads.push(p + url.search);
        if (req.headers()['x-active-team-id'] !== 'alpha') errors.push('missing team scope');
        if (p === base.replace('/engine/', '/portal/')) data = {origins:[]};
        else if (p !== base) errors.push('unexpected project: ' + p);
        else if (denied) return route.fulfill({status:403,json:{error:{message:'无访问权限'}}});
        else if (url.searchParams.has('run_id')) data = {origins:[origin]};
        else if (url.searchParams.has('cursor')) {
          data = {origins:[{...origin, id:'other', run_id:'12345678-run',
            image_reference:'registry.example:5000/alpha/' + 'service'.repeat(16) + '@' + origin.digest,
            availability:'rejected', verification_status:'not_run', release_blocker:'DIGEST_MISMATCH'}]};
        } else {
          if (hold) await hold;
          data = {origins:[origin,
            {...origin, project_id:'portal', image_reference:'wrong-project'},
            {...origin, team_id:'beta', image_reference:'wrong-team'}
          ], next_cursor:'second'};
        }
      }
      await route.fulfill({json:{data}});
    });
    await page.goto('https://rock.test' + detail + 'outputs');
    await page.waitForFunction(() => detailProject()?.id === 'engine');
    const panel = page.locator('#project-outputs-view');
    const rows = panel.locator('article'), first = rows.first();
    await first.getByText(origin.image_reference).waitFor();
    assert.equal(await rows.count(), 1);
    assert.deepEqual(reads, [base]);
    for (const value of ['publish / v3', 'abcd1234', 'release/main', '仓库核验', '可用', '项目验证', '未通过']) {
      assert.ok((await first.innerText()).includes(value), value);
    }
    await first.getByRole('button', {name:'复制镜像'}).click();
    await first.getByText('已复制镜像').waitFor();
    assert.equal(await page.evaluate(() => navigator.clipboard.readText()), origin.image_reference);
    await panel.getByText('加载更多').click();
    await rows.nth(1).getByText('已拒绝').waitFor();
    assert.equal(reads.at(-1), base + '?cursor=second');
    assert.equal(await rows.count(), 2);
    assert.equal(await panel.getByText('加载更多').isVisible(), false);
    for (const width of [1440, 390]) {
      await page.setViewportSize({width, height:900});
      assert.ok(await panel.evaluate(el => el.scrollWidth <= el.clientWidth &&
        el.getBoundingClientRect().right <= innerWidth + 1), 'overflow at ' + width);
    }
    const navigate = project => page.evaluate(id => RockNavigation.navigate('/projects/detail',
      {search:'?team=alpha&project=' + id + '&view=outputs'}), project);
    for (const view of ['integration','verification']) {
      const target = detail + view + '&run=' + origin.run_id;
      await first.locator('a[href="' + target + '"]').click();
      await page.waitForURL('https://rock.test' + target);
      assert.equal(await rows.count(), 0);
      if (view === 'verification') {
        await page.locator('#verification-list').getByText(origin.image_reference).waitFor();
        assert.equal(reads.at(-1), base + '?run_id=' + origin.run_id);
      }
      await navigate('engine');
      await first.waitFor();
    }

    const refresh = panel.getByRole('button', {name:'刷新构建产物'});
    denied = true;
    await refresh.click();
    await panel.getByText('无访问权限').waitFor();
    assert.equal(await rows.count(), 0);
    denied = false;
    hold = new Promise(resolve => { release = resolve; });
    const pending = page.waitForRequest('**' + base);
    await refresh.click();
    const old = await pending;
    await navigate('portal');
    await panel.getByText('当前项目暂无已登记的构建产物。').waitFor();
    release();
    await (await old.response()).finished();
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    assert.equal(await rows.count(), 0);
    await navigate('engine');
    await first.waitFor();
    await page.evaluate(() => document.dispatchEvent(new CustomEvent('rock-outputs-context', {detail:null})));
    assert.equal(await panel.textContent(), '');
    await navigate('engine');
    await first.waitFor();
    await page.selectOption('#team-select', 'beta');
    assert.equal(await panel.textContent(), '');

    // The initial project event can precede script registration.
    await page.route('**/project-outputs.js', route => route.fulfill({contentType:'text/javascript',body:''}), {times:1});
    await page.goto('https://rock.test' + detail + 'outputs');
    await page.waitForFunction(() => detailProject()?.id === 'engine');
    assert.equal(await rows.count(), 0);
    await page.addScriptTag({url:'/project-outputs.js'});
    await first.getByText(origin.image_reference).waitFor();
    assert.deepEqual(writes, []);
    assert.deepEqual(errors, []);
    console.log('Project outputs: scope, paging, copy, navigation, errors and 1440/390 layout passed.');
  } finally {
    await browser.close();
  }
})().catch(error => {console.error(error); process.exitCode = 1;});
