// theme.js runs synchronously in the document page's head, before the
// body paints: it pins the app's light/dark tokens to the OS preference
// and follows it live. The document origin has no settings to read —
// prefers-color-scheme is the whole rule here.
(function () {
  const mq = matchMedia('(prefers-color-scheme: dark)');
  const apply = () => { document.documentElement.dataset.theme = mq.matches ? 'dark' : 'light'; };
  apply();
  mq.addEventListener?.('change', apply);
})();
