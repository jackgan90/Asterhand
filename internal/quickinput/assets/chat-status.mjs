import {turnStatus, awaitingReply} from './chat-model.mjs';
import {t} from './i18n.mjs';

// Business state controls the animation. Text is never parsed to infer a turn.
export function replyStatusView(container) {
  const label = document.createElement('span');
  const dots = document.createElement('span');
  dots.className = 'reply-dots';
  dots.setAttribute('aria-hidden', 'true');
  container.replaceChildren(label, dots);
  let cacheHint = '', content = '', hintOnly = false;
  let visible = false, replying = false;
  const update = () => { dots.hidden = !visible || !replying; dots.textContent = replying ? '...' : ''; };
  function refreshLabel() {
    const text = cacheHint && hintOnly ? cacheHint : [cacheHint, content].filter(Boolean).join(' · ');
    // Avoid replacing the live-region text on every reconciliation tick.
    if (label.textContent !== text) label.textContent = text;
    container.title = text;
    // Idle means only the key hint is shown; command mode may then hide the row.
    container.dataset.idle = String(hintOnly && !cacheHint);
  }
  function message(text, active = false, idle = false) {
    content = text;
    hintOnly = idle;
    refreshLabel();
    replying = active;
    update();
  }
  update();
  return {
    offline(show) {
      const hint = show ? t('quickinput.ui.cache_offline') : '';
      if (hint === cacheHint) return;
      cacheHint = hint;
      refreshLabel();
    },
    message,
    turn(turn, suffix = '', submitting = false) {
      message([turnStatus(turn, submitting), suffix].filter(Boolean).join(' · '),
        submitting || awaitingReply(turn), !turn && !submitting && !suffix);
    },
    visible(value) { visible = value; update(); },
    dispose() { visible = false; replying = false; update(); },
  };
}
