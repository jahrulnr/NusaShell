// DOMPurify needs a real DOM. The controller tests never sanitize a document;
// they only need modules that import the renderer to load, so the double keeps
// the registration surface and leaves anything it is asked to sanitize untouched.
const purify = function purify(dirty) {
  return String(dirty ?? '');
};
purify.sanitize = purify;
purify.addHook = () => {};
purify.removeHook = () => undefined;
purify.removeHooks = () => {};
purify.removeAllHooks = () => {};
purify.isSupported = false;
export default purify;
