package main

import "github.com/jackgan90/Asterhand/internal/platform/shellopen"

func openBrowser(address string) error { return shellopen.Open(address) }
