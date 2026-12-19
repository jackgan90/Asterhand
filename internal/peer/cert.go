package peer

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
)

func identity(cert *x509.Certificate) (string, error) {
	id := cert.Subject.CommonName
	if len(id) < 16 || len(id) > 128 || cert.VerifyHostname(id) != nil || cert.CheckSignatureFrom(cert) != nil ||
		time.Now().Before(cert.NotBefore) || time.Now().After(cert.NotAfter) {
		return "", i18n.Err("err.peer.invalid_cert")
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return "", i18n.Err("err.peer.invalid_cert")
		}
	}
	return id, nil
}
func certificateText(cert *x509.Certificate) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
}

func ClientIdentity(state *tls.ConnectionState) (model.Peer, error) {
	if state == nil || len(state.PeerCertificates) != 1 {
		return model.Peer{}, i18n.Err("err.peer.invalid_cert")
	}
	cert := state.PeerCertificates[0]
	id, err := identity(cert)
	return model.Peer{ID: id, Certificate: certificateText(cert)}, err
}

func (m *Manager) AuthenticateTLS(r *http.Request) (model.Peer, error) {
	client, err := ClientIdentity(r.TLS)
	if err != nil {
		return model.Peer{}, err
	}
	p, err := m.Get(client.ID)
	if err != nil || p.Revoked || p.Certificate != client.Certificate ||
		p.GroupID == "" || p.GroupID != r.Header.Get("X-Asterhand-Group") ||
		p.PairID == "" || p.PairID != r.Header.Get("X-Asterhand-Relation") {
		return model.Peer{}, i18n.Err("err.peer.identity_changed")
	}
	return p, nil
}
