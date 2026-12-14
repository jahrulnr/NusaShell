// Ticket detail data layer: one read() per open/refresh primes both
// paged collections — comments walked backward by commentsBefore,
// activity backward by activityBefore — so the first pages cost no extra
// request. Rows are stored newest first; the head is the front.
import { createPagedCollection } from './paged.js';

export function createTicketDetail({ projectId, ref, read }) {
  let ticket = null;
  let watchers = [];
  let commentsTotal = 0;
  let historyTotal = 0;
  const primed = { comments: null, history: null };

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
    fetchPage: async ({ cursor }) => {
      if (cursor === undefined && primed.comments) {
        const page = primed.comments;
        primed.comments = null;
        return page;
      }
      const res = await read({ commentsBefore: cursor === undefined ? 0 : cursor, limit: 20 });
      return commentPage(res);
    },
  });

  const historyBase = createPagedCollection({
    key: `ticket-history:${projectId}:${ref}`,
    paging: 'cursor',
    place: 'append',
    pageSize: 20,
    keyOf: (a) => String(a.seq),
    fetchPage: async ({ cursor }) => {
      if (cursor === undefined && primed.history) {
        const page = primed.history;
        primed.history = null;
        return page;
      }
      const res = await read({ activityBefore: cursor === undefined ? 0 : cursor, limit: 20 });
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
    const res = await read({ seen: !!seen, limit: 20 });
    ticket = res.ticket;
    watchers = res.watchers || [];
    prime(res);
    await Promise.all([comments.loadFirst(), history.loadFirst()]);
    return ticket;
  };

  const refresh = async () => {
    const res = await read({ limit: 20 });
    ticket = res.ticket;
    watchers = res.watchers || [];
    prime(res);
    await Promise.all([comments.refreshHead(), history.refreshHead()]);
    return ticket;
  };

  const loadEarlier = (which) => (which === 'history' ? history : comments).loadNext();

  const dispose = () => {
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
    dispose,
  };
}
