import {$} from './sharedweb/ui.mjs';
import {t} from './sharedweb/i18n.mjs';
import {createSettingsTracker, isRevisionConflict} from './settings-async.mjs';
import {setText, setTone} from './settings-feedback.mjs';

const endpoint = '/api/workspace/web-search';
const keyProviders = new Map([
  ['tavily', 'web.settings.web_search.tavily'],
  ['brave', 'web.settings.web_search.brave'],
  ['exa', 'web.settings.web_search.exa'],
]);

export function webSearchSettings({api, post, listen, session, confirm}) {
  const section = $('#web-search-settings');
  if (!section) return {show() {}, open() {}, refresh() {}, stop() {}, relocalize() {}, closeState: () => ({pending: false})};

  const sectionEl = section;
  const provider = /** @type {HTMLSelectElement} */ ($('#web-search-provider'));
  const keyBox = /** @type {HTMLElement} */ ($('#web-search-key-box'));
  const key = /** @type {HTMLInputElement} */ ($('#web-search-key'));
  const urlBox = /** @type {HTMLElement} */ ($('#web-search-url-box'));
  const url = /** @type {HTMLInputElement} */ ($('#web-search-url'));
  const save = /** @type {HTMLButtonElement} */ ($('#web-search-save'));
  const clear = /** @type {HTMLButtonElement} */ ($('#web-search-clear'));
  const status = /** @type {HTMLElement} */ ($('#web-search-status'));
  const dialog = /** @type {HTMLDialogElement} */ ($('#settings'));
  const tracker = createSettingsTracker(session);
  /** @type {any} */
  let state;
  let visible = false, message = '', refreshSequence = 0;

  function paint() {
    const pending = tracker.isPending();
    sectionEl.hidden = !visible;
    sectionEl.setAttribute('aria-busy', String(pending));
    const selected = provider.value;
    const active = state?.provider === selected;
    keyBox.hidden = !keyProviders.has(selected);
    urlBox.hidden = selected !== 'searxng';
    clear.hidden = !(active && state?.has_key);
    provider.disabled = key.disabled = url.disabled = save.disabled = clear.disabled = pending || !state;
    const stateKey = selected === 'builtin' ? 'web.settings.web_search.builtin_hint'
      : selected === 'searxng' ? (active && state?.endpoint_configured
        ? 'web.settings.web_search.endpoint_saved' : 'web.settings.web_search.endpoint_missing')
      : (active && state?.has_key ? 'web.settings.web_search.key_saved' : 'web.settings.web_search.key_missing');
    const label = message ? t(message) : t(stateKey);
    setText(status, message === 'web.settings.web_search.saved' ? label + ' ' + t(stateKey) : label);
    setTone(status, message && message !== 'web.settings.web_search.loading' && message !== 'web.settings.web_search.saved' ? 'error' : '');
  }

  function accept(latest) {
    state = latest;
    provider.value = latest.provider;
    key.value = '';
    url.value = '';
  }

  function open() {
    return tracker.runGuardedLoad({
      before() {
        message = 'web.settings.web_search.loading';
        paint();
      },
      load: () => api(endpoint),
      onSuccess(latest) {
        accept(latest);
        message = '';
      },
      onError() {
        state = null;
        message = 'web.settings.web_search.load_failed';
      },
      onSettled: paint,
    });
  }

  async function refresh() {
    const scope = session(), gen = tracker.guard.current(), seq = ++refreshSequence;
    const latest = await api(endpoint);
    if (!tracker.guard.isAlive(scope, gen) || seq !== refreshSequence || tracker.isPending()) return;
    const draft = closeState();
    if (draft.dirty || draft.sensitive) return;
    accept(latest);
    message = '';
    paint();
  }

  async function update(clearKey = false) {
    const selected = provider.value;
    if (clearKey) {
      const scope = session(), revision = state?.revision, gen = tracker.guard.current();
      const label = keyProviders.get(selected);
      if (!visible || !state?.has_key || selected !== state.provider || !label) return;
      if (!await confirm(t('web.settings.web_search.clear_confirm', {provider: t(label)}))) return;
      if (!tracker.guard.isAlive(scope, gen) || selected !== provider.value ||
          selected !== state?.provider || !state.has_key || revision !== state.revision) return;
    }
    /** @type {Record<string, any>} */
    let payload;
    await tracker.runGuardedSave({
      canRun: () => Boolean(visible && state),
      before() {
        refreshSequence++;
        payload = {expected_revision: state.revision, provider: selected};
        if (clearKey) payload.clear_api_key = true;
        else if (keyProviders.has(selected) && key.value.trim()) payload.api_key = key.value;
        else if (selected === 'searxng' && url.value.trim()) payload.base_url = url.value;
        message = 'web.settings.web_search.loading';
        paint();
      },
      save: () => post(endpoint, payload),
      onSuccess(latest) {
        accept(latest);
        message = 'web.settings.web_search.saved';
      },
      async onError(error, {scope}) {
        if (isRevisionConflict(error, ['err.web_search.conflict'])) {
          const reloaded = await open();
          if (!reloaded.stale && tracker.guard.isAlive(scope, reloaded.gen) && state) {
            message = 'web.settings.web_search.conflict';
            paint();
          }
        } else {
          message = error.messageKey === 'err.web_search.invalid_endpoint'
            ? 'web.settings.web_search.invalid_endpoint' : 'web.settings.web_search.save_failed';
        }
      },
      onSettled: paint,
    });
  }

  function stop() {
    tracker.reset();
    state = null;
    message = '';
    key.value = '';
    url.value = '';
  }

  listen(provider, 'change', () => {
    key.value = '';
    url.value = '';
    message = '';
    paint();
  });
  listen(save, 'click', () => void update());
  listen(clear, 'click', () => void update(true));
  listen(dialog, 'close', stop);

  function closeState() {
    return {
      dirty: Boolean(state && (provider.value !== state.provider || url.value)),
      sensitive: Boolean(key.value), pending: Boolean(state && tracker.isPending()),
      revision: state?.revision,
    };
  }

  return {open, refresh, stop, closeState, relocalize: paint, show(enabled) {
    visible = enabled;
    if (!enabled) key.value = '';
    paint();
  }};
}
