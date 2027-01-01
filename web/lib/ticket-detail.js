// Ticket detail data layer: one read() per open/refresh primes both
// paged collections — comments walked backward by commentsBefore,
// activity backward by activityBefore — so the first pages cost no extra
// request. Rows are stored newest first; the head is the front.
import { createPagedCollection } from './paged.js';

export function createTicketDetail({ projectId, ref, read, readComment, onActors }) {
  let ticket = null;
  let watchers = [];
  let commentsTotal = 0;
  let historyTotal = 0;
  const primed = { comments: null, history: null };
  let disposed = false;
  // version orders head reads against comment changes: open and refresh
  // bump it when they start and applyCommentChange bumps it per change,
  // so a read that began before a change can never land after it.
  let version = 0;
  // commentSeq orders comment fetches per id — a later change for the same
  // comment always wins over an earlier fetch still in flight.
  const commentSeq = new Map();

  // noteActors reports one accepted read's actor views to onActors — the
  // wire's removed flags are the freshest room-existence word the client
  // gets, so the actor-status tracker records them per room id. Every
  // response carries both lists fresh: a commentsBefore read still
  // answers the activity head, and vice versa. Page fetches pass the
  // collection's abort signal: a superseded or disposed fetch resolves
  // with it aborted, and its stale flags must not land.
  const noteActors = (res, signal) => {
    if (typeof onActors !== 'function' || !res || signal?.aborted) return;
    const views = [];
    for (const c of res.comments || []) if (c?.author) views.push(c.author);
    for (const a of res.activity || []) if (a?.actor) views.push(a.actor);
    if (views.length) onActors(views);
  };

  const commentPage = (res) => {
    commentsTotal = res.commentsPage?.total ?? commentsTotal;
    return {
      items: [...(res.comments || [])].reverse(),
      hasMore: !!res.commentsPage?.hasMore,
      nextCursor: res.commentsPage?.nextCursor,
    };
  };
  const historyPage = (res) => {
    historyTotal = res.activityPage?.total ?? historyTotal;
    return {
      items: res.activity || [],
      hasMore: !!res.activityPage?.hasMore,
      nextCursor: res.activityPage?.nextCursor,
    };
  };
  const prime = (res) => {
    primed.comments = commentPage(res);
    primed.history = historyPage(res);
  };

  const commentsBase = createPagedCollection({
    key: `ticket-comments:${projectId}:${ref}`,
    paging: 'cursor',
    place: 'append',
    pageSize: 20,
    keyOf: (c) => c.id,
    fetchPage: async ({ cursor, signal }) => {
      if (cursor === undefined && primed.comments) {
        const page = primed.comments;
        primed.comments = null;
        return page;
      }
      const res = await read({ commentsBefore: cursor === undefined ? 0 : cursor, limit: 20 });
      noteActors(res, signal);
      return commentPage(res);
    },
  });

  const historyBase = createPagedCollection({
    key: `ticket-history:${projectId}:${ref}`,
    paging: 'cursor',
    place: 'append',
    pageSize: 20,
    keyOf: (a) => String(a.seq),
    fetchPage: async ({ cursor, signal }) => {
      if (cursor === undefined && primed.history) {
        const page = primed.history;
        primed.history = null;
        return page;
      }
      const res = await read({ activityBefore: cursor === undefined ? 0 : cursor, limit: 20 });
      noteActors(res, signal);
      return historyPage(res);
    },
  });
  // `total` is the ticket's full count from the page info — the toolbar's
  // "Showing n of total" reads it; paging state itself stays in getState().
  const comments = { ...commentsBase, get total() { return commentsTotal; } };
  const history = { ...historyBase, get total() { return historyTotal; } };

  let chronoRows = null;
  let chronoResult = null;
  const chronologicalComments = () => {
    const rows = comments.getState().rows;
    if (rows !== chronoRows) {
      chronoRows = rows;
      chronoResult = rows.slice().reverse();
    }
    return chronoResult;
  };

  const open = async ({ seen } = {}) => {
    const v = ++version;
    const res = await read({ seen: !!seen, limit: 20 });
    if (disposed || v !== version) return ticket;
    noteActors(res);
    ticket = res.ticket;
    watchers = res.watchers || [];
    prime(res);
    await Promise.all([comments.loadFirst(), history.loadFirst()]);
    return ticket;
  };

  const refresh = async () => {
    const v = ++version;
    const res = await read({ limit: 20 });
    if (disposed || v !== version) return ticket;
    noteActors(res);
    ticket = res.ticket;
    watchers = res.watchers || [];
    prime(res);
    await Promise.all([comments.refreshHead(), history.refreshHead()]);
    return ticket;
  };

  const loadEarlier = (which) => (which === 'history' ? history : comments).loadNext();

  // applyCommentChange applies one comment change — a resource.changed
  // notice's commentChange or a local edit/delete confirmation, which
  // sends the same shapes. {id, deleted:true} drops the row; {id, body}
  // rewrites it — local confirmations only, the wire never carries a
  // body; {id, deleted:false} is a remote edit notice: it invalidates
  // in-flight page reads even when the row is not loaded, then fetches
  // the comment itself only when the row is loaded. The fetched comment
  // lands only while the id's change count is unchanged, the controller
  // lives, and the row is still loaded — a later change always wins. It
  // returns a promise only while that fetch is in flight; the promise
  // rejects on a read failure (a 404 removes the row instead) so the
  // caller can surface the quiet-refresh error path. commentsTotal stays
  // for the next authoritative read, and no page is ever refetched.
  const commentLoaded = (id) => comments.getState().rows.some((row) => row.id === id);
  const applyCommentChange = (change) => {
    const id = change && typeof change === 'object' ? change.id : undefined;
    if (typeof id !== 'string' || !id || disposed) return undefined;
    version += 1;
    const seq = (commentSeq.get(id) || 0) + 1;
    commentSeq.set(id, seq);
    if (change.deleted === true) {
      comments.updateItem(id, () => null);
      return undefined;
    }
    if (typeof change.body === 'string') {
      comments.updateItem(id, (row) => ({ ...row, body: change.body }));
      return undefined;
    }
    comments.invalidatePending();
    if (typeof readComment !== 'function' || !commentLoaded(id)) return undefined;
    return readComment(id).then(
      (fresh) => {
        if (disposed || commentSeq.get(id) !== seq || !commentLoaded(id)) return;
        noteActors({ comments: [fresh] });
        comments.updateItem(id, () => fresh);
      },
      (err) => {
        if (disposed || commentSeq.get(id) !== seq) return;
        if (err && err.code === 'not_found') {
          comments.updateItem(id, () => null);
          return;
        }
        throw err;
      },
    );
  };

  const dispose = () => {
    disposed = true;
    comments.dispose();
    history.dispose();
    primed.comments = null;
    primed.history = null;
  };

  return {
    open,
    refresh,
    get ticket() {
      return ticket;
    },
    get watchers() {
      return watchers;
    },
    comments,
    history,
    chronologicalComments,
    loadEarlier,
    applyCommentChange,
    dispose,
  };
}
