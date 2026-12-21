// Session fixtures for isolated integration schemas; login itself is checked by check-accounts.cjs.
'use strict';
const crypto = require('node:crypto');

module.exports = function createSessionAuth(query, base) {
  const sessions = new Map();
  function session(userID) {
    if (!userID) return '';
    if (!/^[a-f0-9-]{36}$/.test(userID)) throw new Error('Invalid fixture user ID');
    if (sessions.has(userID)) return sessions.get(userID);
    const raw = crypto.randomBytes(32).toString('base64url');
    const hash = crypto.createHash('sha256').update(raw).digest('hex');
    const unusablePassword = '$2a$10$7EqJtq98hPqEX7fNZaFWoO5NYe8qoL3HnJvWM7uMFpM.KpJm/3c1y';
    query(`INSERT IGNORE INTO login_accounts (user_id,password_hash,version,created_at,updated_at) VALUES ('${userID}','${unusablePassword}',1,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));
      INSERT INTO browser_sessions (id,user_id,token_hash,credential_version,created_at,expires_at)
      SELECT '${crypto.randomUUID()}',user_id,UNHEX('${hash}'),version,UTC_TIMESTAMP(6),DATE_ADD(UTC_TIMESTAMP(6),INTERVAL 30 MINUTE) FROM login_accounts WHERE user_id='${userID}';`);
    sessions.set(userID, raw);
    return raw;
  }
  return {
    headers(userID) { return {Cookie: userID ? 'rock_session=' + session(userID) : '', Origin: base, 'X-Rock-CSRF': '1'}; },
    async browser(page, userID) {
      await page.context().addCookies([{name:'rock_session',value:session(userID),url:base,httpOnly:true,sameSite:'Strict'}]);
      await page.goto(base + '/settings/identity');
      await page.locator('#account-display-name').waitFor();
    }
  };
};
