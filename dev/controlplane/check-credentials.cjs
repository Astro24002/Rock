// Opt-in check against MariaDB and the actual Web console, using an isolated schema.
'use strict';
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const assert = require('node:assert/strict');
const {spawnSync} = require('node:child_process');
const {chromium} = require(process.env.ROCK_PLAYWRIGHT_MODULE || 'playwright');
const root = path.resolve(__dirname, '../..');
const local = path.join(root, '.local/controlplane-dev');
const settings = Object.fromEntries(fs.readFileSync(local + '/compose.env', 'utf8').trim().split('\n').map(line => [line.slice(0, line.indexOf('=')), line.slice(line.indexOf('=') + 1)]));
const manifest = JSON.parse(fs.readFileSync(local + '/bootstrap.json', 'utf8'));
const suffix = crypto.randomBytes(4).toString('hex');
const database = 'rock_credentials_check_' + suffix, container = 'rock-credentials-check-' + suffix;
const base = 'http://127.0.0.1:18091', teamID = manifest.team.id;
const canaries = [crypto.randomBytes(24).toString('hex'), crypto.randomBytes(24).toString('hex')];
const environment = {...process.env, ROCK_CONTROL_PLANE_DATABASE_DSN: `rock_dev:${settings.ROCK_DEV_DB_PASSWORD}@tcp(database:3306)/${database}?parseTime=true&loc=UTC`};
let databaseCreated = false, containerCreated = false, browser;
function redact(value) {
  for (const secret of [...canaries, settings.ROCK_DEV_DB_PASSWORD]) value = value.replaceAll(secret, '[redacted]');
  return value;
}
function docker(args, input) {
  const result = spawnSync('docker', args, {input, env: environment, encoding: 'utf8', stdio: ['pipe', 'pipe', 'pipe']});
  if (result.status !== 0) throw new Error(redact(String(result.stderr || result.error?.message || 'Docker command failed')));
  return (result.stdout + (args[0] === 'logs' ? result.stderr : '')).trim();
}
function sql(input) { return docker(['exec', '-i', 'rock-controlplane-dev-database-1', 'sh', '-c', 'MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb -N -B -uroot'], input); }
function query(input) { return sql(`USE ${database};\n` + input); }
const auth = require('./test-session.cjs')(query, base);
async function api(method, route, body, {userID = manifest.user.id, team = teamID, key = crypto.randomUUID()} = {}) {
  const response = await fetch(base + route, {method, headers: {...auth.headers(userID), 'X-Active-Team-Id': team, 'Idempotency-Key': key, 'Content-Type': 'application/json'}, body: body === undefined ? undefined : JSON.stringify(body)});
  const text = await response.text();
  assert.ok(canaries.every(secret => !text.includes(secret)), 'response must not contain secret input');
  return {status: response.status, payload: JSON.parse(text), headers: response.headers};
}
async function until(check, label) {
  for (let n = 0; n < 100; n++) { if (await check()) return; await new Promise(resolve => setTimeout(resolve, 300)); }
  throw new Error('Timed out: ' + label);
}
function startAPI(withVault = true) {
  docker(['run', '-d', '--name', container, '--network', 'rock-controlplane-dev_default', '--group-add', String(process.getgid()), '-p', '127.0.0.1:18091:8090',
    '-e', 'ROCK_CONTROL_PLANE_DATABASE_DSN', '-e', 'ROCK_CONTROL_PLANE_HTTP_ADDRESS=:8090', ...(withVault ? ['-e', 'ROCK_CREDENTIAL_KEYRING_FILE=/config/credential-keyring.json', '-v', local + '/credential-keyring.json:/config/credential-keyring.json:ro'] : []),
    '--label', 'rock.controlplane.namespace=' + container, 'rock-controlplane-dev:local']);
  containerCreated = true;
}
async function ready() { await until(async () => { try { return (await fetch(base + '/readyz')).ok; } catch { return false; } }, 'API readiness'); }
function seedMember(role, targetTeam = teamID) {
  const id = crypto.randomUUID();
  query(`INSERT INTO users (id,email,display_name,resource_username,status,profile_version,created_at,updated_at) VALUES ('${id}','${id}@example.invalid','Credential check','user-${id.slice(0, 18)}','active',1,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));
    INSERT INTO team_memberships (id,team_id,user_id,role,status,effective_at,source,version,created_at,updated_at) VALUES ('${crypto.randomUUID()}','${targetTeam}','${id}','${role}','active',DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 1 MINUTE),'credential-check',1,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));`);
  return {id};
}
const credentialPath = `/v1/teams/${teamID}/credentials`;
(async () => {
  try {
    sql(`CREATE DATABASE ${database} CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; GRANT ALL PRIVILEGES ON ${database}.* TO 'rock_dev'@'%';`);
    databaseCreated = true;
    const migrations = root + '/backend/controlplane/migrations';
    query(fs.readdirSync(migrations).filter(name => name.endsWith('.up.sql')).sort().map(name => fs.readFileSync(migrations + '/' + name, 'utf8')).join('\n'));
    query(fs.readFileSync(migrations + '/000026_team_registries.down.sql', 'utf8'));query(fs.readFileSync(migrations + '/000024_ci_environment.down.sql', 'utf8'));query(fs.readFileSync(migrations + '/000023_system_argo.down.sql', 'utf8'));query(fs.readFileSync(migrations + '/000022_project_ci.down.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000020_team_git_credentials.down.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000019_deployment_keys.down.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000018_user_login.down.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000017_ai_models.down.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000016_environment_publish_credentials.down.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000015_environment_registry_credentials.down.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000014_project_git_credentials.down.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000013_credentials.down.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000013_credentials.up.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000014_project_git_credentials.up.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000015_environment_registry_credentials.up.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000016_environment_publish_credentials.up.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000017_ai_models.up.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000018_user_login.up.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000019_deployment_keys.up.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000020_team_git_credentials.up.sql', 'utf8'));
    query(fs.readFileSync(migrations + '/000022_project_ci.up.sql', 'utf8'));query(fs.readFileSync(migrations + '/000023_system_argo.up.sql', 'utf8'));query(fs.readFileSync(migrations + '/000024_ci_environment.up.sql', 'utf8'));query(fs.readFileSync(migrations + '/000026_team_registries.up.sql', 'utf8'));
    docker(['run', '--rm', '--user', String(process.getuid()), '--network', 'rock-controlplane-dev_default', '-e', 'ROCK_CONTROL_PLANE_DATABASE_DSN', '-v', local + '/bootstrap.json:/config/bootstrap.json:ro', '-v', local + '/login-password.txt:/config/login-password.txt:ro', '--entrypoint', '/controlplane-dev', 'rock-controlplane-dev:local', 'seed', '-dir', '/config']);
    const peer = seedMember('developer'), admin = seedMember('admin'), viewer = seedMember('viewer');
    const otherTeam = crypto.randomUUID();
    query(`INSERT INTO teams (id,slug,name,status,config_version,created_at,updated_at) VALUES ('${otherTeam}','credentials-other','Other Team','active',1,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));`);
    const outsider = seedMember('admin', otherTeam);
    startAPI(); await ready();
    assert.equal((await api('GET', credentialPath, undefined, {userID: ''})).status, 401);
    assert.equal((await api('GET', credentialPath, undefined, {userID: outsider.id})).status, 403);
    assert.equal((await api('GET', credentialPath, undefined, {team: otherTeam})).status, 400);
    const input = {name: 'git-check', kind: 'git_https', endpoint: 'https://github.com', username: 'git-user', secret: canaries[0]};
    const key = crypto.randomUUID();
    const registration = await api('POST', credentialPath, input, {key}); assert.equal(registration.status, 200);
    assert.equal(registration.headers.get('cache-control'), 'no-store');
    assert.deepEqual((await api('POST', credentialPath, input, {key})).payload.data, registration.payload.data);
    assert.equal((await api('POST', credentialPath, {...input, secret: canaries[1]}, {key})).status, 409);
    assert.equal((await api('POST', credentialPath, input)).status, 409);
    assert.equal((await api('POST', credentialPath, {...input, name: 'viewer-check'}, {userID: viewer.id})).status, 403);
    for (const invalid of [{...input, actor_user_id: peer.id}, {...input, team_id: otherTeam}, {...input, endpoint: 'https://user:token@github.com'}, {...input, endpoint: 'https://github.com?token=hidden'}, {...input, secret: 'x'.repeat(33000)}]) {
      assert.equal((await api('POST', credentialPath, invalid)).status, 400);
    }
    const listed = await api('GET', credentialPath); assert.equal(listed.status, 200);
    const metadata = listed.payload.data[0]; assert.equal(metadata.name, input.name);
    assert.ok(['secret', 'ciphertext', 'key_id', 'secret_commitment'].every(field => !(field in metadata)));
    assert.deepEqual((await api('GET', credentialPath, undefined, {userID: peer.id})).payload.data, []);
    assert.equal((await api('GET', credentialPath, undefined, {userID: admin.id})).payload.data.length, 1);
    assert.equal((await api('POST', credentialPath + '/' + metadata.id + '/revoke', {}, {userID: peer.id})).status, 404);
    assert.equal((await api('GET', credentialPath + '/' + metadata.id)).status, 404);
    const [keyID, ciphertextHex] = query(`SELECT key_id,HEX(ciphertext) FROM credentials WHERE id='${metadata.id}';`).split('\t');
    const ring = JSON.parse(fs.readFileSync(local + '/credential-keyring.json', 'utf8')), ciphertext = Buffer.from(ciphertextHex, 'hex');
    assert.equal(ciphertext.length, Buffer.byteLength(input.secret) + 28);
    assert.ok(!ciphertext.includes(Buffer.from(input.secret)));
    const decipher = crypto.createDecipheriv('aes-256-gcm', Buffer.from(ring.keys[keyID], 'base64'), ciphertext.subarray(0, 12));
    decipher.setAAD(Buffer.from(JSON.stringify({Domain: 'rock.credential.v1', ID: metadata.id, Team: teamID, Owner: manifest.user.id, Name: metadata.name, Kind: metadata.kind, Endpoint: metadata.endpoint, Username: metadata.username})));
    decipher.setAuthTag(ciphertext.subarray(-16));
    assert.ok(Buffer.concat([decipher.update(ciphertext.subarray(12, -16)), decipher.final()]).equals(Buffer.from(input.secret)), 'stored ciphertext must authenticate with its metadata');
    const audit = query('SELECT command_payload FROM operations; SELECT payload FROM outbox_messages;');
    assert.ok(canaries.every(secret => !audit.includes(secret)), 'audit records must not contain plaintext');
    assert.ok(audit.includes('secret_commitment'));
    assert.throws(() => query(`UPDATE credentials SET status='revoked' WHERE id='${metadata.id}';`), /CONSTRAINT/);
    console.log('MariaDB migrations, authenticated encryption, metadata-only reads, permissions, strict inputs and idempotency passed');

    browser = await chromium.launch({headless: true, args: ['--no-sandbox']});
    const context = await browser.newContext({viewport: {width: 1440, height: 1000}}), page = await context.newPage(), errors = [];
    page.on('pageerror', error => errors.push(error.message));
    await auth.browser(page, manifest.user.id);
    await page.locator(`#team-select option[value="${teamID}"]`).waitFor({state: 'attached'}); await page.locator('#team-select').selectOption(teamID);
    await page.locator('#account-menu-toggle').click();await page.locator('#identity-link').click();await page.locator('.workspace-tabs a[href="/settings/credentials"]').click();
    await page.locator(`[data-credential="${metadata.id}"]`).waitFor();
    await page.locator('#credential-kind').selectOption('model_api_key');
    assert.equal(await page.locator('#credential-username').isVisible(), false);
    await page.locator('#credential-name').fill('model-check'); await page.locator('#credential-endpoint').fill('https://api.example.invalid/v1');
    await page.locator('#credential-secret').fill(canaries[1]);
    assert.equal(await page.locator('#credential-secret').getAttribute('type'), 'password');
    await page.locator('#credential-show-secret').check(); assert.equal(await page.locator('#credential-secret').getAttribute('type'), 'text');
    await page.locator('#register-credential').click();
    await page.locator('#credential-feedback').filter({hasText: '凭据已保存，尚未绑定服务'}).waitFor();
    assert.equal(await page.locator('#credential-secret').inputValue(), '');
    assert.equal(await page.locator('#credential-secret').getAttribute('type'), 'password');
    const model = (await api('GET', credentialPath)).payload.data.find(value => value.name === 'model-check');
    assert.equal(model.kind, 'model_api_key'); assert.equal(model.username, '');
    await page.locator(`[data-credential="${model.id}"]`).waitFor();
    assert.equal((await api('POST', credentialPath, {name: 'registry-check', kind: 'registry', endpoint: 'https://registry.example.invalid', username: 'registry-user', secret: canaries[1]})).status, 200);
    await page.locator('#refresh-credentials').click();
    assert.ok(canaries.every(secret => !page.url().includes(secret)));
    const visible = await page.locator('body').innerText();
    const storage = await page.evaluate(() => JSON.stringify({local: {...localStorage}, session: {...sessionStorage}}));
    assert.ok(canaries.every(secret => !visible.includes(secret) && !storage.includes(secret)), 'UI and storage must not contain submitted secrets');
    await page.locator('#credentials-section').screenshot({path: local + '/credentials-desktop.png'});
    await page.setViewportSize({width: 375, height: 812});
    await page.locator('#credentials-section').screenshot({path: local + '/credentials-mobile.png'});
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'mobile console must fit viewport');
    await page.setViewportSize({width: 1440, height: 1000});
    page.once('dialog', dialog => dialog.dismiss()); await page.locator(`[data-revoke-credential="${model.id}"]`).click();
    assert.equal((await api('GET', credentialPath)).payload.data.find(value => value.id === model.id).status, 'active');
    page.once('dialog', dialog => dialog.accept()); await page.locator(`[data-revoke-credential="${model.id}"]`).click();
    await page.locator(`[data-credential="${model.id}"] [data-credential-status="revoked"]`).waitFor();
    assert.equal(query(`SELECT ciphertext IS NULL AND key_id='' FROM credentials WHERE id='${model.id}';`), '1');
    assert.deepEqual(errors, []);
    query(`UPDATE team_memberships SET status='revoked' WHERE user_id='${peer.id}' AND team_id='${teamID}';`);
    assert.equal((await api('GET', credentialPath, undefined, {userID: peer.id})).status, 403);
    assert.ok(canaries.every(secret => !docker(['logs', container]).includes(secret)), 'API logs must not contain plaintext');
    console.log('Web registration, password visibility and clearing, no secret storage, revoke confirmation, and desktop/mobile layout passed');

    // Without encryption configuration, metadata and deletion remain available.
    docker(['rm', '-f', container]); containerCreated = false; startAPI(false); await ready();
    assert.equal((await api('GET', credentialPath)).status, 200);
    assert.equal((await api('POST', credentialPath, {...input, name: 'unavailable-check'})).status, 503);
    const revokeKey = crypto.randomUUID();
    assert.equal((await api('POST', credentialPath + '/' + metadata.id + '/revoke', {}, {key: revokeKey, userID: admin.id})).status, 200);
    assert.equal((await api('POST', credentialPath + '/' + metadata.id + '/revoke', {}, {key: revokeKey, userID: admin.id})).status, 200);
    assert.equal(query(`SELECT ciphertext IS NULL AND key_id='' FROM credentials WHERE id='${metadata.id}';`), '1');
    docker(['rm', '-f', container]); containerCreated = false; startAPI(); await ready();
    assert.equal((await api('POST', credentialPath, input, {key})).status, 200);
    assert.equal((await api('GET', credentialPath)).payload.data.find(value => value.id === metadata.id).status, 'revoked');
    assert.ok(canaries.every(secret => !docker(['logs', container]).includes(secret)), 'restart logs must not contain plaintext');
    console.log('API restart, unavailable vault behavior, administrator deletion, ciphertext erasure and replay without reactivation passed');
    console.log(JSON.stringify({result: 'passed', migrations: '1-20, 13-20 down/up', screenshots: ['credentials-desktop.png', 'credentials-mobile.png']}, null, 2));
  } finally {
    if (browser) await browser.close();
    if (containerCreated) docker(['rm', '-f', container]);
    if (databaseCreated) sql(`DROP DATABASE ${database}; REVOKE ALL PRIVILEGES ON ${database}.* FROM 'rock_dev'@'%';`);
  }
})().catch(error => { console.error(redact(error.stack || String(error))); process.exitCode = 1; });
