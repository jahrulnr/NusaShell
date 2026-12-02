// The vendored preact/htm bundle, re-exported unchanged except for useState,
// which is counted. A component's render runs its hooks, so the useState
// count across an action is a render count: no new calls means nothing
// re-rendered. The loader maps every '/vendor/preact/htm-preact.mjs' import
// here; the real bundle is loaded once by relative path, so all hook state
// is shared and behavior is identical.
export * from '../vendor/preact/htm-preact.mjs';
import { useState as countedUseState } from '../vendor/preact/htm-preact.mjs';

export const hookCalls = { useState: 0 };

export function useState(...args) {
  hookCalls.useState++;
  return countedUseState(...args);
}
