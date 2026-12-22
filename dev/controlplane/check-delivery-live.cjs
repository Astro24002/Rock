'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const { chromium } = require(process.env.ROCK_PLAYWRIGHT_MODULE || 'playwright');

// The parent process passes the disposable login over stdin, never in command arguments.
const { url, password, phase, team, binding } = JSON.parse(fs.readFileSync(0, 'utf8'));
assert.match(url, /^http:\/\/127\.0\.0\.1:\d+$/);
assert.ok(['assemble', 'release', 'joint', 'rollback', 'recovered'].includes(phase));

async function versions(page) {
  await page.getByRole('button', { name: '发布版本', exact: true }).click();
  await page.locator('#release-deploy').waitFor();
}

async function assemble(page) {
  await page.click('.side-link[href="/applications"]');
  await versions(page);
  assert.equal(await page.inputValue('#release-version'), '1');
  await page.selectOption('#release-version', 'new');
  await page.locator('#release-submit').waitFor();
  assert.equal(await page.isVisible('#release-deploy'), false);
  const frontend = page.getByLabel('frontend 制品来源');
  const backend = page.getByLabel('backend 制品来源');
  assert.ok(await backend.inputValue());
  assert.ok(await frontend.inputValue());
  assert.equal(await page.isDisabled('#release-submit'), true);
  // Two of three frontend origins passed verification. Only one is a replacement.
  const replacements = await frontend.evaluate(s => [...s.options].map(o => o.value).filter(v => v && v !== s.value));
  assert.equal(replacements.length, 1);
  await frontend.selectOption(replacements[0]);
  const creation = page.waitForResponse(r => r.request().method() === 'POST' && r.url().endsWith('/releases'));
  await page.click('#release-submit');
  const response = await creation;
  assert.equal(response.status(), 201);
  assert.equal(response.request().postDataJSON().changes.length, 1);
  await page.locator('#release-body').filter({ hasText: 'frontend · 已变更' }).waitFor();
  assert.match(await page.innerText('#release-body'), /backend · 未变更/);
  assert.equal(await page.inputValue('#release-version'), '2');
}

async function release(page) {
  await page.click('.side-link[href="/applications"]');
  await versions(page);
  await page.selectOption('#release-version', '1');
  await page.click('#release-deploy');
  await page.locator('#plan-release:enabled option[value="2"]').waitFor({ state: 'attached' });
  assert.equal(await page.inputValue('#plan-release'), '1', 'historical release must not switch to latest');
  await page.click('#binding-close');
  await versions(page);
  await page.click('#release-deploy');
  // The dialog reuses the previous options while the new binding is loading.
  await page.locator('#plan-release:visible:enabled').waitFor();
  await page.locator('#plan-release option[value="2"]').waitFor({ state: 'attached' });
  assert.equal(await page.inputValue('#binding-version'), binding);
  assert.equal(await page.inputValue('#plan-release'), '2');
  await page.click('#plan-preview');
  await page.locator('#plan-result .plan-confirm').waitFor();
  assert.match(await page.innerText('#plan-result'), /R2 · C1 · rock-dev-delivery/);
  assert.equal(await page.locator('#plan-result section code').count(), 2);
  assert.equal(await page.locator('#plan-result .plan-actions .warning').count(), 1);
  await page.selectOption('.plan-confirm select', 'reversible');
  await page.getByLabel('部署原因', { exact: true }).fill('Web deploy R2');
  page.once('dialog', dialog => dialog.message().includes('R2 部署到 K3s test / rock-dev-delivery') ? dialog.accept() : dialog.dismiss());
  const submission = page.waitForResponse(r => r.request().method() === 'POST' && r.url() === `${url}/v1/teams/${team}/bindings/${binding}/deployments`);
  await page.getByRole('button', { name: '确认部署', exact: true }).click();
  const response = await submission;
  assert.equal(response.status(), 202);
  const { data } = await response.json();
  await page.locator(`#deploy-list details[data-id="${data.deployment_id}"] summary`).filter({ hasText: '#2 · 已受理' }).waitFor();
}

