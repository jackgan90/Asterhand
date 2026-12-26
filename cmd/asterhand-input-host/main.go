package main

import (
	"os"

	"github.com/jackgan90/Asterhand/internal/inputhost"
)

func main() {
	if inputhost.Run(os.Args[1:]) != nil {
		os.Exit(1)
	}
}
