package app

// Browsers scope cookies by host, not by port. Every home has a stable node ID.
func (a *App) sessionCookieName() string {
	return "asterhand_session_" + a.Config.Get().NodeID
}
