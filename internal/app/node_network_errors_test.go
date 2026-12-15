package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

func TestPairRequestErrorPreservesSpecificRejectionsAndHidesNetworkDetails(t *testing.T) {
	const endpoint = "https://192.0.2.1:17433"
	post := func(err error) error {
		return &url.Error{Op: "Post", URL: endpoint + "/v2/pair/start", Err: err}
	}
	confirm := func(err error) error {
		return i18n.Wrap("err.peer.connect_failed", map[string]string{"endpoint": endpoint}, post(err))
	}
	for _, test := range []struct {
		err error
		key string
	}{
		{context.DeadlineExceeded, "err.peer.pair_timeout"},
		{post(context.DeadlineExceeded), "err.peer.pair_timeout"},
		{confirm(context.DeadlineExceeded), "err.peer.pair_timeout"},
		{confirm(io.EOF), "err.peer.pair_unreachable"},
		{io.ErrUnexpectedEOF, "err.peer.pair_unreachable"},
		{post(&tls.CertificateVerificationError{Err: errors.New("bad certificate")}), "err.peer.invalid_cert"},
		{confirm(i18n.Err("err.peer.identity_changed")), "err.peer.identity_changed"},
		{post(i18n.Err("err.peer.redirect_forbidden")), "err.peer.redirect_forbidden"},
		{i18n.Err("err.peer.pair_window"), "err.peer.pair_window"},
		{i18n.Err("err.peer.invite_expired"), "err.peer.invite_expired"},
	} {
		for _, locale := range []string{"zh-CN", "en-US"} {
			payload := errorPayload(locale, pairRequestError(test.err))
			if len(payload) != 2 || payload["message_key"] != test.key || payload["error"] != i18n.T(locale, test.key) {
				t.Errorf("%s: expected %s without diagnostic args, got %v", locale, test.key, payload)
			}
		}
	}
}

func TestPairAPIInterruptedPostUsesRequestLocale(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	pairingProxy(t, b, func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler) // TLS succeeded, but the peer closed without an HTTP response.
	})
	a.app.Peers.OpenWindow()
	for _, locale := range []string{"zh-CN", "en-US"} {
		body := strings.NewReader(`{"endpoint":"` + b.cfg.Get().Endpoint + `"}`)
		r := httptest.NewRequest("POST", "/api/pair", body)
		r.Header.Set("X-Asterhand-Locale", locale)
		w := httptest.NewRecorder()
		a.app.pairAPI(w, r)
		var payload map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		const key = "err.peer.pair_unreachable"
		if w.Code != http.StatusConflict || len(payload) != 2 || payload["message_key"] != key || payload["error"] != i18n.T(locale, key) {
			t.Fatalf("%s: unexpected pairing response %d %v", locale, w.Code, payload)
		}
	}
}
