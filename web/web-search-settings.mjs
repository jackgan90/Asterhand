import {$} from './ui.mjs';
import {t} from './i18n.mjs';
import {setText, setTone} from './settings-feedback.mjs';

const endpoint = '/api/workspace/web-search';
const keyProviders = new Set(['tavily', 'brave', 'exa']);

export function webSearchSettings({api, post, listen, session}) {
  const section = $('#web-search-settings');
  if (!section) return {show() {}, open() {}, stop() {}, relocalize() {}};

  const provider = $('#web-search-provider'), keyBox = $('#web-search-key-box'), key = $('#web-search-key');
  const urlBox = $('#web-search-url-box'), url = $('#web-search-url'), save = $('#web-search-save');
  const clear = $('#web-search-clear'), status = $('#web-search-status'), dialog = $('#settings');
  let state, generation = 0, pending = false, visible = false, message = '';

  function paint() {
    section.hidden = !visible;
    section.setAttribute('aria-busy', String(pending));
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

  function alive(scope, epoch) {
    return Boolean(scope?.active && epoch === generation);
  }

  function accept(latest) {
    state = latest;
    provider.value = latest.provider;
    key.value = '';
    url.value = '';
  }

  async function open() {
    const scope = session(), epoch = ++generation;
    pending = true;
    message = 'web.settings.web_search.loading';
    paint();
    try {
      const latest = await api(endpoint);
      if (alive(scope, epoch)) {
        accept(latest);
        message = '';
      }
    } catch {
      if (alive(scope, epoch)) {
        state = null;
        message = 'web.settings.web_search.load_failed';
      }
    } finally {
      if (alive(scope, epoch)) {
        pending = false;
        paint();
      }
    }
  }

  async function update(clearKey = false) {
    const scope = session(), epoch = generation;
    if (!alive(scope, epoch) || !visible || !state || pending) return;
    const selected = provider.value;
    const payload = {expected_revision: state.revision, provider: selected};
    if (clearKey) payload.clear_api_key = true;
    else if (keyProviders.has(selected) && key.value.trim()) payload.api_key = key.value;
    else if (selected === 'searxng' && url.value.trim()) payload.base_url = url.value;
    pending = true;
    message = 'web.settings.web_search.loading';
    paint();
    try {
      const latest = await post(endpoint, payload);
      if (alive(scope, epoch)) {
        accept(latest);
        message = 'web.settings.web_search.saved';
      }
    } catch (error) {
      if (!alive(scope, epoch)) return;
      if (error.code === 'revision_conflict' || error.messageKey === 'err.web_search.conflict') {
        await open();
        if (alive(scope, epoch + 1) && state) {
          message = 'web.settings.web_search.conflict';
          paint();
        }
      } else {
        message = error.messageKey === 'err.web_search.invalid_endpoint'
          ? 'web.settings.web_search.invalid_endpoint' : 'web.settings.web_search.save_failed';
      }
    } finally {
      if (alive(scope, epoch)) {
        pending = false;
        paint();
      }
    }
  }

  function stop() {
    generation++;
    pending = false;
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

  return {open, stop, relocalize: paint, show(enabled) {
    visible = enabled;
    if (!enabled) key.value = '';
    paint();
  }};
}
