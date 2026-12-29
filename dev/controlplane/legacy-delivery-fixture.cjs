'use strict';

// Only exercise the retained delivery controls in the offline API fixtures.
// frontend/r5.test.cjs verifies the actual shipping pages and their network requests.
module.exports = async function legacyDeliveryFixture(page) {
  console.log('Offline legacy delivery UI fixture (not the published preview pages)');
  await page.addInitScript(() => {
    if (location.origin !== 'https://rock.test') return;
    document.addEventListener('readystatechange', () => {
      if (document.readyState !== 'interactive') return;
      for (const path of ['/applications','/releases','/runtime']) {
        document.querySelector(`[data-page="${path}"]`)?.removeAttribute('data-preview');
      }
    });
  });
};
