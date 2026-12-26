package chatmedia

import (
	"fmt"
	"os"
	"testing"

	"github.com/jackgan90/Asterhand/internal/chatmedia/chatmediatest"
)

func TestMain(m *testing.M) {
	cleanup, err := chatmediatest.EnsureEnv()
	if err != nil {
		fmt.Fprintf(os.Stderr, "chatmedia TestMain: %v\n", err)
		os.Exit(1)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}