async function check() {
  const browser = await chromium.launch();
  const errors = [];
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
    page.setDefaultTimeout(10000);
    page.on('pageerror', e => errors.push(e.message));
    page.on('response', response => {
      const path = new URL(response.url()).pathname;
      if (response.status() >= 400 && path.startsWith('/v1/') && path !== '/v1/auth/session') {
        errors.push(`${response.status()} ${path}`);
      }
    });
    await page.goto(url + '/login');
    await page.fill('#login-email', 'ci-smoke@example.org');
    await page.fill('#login-password', password);
    await page.click('#login-submit');
    await page.waitForURL(url + '/workbench');
    await page.locator('.wb-choice').filter({ hasText: 'rock-ci' }).click();
    assert.equal(await page.inputValue('#team-select'), team);
    if (phase === 'assemble') {
      await assemble(page);
      assert.deepEqual(errors, []);
      return;
    }
    await page.locator('.wb-service.healthy').first().waitFor();
    if (phase === 'release') {
      await release(page);
      assert.deepEqual(errors, []);
      return;
    }
    const rollback = phase === 'rollback';
    const target = rollback ? '.wb-service.healthy:not([href*="' + binding + '"])' : `.wb-service.healthy[href*="${binding}"]`;
    await page.locator(target).click();
    await page.locator('.rt-timeline').waitFor();
    await page.reload();
    await page.locator('.rt-summary .badge.success').waitFor();
    assert.equal(await page.inputValue('#team-select'), team);
    assert.ok((await page.innerText('.rt-summary')).includes(phase === 'recovered' ? 'R1 / C3' : 'R2 / C1'));
    const images = await page.locator('#rt-content .rt-image code').allTextContents();
    assert.equal(images.length, 2);
    for (const image of images) {
      const digest = image.split('@')[1];
      assert.match(digest, /^sha256:[a-f0-9]{64}$/);
      assert.equal(await page.locator(`#rt-content code[title="${digest}"]`).count(), 1);
    }
    if (phase === 'joint') {
      const submission = page.waitForResponse(r => r.request().method() === 'POST' && r.url().endsWith('/verifications'));
      await page.getByRole('button', { name: '运行联合验证' }).click();
      const response = await submission;
      assert.equal(response.status(), 202);
      await page.locator('.rt-joint .badge').filter({ hasText: '等待执行' }).waitFor();
      assert.equal(await page.locator('.rt-joint button').count(), 0);
      assert.deepEqual(errors, []);
      return;
    }
    await page.getByRole('button', { name: '查看日志' }).first().click();
    await page.locator('#rt-lines').filter({ hasText: 'fixture listening on :8080' }).waitFor();
    await page.click('#rt-log-close');
    await page.click('.side-link[href="/releases"]');
    const rows = page.locator('#wb-releases tbody tr').filter({ hasText: 'K3s test' });
    await rows.first().waitFor();
    assert.equal(await rows.count(), rollback ? 3 : 4);
    await rows.first().getByRole('button', { name: '详情' }).click();
    await page.locator('#wb-record').filter({ hasText: rollback ? 'RESOURCE_CHANGED' : 'Web restore R1' }).waitFor();
    if (rollback) {
      const issue = page.locator('#wb-record .deployment-issue');
      assert.match(await issue.locator('strong').innerText(), /^资源已变化 · rock-drill-[a-f0-9]+-backend · Deployment$/);
      assert.match(await issue.innerText(), /重新预演/);
      await page.click('#wb-detail header button');
      await rows.last().getByRole('button', { name: '详情' }).click();
      await page.getByRole('button', { name: '预演回滚' }).click();
      await page.locator('.wb-recovery').filter({ hasText: '恢复至 R1' }).waitFor();
      await page.getByLabel('回滚原因').fill('Web restore R1');
      page.once('dialog', dialog => dialog.message().includes('恢复到 R1') ? dialog.accept() : dialog.dismiss());
      const response = page.waitForResponse(r => r.url() === `${url}/v1/teams/${team}/bindings/${binding}/rollbacks`);
      await page.getByRole('button', { name: '确认回滚' }).click();
      assert.equal((await response).status(), 202);
      await page.waitForURL(`${url}/runtime?team=${team}&binding=${binding}`);
    } else {
      assert.equal(await page.locator('#wb-record .deployment-issue').count(), 0);
      assert.ok((await page.innerText('#wb-record')).includes('ROLLOUT_READY'));
    }
    assert.deepEqual(errors, []);
  } catch (err) {
    console.error('Live delivery API failures:', errors);
    throw err;
  } finally {
    await browser.close();
  }
}

check().catch(err => { console.error(err); process.exitCode = 1; });
