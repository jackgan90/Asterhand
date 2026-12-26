//go:build !windows

package web

import (
	"net/http"
	"net/url"
)

func platformProxy(*http.Request) (*url.URL, error) { return nil, nil }
