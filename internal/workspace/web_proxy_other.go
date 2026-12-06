//go:build !windows

package workspace

import (
	"net/http"
	"net/url"
)

func platformWebProxy(*http.Request) (*url.URL, error) { return nil, nil }
