//go:build !windows

package managementhost

import "github.com/jackgan90/Asterhand/internal/i18n"

func Run() error { return i18n.Err("err.management.unavailable") }
