import {t} from './i18n.mjs';

// Local-only plain-text metadata drift notice for Quick-Input (ADR-AST-023).
// Never parses untrusted backend names as HTML; always writes via textContent.
export function chatRoleSync(element, client) {
  let alerts = [];
  const dismissed = new Set();

  function render() {
    if (!element) return;
    if (!client.local || client.remote) {
      element.hidden = true;
      element.replaceChildren();
      return;
    }
    const current = alerts.find(a => a.role_id === client.role && !dismissed.has(a.role_id + ':' + a.status + ':' + (a.backend_name || '')));
    if (!current) {
      element.hidden = true;
      element.replaceChildren();
      return;
    }
    element.hidden = false;
    element.dataset.status = current.status;
    const text = document.createElement('span');
    text.className = 'chat-role-sync-text';
    if (current.status === 'unparseable') {
      text.textContent = t('quickinput.role_sync.unparseable', {role: current.role_name || current.role_id});
    } else {
      text.textContent = t('quickinput.role_sync.drift', {
        role: current.role_name || current.role_id,
        backend: current.backend_name || t('quickinput.role_sync.placeholder'),
      });
    }
    const dismiss = document.createElement('button');
    dismiss.type = 'button';
    dismiss.className = 'chat-role-sync-dismiss';
    dismiss.textContent = '×';
    dismiss.title = t('quickinput.nav.cancel');
    dismiss.setAttribute('aria-label', t('quickinput.nav.cancel'));
    dismiss.addEventListener('click', () => {
      dismissed.add(current.role_id + ':' + current.status + ':' + (current.backend_name || ''));
      render();
    });
    element.replaceChildren(text, dismiss);
  }

  return {
    update(next) {
      if (Array.isArray(next)) alerts = next;
      render();
    },
    render,
  };
}
