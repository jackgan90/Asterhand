package managementipc

import "slices"

// Operation names a desktop action and its existing browser equivalent.
// Method and Path are documentation/coverage data, never a dispatch URL.
// A blank pair denotes a native display action.
type Operation struct {
	Name    string
	Method  string
	Path    string
	Group   string
	Control bool
}

// Browser authentication, SSE, legacy POST /api/settings and the browser
// editor callback have no request operation on the private pipe.
var operations = []Operation{
	{"node.info", "GET", "/api/info", "node", false},
	{"node.stop", "POST", "/api/stop", "node", true},
	{"peers.list", "GET", "/api/peers", "node", false},
	{"peers.update_access", "POST", "/api/peers", "human", false},
	{"network.switch", "POST", "/api/network/switch", "human", false},
	{"group.get", "GET", "/api/group", "human", false},
	{"group.discover", "POST", "/api/group/discover", "human", false},
	{"group.create", "POST", "/api/group/create", "human", false},
	{"group.rename", "POST", "/api/group/rename", "human", false},
	{"group.join", "POST", "/api/group/join", "human", false},
	{"group.join_cancel", "POST", "/api/group/join/cancel", "human", false},
	{"group.join_decision", "POST", "/api/group/join/decision", "human", true},
	{"group.leave", "POST", "/api/group/leave", "human", false},
	{"group.remove", "POST", "/api/group/remove", "human", false},

	{"settings.get", "GET", "/api/settings", "settings", false},
	{"settings.save_credential", "POST", "/api/settings/credential", "human", false},
	{"diagnostics.get", "GET", "/api/probe", "node", false},
	{"diagnostics.run", "POST", "/api/probe", "node", false},
	{"desktop.settings_get", "GET", "/api/desktop/settings", "settings", false},
	{"desktop.settings_save", "POST", "/api/desktop/settings", "settings", false},
	{"desktop.locale_save", "POST", "/api/desktop/locale", "settings", false},
	{"desktop.hotkey_check", "POST", "/api/desktop/check", "settings", false},
	{"desktop.retry", "POST", "/api/desktop/retry", "settings", false},
	{"desktop.capture_get", "GET", "/api/desktop/capture", "settings", false},
	{"desktop.shortcut_get", "GET", "/api/desktop/shortcut", "settings", false},
	{"desktop.shortcut_save", "POST", "/api/desktop/shortcut", "settings", false},
	{"desktop.autostart_get", "GET", "/api/desktop/autostart", "settings", false},
	{"desktop.autostart_save", "POST", "/api/desktop/autostart", "settings", false},
	{"desktop.record_start", "POST", "/api/desktop/recording/start", "display", false},
	{"desktop.record_poll", "POST", "/api/desktop/recording/poll", "display", false},
	{"desktop.record_cancel", "POST", "/api/desktop/recording/cancel", "display", false},

	{"commands.list_page", "GET", "/api/local-commands", "commands", false},
	{"commands.get", "GET", "/api/local-commands", "commands", false},
	{"commands.save", "POST", "/api/local-commands", "commands", false},
	{"commands.delete", "POST", "/api/local-commands/delete", "commands", false},
	{"commands.delete_batch", "POST", "/api/local-commands/delete-batch", "commands", false},
	{"commands.pick_script", "POST", "/api/local-commands/browse", "known-path", false},
	{"commands.state", "GET", "/api/local-commands/state", "runs", false},
	{"commands.open_logs", "POST", "/api/local-commands/logs", "commands", false},
	{"commands.stop", "POST", "/api/local-commands/stop", "commands", true},
	{"commands.stop_all", "POST", "/api/local-commands/stop-all", "commands", true},

	{"roles.list", "GET", "/api/roles", "roles", false},
	{"roles.get", "GET", "/api/roles/{id}", "roles", false},
	{"roles.create", "POST", "/api/roles", "roles", false},
	{"roles.patch", "PATCH", "/api/roles/{id}", "roles", false},
	{"roles.archive", "POST", "/api/roles/{id}/archive", "roles", false},
	{"roles.unarchive", "POST", "/api/roles/{id}/unarchive", "human", false},
	{"roles.delete", "DELETE", "/api/roles/{id}", "human", false},
	{"roles.workspace_permission", "POST", "/api/roles/{id}/workspace/permission", "human", false},
	{"roles.metadata_sync_resolve", "POST", "/api/roles/{id}/metadata-sync/resolve", "human", false},
	{"workspace.permission_get", "GET", "/api/workspace/permission", "human", false},
	{"workspace.permission_save", "POST", "/api/workspace/permission", "human", false},
	{"workspace.web_search_get", "GET", "/api/workspace/web-search", "human", false},
	{"workspace.web_search_save", "POST", "/api/workspace/web-search", "human", false},

	{"harnesses.status", "GET", "/api/harnesses/status", "human", false},
	{"harnesses.policy_save", "POST", "/api/harnesses/policy", "human", false},
	{"harnesses.turn_action", "POST", "/api/harnesses/turn-action", "human", true},
	{"workers.list", "GET", "/api/workers/list", "workers", false},
	{"workers.interactions_list", "GET", "/api/workers/list", "human", false},
	{"workers.get", "GET", "/api/workers/get", "workers", false},
	{"workers.turns", "GET", "/api/workers/turns", "workers", false},
	{"workers.result", "GET", "/api/workers/result", "workers", false},
	{"workers.logs", "GET", "/api/workers/logs", "workers", false},
	{"workers.action", "POST", "/api/workers/action", "workers", true},
	{"workers.close_batch", "POST", "/api/workers/close-batch", "workers", false},
	{"workers.interaction_decide", "POST", "/api/workers/interactions/decide", "human", true},
	{"workers.session_auto_approve", "POST", "/api/workers/session-auto-approve", "human", true},
	{"automation.human_call", "POST", "/api/automation/human-call", "composition", false},
	{"files.pick", "", "", "display", false},
	{"shell.open_dir", "", "", "display", false},
}

// Operations returns a snapshot so consumers cannot change the allowlist.
func Operations() []Operation { return slices.Clone(operations) }

func Lookup(name string) (Operation, bool) {
	for _, op := range operations {
		if op.Name == name {
			return op, true
		}
	}
	return Operation{}, false
}
