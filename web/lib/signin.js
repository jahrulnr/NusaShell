// Device-code sign-in for one provider: the owner starts a session, gets
// the one-time code and where to enter it, and this controller polls the
// server no faster than the interval the start answer gave. Every decision
// — pending, signed_in, expired, failed — is the server's; the controller
// only carries the session id and the timer. Sessions live in memory
// server-side, so a restart forgets them and the next poll answers 404.
import { useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, ApiError, errorText } from './api.js';
import { loadProviders } from './chat.js';

// useProviderSignIn answers { view, busy, start } for the provider dialog:
//   view — null while idle or signed_in, else
//     { kind: 'pending', userCode, verificationUrl } — the instructions block
//     { kind: 'expired' }                            — the code lapsed
//     { kind: 'error', text }                        — start refused, the
//                                                     session gone, or the
//                                                     server's failure string
//   busy — true from the start click until the session settles, so the
//          button stays disabled and a second click cannot double-start.
//   start — begins the session; a no-op while one is live.
// Polling stops on a terminal status, on providerId change, and on unmount
// (the dialog's close unmounts it). A poll that fails transiently reschedules
// at the same interval; only a 404 — the server forgot the session — ends it.
export function useProviderSignIn(providerId) {
  const [view, setView] = useState(null);
  const [starting, setStarting] = useState(false);
  const sess = useRef(null);  // { id, intervalMs } — the live session
  const timer = useRef(null);
  const epoch = useRef(0);    // bumped on stop — drops stale async answers

  const halt = () => {
    if (timer.current) { clearTimeout(timer.current); timer.current = null; }
    sess.current = null;
  };

  // schedule arms the next poll at the server's interval — never sooner.
  // intervalSeconds is an integer; a 0 would busy-loop, so one second is the
  // floor (still never faster than what the server asked for).
  const schedule = () => {
    const s = sess.current;
    if (!s) return;
    timer.current = setTimeout(() => { timer.current = null; poll(); }, s.intervalMs);
  };

  const poll = async () => {
    const s = sess.current;
    if (!s) return;
    const e = epoch.current;
    let res;
    try {
      res = await api.pollSignIn(providerId, s.id);
    } catch (err) {
      if (epoch.current !== e || sess.current !== s) return;
      if (err instanceof ApiError && err.status === 404) {
        halt();
        setView({ kind: 'error', text: errorText(err) });
        return;
      }
      schedule();
      return;
    }
    if (epoch.current !== e || sess.current !== s) return;
    switch (res?.status) {
      case 'pending':
        schedule();
        return;
      case 'signed_in':
        // The server state is the truth — reload the list the way sign-out
        // does rather than patching the provider by hand.
        halt();
        setView(null);
        loadProviders();
        return;
      case 'expired':
        halt();
        setView({ kind: 'expired' });
        return;
      case 'failed':
        halt();
        setView({ kind: 'error', text: res.failure || 'sign-in failed' });
        return;
      default:
        // A status this build does not know keeps waiting — the vendor's
        // expiry still bounds the session.
        schedule();
    }
  };

  const start = async () => {
    if (!providerId || sess.current || starting) return;
    const e = epoch.current;
    setStarting(true);
    setView(null);
    try {
      const res = await api.startSignIn(providerId);
      if (epoch.current !== e) return;
      sess.current = {
        id: res.signInId,
        intervalMs: Math.max(1, res.intervalSeconds || 1) * 1000,
      };
      setView({ kind: 'pending', userCode: res.userCode, verificationUrl: res.verificationUrl });
      schedule();
    } catch (err) {
      if (epoch.current !== e) return;
      setView({ kind: 'error', text: errorText(err) });
    } finally {
      if (epoch.current === e) setStarting(false);
    }
  };

  // providerId change or unmount: drop the timer, the session, and every
  // piece of view state — and invalidate answers still in flight.
  useEffect(() => () => {
    epoch.current++;
    halt();
    setView(null);
    setStarting(false);
  }, [providerId]);

  return { view, busy: starting || view?.kind === 'pending', start };
}
