// ProviderDialog's kept session state: the model filter text and the
// model list's scroll position, per provider, so reopening the same
// provider's dialog in one session lands where the owner left it. The
// map is bounded — a provider the owner never returns to ages out.
import { createLru } from './lru.js';

const kept = createLru(50);

// providerDialogKept answers what the dialog opens with; absent state is
// empty values, never undefined.
export function providerDialogKept(providerId) {
  const v = kept.get(providerId);
  return { query: v?.query || '', scrollTop: v?.scrollTop || 0 };
}

// keepProviderDialog merges a patch into the provider's kept state.
export function keepProviderDialog(providerId, patch) {
  if (!providerId) return;
  kept.set(providerId, { ...providerDialogKept(providerId), ...patch });
}
