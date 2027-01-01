// Command asterhand-management-host is the private GUI companion of a node.
package main

import (
	"os"

	"github.com/jackgan90/Asterhand/internal/managementhost"
)

func main() {
	if managementhost.Run() != nil {
		os.Exit(1)
	}
}
