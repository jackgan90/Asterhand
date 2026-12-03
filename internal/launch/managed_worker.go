package launch

import "os"

// IsManagedAntigravityWorker identifies Asterhand's own agy process tree.
// Other managed harnesses share the worker marker but use their native MCP isolation.
func IsManagedAntigravityWorker() bool {
	return os.Getenv("ASTERHAND_MANAGED_WORKER") == "1" && os.Getenv("ASTERHAND_MANAGED_HARNESS") == "antigravity"
}
