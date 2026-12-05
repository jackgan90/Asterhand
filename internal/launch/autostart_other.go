//go:build !windows

package launch

// Non-Windows platforms return an unsupported AutoStartBackend until native
// platform implementations are implemented and verified on target hardware:
//   - darwin (autostart_darwin.go): per-user LaunchAgent plist in ~/Library/LaunchAgents
//     (RunAtLoad=true, KeepAlive=false, LimitLoadToSessionType=Aqua)
//   - linux  (autostart_linux.go):  $XDG_CONFIG_HOME/autostart/asterhand.desktop or systemd --user
// Adding a new platform also requires generalizing FindInstallation executable discovery
// in installation.go alongside that platform's installer packaging.
func newPlatformAutoStartBackend(string) AutoStartBackend {
	return unsupportedAutoStartBackend{}
}
