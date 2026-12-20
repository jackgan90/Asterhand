// This adapter owns the only direct WebView2 API dependency. Protocol and draft
// state remain in the editor; native source/version/generation checks remain Go.
export function webview2Bridge(host = window.chrome.webview) {
  return {
    send:message => host.postMessage(message),
    subscribe(callback) {
      const listener = event => callback(event.data);
      host.addEventListener("message", listener);
      return () => host.removeEventListener("message", listener);
    },
    // The callback must consume the view synchronously. Release it even for
    // stale messages that the current document ignores.
    subscribeBuffer(callback) {
      if (typeof host.releaseBuffer !== "function") return null;
      const listener = event => {
        let buffer = null;
        try {
          buffer = event.getBuffer();
        } catch {
          // Let the consumer try its ordinary resource URL instead.
        }
        try {
          callback(event.additionalData, buffer);
        } finally {
          if (buffer) host.releaseBuffer(buffer);
        }
      };
      try {
        host.addEventListener("sharedbufferreceived", listener);
      } catch {
        return null;
      }
      return () => host.removeEventListener("sharedbufferreceived", listener);
    },
  };
}
