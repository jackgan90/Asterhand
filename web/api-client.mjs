import {getLocale, localizeMessage, t} from "./sharedweb/i18n.mjs";

/**
 * @typedef {import("../types/settings.d.ts").ApiError} ApiError
 */

/**
 * @param {{fetch?: typeof fetch, EventSource?: typeof EventSource}} [deps]
 */
export function apiClient({fetch: request = globalThis.fetch, EventSource: Source = globalThis.EventSource} = {}) {
  let csrf = "", authentication = Promise.resolve();
  /**
   * @param {string} path
   * @param {RequestInit} [options]
   * @returns {Promise<any>}
   */
  async function requestJSON(path, options = {}) {
    // The UI only addresses this node; no endpoint or authentication registry.
    if (!path.startsWith("/api/") || /[\\#]/.test(path)) throw new Error(t("web.api.same_origin_only"));
    const response = await request(path, {
      ...options,
      headers:{
        "Content-Type":"application/json",
        "X-Asterhand-CSRF":csrf,
        "X-Asterhand-Locale":getLocale(),
        ...options.headers,
      },
    });
    const data = await response.json();
    if (!response.ok) {
      const fallback = data?.error || t("web.api.request_failed", {status: response.status});
      const message = localizeMessage(data?.message_key, data?.message_args, fallback);
      /** @type {ApiError} */
      const error = new Error(message);
      error.status = response.status;
      error.details = data;
      error.messageKey = data?.message_key || "";
      error.messageArgs = data?.message_args || null;
      error.rawMessage = data?.error || "";
      throw error;
    }
    return data;
  }
  /**
   * @param {string} path
   * @param {RequestInit} [options]
   * @returns {Promise<any>}
   */
  async function api(path, options) {
    // Wait for the complete Cookie/body transaction before issuing UI requests.
    await authentication;
    return requestJSON(path, options);
  }
  /** @param {string} path @param {any} [data] */
  const post = (path, data = {}) => api(path, {method:"POST", body:JSON.stringify(data)});
  /** @param {string} path @param {any} [data] */
  const patch = (path, data = {}) => api(path, {method:"PATCH", body:JSON.stringify(data)});
  /** @param {string} path @param {any} [data] */
  const del = (path, data = {}) => api(path, {method:"DELETE", body:JSON.stringify(data)});
  /**
   * @param {string} [token]
   * @param {() => boolean} [isCurrent]
   */
  function authenticate(token, isCurrent = () => true) {
    const transaction = authentication.then(async () => {
      if (!isCurrent()) return;
      const result = await requestJSON(token ? "/api/login" : "/api/session",
        token ? {method:"POST", body:JSON.stringify({token})} : undefined);
      // A sent login can update the Cookie even after its UI session ended.
      // Complete that pair before the next authentication changes either half.
      csrf = result.csrf;
    });
    authentication = transaction.catch(() => {});
    return transaction;
  }
  return {api, post, patch, del, authenticate, stream: (/** @type {string} */ page) => new Source(page ? '/api/stream?editor_page='+encodeURIComponent(page) : '/api/stream')};
}
