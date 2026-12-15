// Backup & restore API: the six contract category names in one place, and
// the thin calls over lib/api.js's request — same error, CSRF, and timeout
// conventions as every other endpoint. The client renders the server's
// preflight and progress answers; it never sizes, seals, or decides here.
import { LONG_TIMEOUT_MS, request } from './api.js';
import { settleInstall } from './install.js';

// BACKUP_CATEGORIES is the contract's category set, in the order the page
// lists them. The server canonicalizes whatever order a request carries.
export const BACKUP_CATEGORIES = ['chats', 'uploads', 'logs', 'settings', 'memory', 'credentials'];

// CATEGORY_LABELS is the owner-facing name of each contract category.
export const CATEGORY_LABELS = {
  chats: 'Threads', uploads: 'Uploads', logs: 'Logs',
  settings: 'Settings', memory: 'Memory', credentials: 'Credentials and sessions',
};

// preflight sizes a selection: GET /api/backup/preflight?categories=a,b,c.
export const preflight = (categories) =>
  request('GET', '/api/backup/preflight?categories=' + categories.join(','));

// startBackup runs one job: POST /api/backup {categories, password?}.
// The password seals the archive server-side; it rides this body once and
// is never put in a URL, storage, or a later request.
export const startBackup = ({ categories, password }) =>
  request('POST', '/api/backup', { body: password ? { categories, password } : { categories } });

// progress is the current or most recent job's state.
export const progress = () => request('GET', '/api/backup');

// cancelBackup cancels a running job and/or deletes a ready archive.
export const cancelBackup = () => request('DELETE', '/api/backup');

// downloadHref is where the ready archive streams from; the password is
// never part of it.
export const downloadHref = () => '/api/backup/download';

// ---- restore ----

// restoreState is the staged intake plus preview, last result, and confirm
// progress in one read.
export const restoreState = () => request('GET', '/api/restore');

// restoreUpload streams the archive's raw bytes beside the storage root;
// ?name= carries the file's name. The intake's bytesReceived/size is read
// back through restoreState while it runs.
export const restoreUpload = (file) =>
  request('POST', '/api/restore/upload?name=' + encodeURIComponent(file?.name || 'backup'),
    { body: file, contentType: 'application/octet-stream', timeout: LONG_TIMEOUT_MS });

// restoreUnlock decrypts a sealed intake; a wrong password answers
// restore_wrong_password and keeps the upload staged.
export const restoreUnlock = (password) => request('POST', '/api/restore/unlock', { body: { password } });

// restoreDelete drops the staged intake and its staging directory.
export const restoreDelete = () => request('DELETE', '/api/restore');

// restoreConfirm consumes a ready intake: {mode, categories?, restoreOwnerPassword?}.
export const restoreConfirm = (body) => request('POST', '/api/restore/confirm', { body, timeout: LONG_TIMEOUT_MS });

// restoreConfirmProgress is the confirm job's Progress — phase stage|restart.
export const restoreConfirmProgress = () => request('GET', '/api/restore/confirm');

// restoreClearResult removes restore-result.json so lastResult reads null.
export const restoreClearResult = () => request('DELETE', '/api/restore/result');

// settleRestore follows the confirm through the restart and reloads once
// the server answers again — the install probe (lib/install.js) with the
// version witness replaced by "the restore endpoint answers at all": a
// restore restart keeps the same version, so any post-restart answer is
// the new process, and restoreState is what carries lastResult back.
// 'succeeded' is held as 'running' because it only means the restart was
// requested; the connection dropping is what proves it.
export const settleRestore = ({ progress, reload, onProgress, sleep }) =>
  settleInstall({
    progress: async () => {
      const p = await progress();
      return p?.state === 'succeeded' ? { ...p, state: 'running' } : p;
    },
    version: async () => ({ current: (await restoreState()) ? 'restored' : '' }),
    from: '__restore__',
    sleep, reload, onProgress,
  });

// ---- chat import ----

// importPreview posts the exported document's exact bytes and answers the
// plan plus the `state` confirm token.
export const importPreview = (bytes) =>
  request('POST', '/api/conversations/import/preview', { body: bytes, contentType: 'application/json', timeout: LONG_TIMEOUT_MS });

// importConfirm posts the same bytes with If-Match: "<state>" — the
// preview's token quoted as one strong validator.
export const importConfirm = (bytes, state) =>
  request('POST', '/api/conversations/import',
    { body: bytes, contentType: 'application/json', headers: { 'If-Match': `"${state}"` }, timeout: LONG_TIMEOUT_MS });
