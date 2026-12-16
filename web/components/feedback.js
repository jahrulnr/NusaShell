import { html, useState } from '/vendor/preact/htm-preact.mjs';
import { Button, cx, Popover } from './ui.js';
import { Icon } from './icons.js';
import { errorText } from '../lib/api.js';
import { clearReplyRating, rateReply } from '../lib/chat.js';
import {
  FEEDBACK_CHIPS, FEEDBACK_LABELS, FEEDBACK_REASON_MAX, FEEDBACK_TITLES,
  chipAppend, feedbackClick, feedbackCount,
} from '../lib/feedback.js';
import { toast } from '../lib/store.js';

// FeedbackButtons is the rating pair on an assistant reply's footer, after
// Copy. The rating itself is the stored message's feedback field — the
// server's word, handed down as a prop — so a thumb press saves the verdict
// at once (a Skip still leaves a rating) and the popup then asks why. The
// active thumb stays visible without hover; the rest appear on hover or
// focus like the Copy button does.
export function FeedbackButtons({ room, messageId, feedback }) {
  const [open, setOpen] = useState(false);
  const [verdict, setVerdict] = useState('like');
  const [reason, setReason] = useState('');
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const rated = feedback?.verdict === 'like' || feedback?.verdict === 'dislike' ? feedback.verdict : '';

  const press = async (v) => {
    if (busy) return;
    if (feedbackClick(feedback, v) === 'clear') {
      setBusy(true);
      try { await clearReplyRating(room, messageId); setOpen(false); }
      catch (e) { toast(errorText(e), 'error'); }
      setBusy(false);
      return;
    }
    setBusy(true);
    try { await rateReply(room, messageId, v, ''); }
    catch (e) { setBusy(false); toast(errorText(e), 'error'); return; }
    setBusy(false);
    setVerdict(v);
    setReason('');
    setFailed(false);
    setOpen(true);
  };

  // Send carries the trimmed reason; Skip, Escape, and a click outside all
  // land here with none — every path is the same PUT of the verdict alone.
  const save = async (why) => {
    if (busy) return;
    setBusy(true);
    setFailed(false);
    try {
      await rateReply(room, messageId, verdict, why ? reason.trim() : '');
      setOpen(false);
    } catch { setFailed(true); }
    setBusy(false);
  };
  const send = () => { void save(true); };
  const skip = () => { void save(false); };

  // The pair hides as one until the row is hovered or anything inside is
  // focused — the user footer's idiom. Once a verdict is stored the active
  // thumb stays out; only the inactive one waits for the hover, and a coarse
  // pointer has no hover, so there it stays out too.
  const wrapCls = cx('relative inline-flex items-center gap-0.5 transition-opacity',
    rated || open ? '' : 'opacity-0 group-hover:opacity-100 focus-within:opacity-100 [@media(pointer:coarse)]:opacity-100');
  const thumbCls = (v) => cx(
    'inline-flex items-center justify-center size-7 rounded-md transition-colors',
    rated === v ? 'text-accent hover:bg-hover' : 'text-faint hover:text-fg hover:bg-hover',
    rated && rated !== v && !open ? 'opacity-0 group-hover:opacity-100 focus-within:opacity-100 [@media(pointer:coarse)]:opacity-100' : '',
  );

  return html`<div class=${wrapCls}>
    <button type="button" class=${thumbCls('like')} aria-label=${FEEDBACK_LABELS.like} title=${FEEDBACK_LABELS.like}
      aria-pressed=${rated === 'like' ? 'true' : 'false'} onClick=${() => press('like')}>
      <${Icon} name="thumbUp" size=${15} />
    </button>
    <button type="button" class=${thumbCls('dislike')} aria-label=${FEEDBACK_LABELS.dislike} title=${FEEDBACK_LABELS.dislike}
      aria-pressed=${rated === 'dislike' ? 'true' : 'false'} onClick=${() => press('dislike')}>
      <${Icon} name="thumbDown" size=${15} />
    </button>
    <${Popover} open=${open} onClose=${skip} layer="top" placement="top-start" label=${FEEDBACK_TITLES[verdict]} class="sm:w-80 p-3 flex flex-col gap-2.5">
      <div class="text-[13px] font-medium">${FEEDBACK_TITLES[verdict]}</div>
      <div class="flex flex-wrap gap-1.5" role="group" aria-label="Reason shortcuts">
        ${FEEDBACK_CHIPS[verdict].map((chip) => html`<button key=${chip} type="button"
          class="h-7 px-2.5 rounded-full border border-line text-xs text-muted hover:text-fg hover:border-accent/60 transition-colors"
          onClick=${() => setReason((cur) => chipAppend(cur, chip))}>${chip}</button>`)}
      </div>
      <textarea rows="3" aria-label="Reason" placeholder="Optional. Say why in your own words."
        class="w-full resize-y rounded-lg bg-panel border border-line px-2.5 py-2 text-[13px] outline-none focus:border-accent"
        value=${reason}
        onInput=${(e) => setReason(e.target.value)}
        onKeyDown=${(e) => {
          if (e.key === 'Enter' && (e.ctrlKey || e.metaKey) && !e.isComposing) { e.preventDefault(); send(); }
        }} />
      <div class="flex items-start justify-between gap-3">
        <span class="text-[11px] leading-4 text-faint">Your reason can become a memory. You review it in Settings → Memory → Suggested.</span>
        ${feedbackCount(reason.length) && html`<span class=${cx('shrink-0 tabular-nums text-[11px]', reason.length > FEEDBACK_REASON_MAX && 'text-bad')}>${reason.length}/${FEEDBACK_REASON_MAX}</span>`}
      </div>
      ${failed && html`<div class="text-xs text-bad" role="alert">Feedback was not saved. Try again.</div>`}
      <div class="flex justify-end gap-2">
        <${Button} kind="ghost" disabled=${busy} onClick=${skip}>Skip</${Button}>
        <${Button} kind="primary" busy=${busy} onClick=${send}>Send</${Button}>
      </div>
    </${Popover}>
  </div>`;
}
