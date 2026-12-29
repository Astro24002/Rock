'use strict';
(() => {
  if (!CSS.supports('appearance', 'base-select') || !window.HTMLSelectedContentElement) return;

  // A real selectedcontent box can ellipsize a long label without hiding the arrow.
  function enhance(select) {
    if (select.multiple || select.size > 1 || select.getAttribute('aria-hidden') === 'true' ||
        !select.options.length || select.firstElementChild?.localName === 'button') return;
    const button = document.createElement('button');
    button.type = 'button';
    button.append(document.createElement('selectedcontent'));
    select.prepend(button);
  }

  document.querySelectorAll('select').forEach(enhance);
  // Both shells insert controls dynamically and may replace the entire option list.
  new MutationObserver(records => {
    for (const {target, addedNodes} of records) {
      if (target instanceof HTMLSelectElement) {
        enhance(target);
        continue;
      }
      for (const node of addedNodes) {
        if (node instanceof HTMLSelectElement) enhance(node);
        else if (node.childElementCount) node.querySelectorAll('select').forEach(enhance);
      }
    }
  }).observe(document.body, {subtree:true, childList:true});
})();
