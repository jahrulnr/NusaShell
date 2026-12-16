// The reply-rating rules that are not rendering: what a thumb press does
// to the stored rating, what a reason chip adds to the draft, and when
// the length counter shows. The server owns the verdict set, the 500-rune
// bound, and which replies are rateable; these only name the copy.

// The popup's title and shortcut chips per verdict — the owner's words,
// verbatim.
export const FEEDBACK_TITLES = {
  like: 'What made this answer good?',
  dislike: 'What was wrong with this answer?',
};
export const FEEDBACK_CHIPS = {
  like: ['Accurate', 'Clear', 'Right tone'],
  dislike: ['Wrong', 'Off-topic', 'Too long', 'Incomplete'],
};
export const FEEDBACK_LABELS = { like: 'Good answer', dislike: 'Bad answer' };

// The reason bound the server enforces; the counter wakes up before it.
export const FEEDBACK_REASON_MAX = 500;
export const FEEDBACK_COUNT_FROM = 400;

// feedbackClick is what pressing a thumb does to the stored rating:
// 'clear' removes the rating the thumb already carries, 'set' saves an
// unrated reply's verdict, and 'switch' replaces the other verdict's.
// The popup then asks why for the two that save.
export function feedbackClick(feedback, verdict) {
  if (feedback?.verdict === verdict) return 'clear';
  return feedback ? 'switch' : 'set';
}

// chipAppend adds a chip's words to the reason: one space separates them
// from what is already typed; an empty box takes the chip as it is. The
// chip never replaces the draft.
export function chipAppend(reason, chip) {
  const cur = String(reason || '').trimEnd();
  return cur ? cur + ' ' + chip : chip;
}

// feedbackCount shows the length once the reason is long enough to
// deserve a look — information below the bound, a warning past it (the
// count span carries text-bad then, as the memory editor's counters do).
export function feedbackCount(len) {
  return len > FEEDBACK_COUNT_FROM;
}
