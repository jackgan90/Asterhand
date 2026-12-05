package network

import "testing"

func TestListenerValidationAndEffectiveState(t *testing.T) {
	for _, value := range []string{"127.0.0.1:17433", "100.121.127.89:17433", "[::1]:17433", "0.0.0.0:17433"} {
		if err := ValidateListener(value); err != nil {
			t.Fatal(value, err)
		}
	}
	for _, value := range []string{"", "localhost:17433", ":17433", "127.0.0.1:0", "127.0.0.1:65536"} {
		if ValidateListener(value) == nil {
			t.Fatal("accepted", value)
		}
	}
	if !ListenerMatches("0.0.0.0:17433", "[::]:17433") || !ListenerMatches(":17433", "[::]:17433") || !ListenerMatches(":17433", "0.0.0.0:17433") || !ListenerMatches("127.0.0.1:0", "127.0.0.1:31415") || !ListenerMatches("192.168.1.23:017433", "192.168.1.23:17433") {
		t.Fatal("wildcard, ephemeral, or leading-zero port listener mismatch")
	}
	if ListenerMatches("localhost:17433", "127.0.0.1:17433") {
		t.Fatal("hostname listener unexpectedly matched IP listener")
	}
	if ListenerMatches("100.121.127.89:17433", "127.0.0.1:17433") {
		t.Fatal("pending network change treated as active")
	}
	if ConnectionWarning("https://100.121.127.89:17433", "100.121.127.89:17433", "100.121.127.89:17433") != "" {
		t.Fatal("valid connection warns")
	}
	if ConnectionWarning("https://127.0.0.1:17433", "127.0.0.1:17433", "127.0.0.1:17433") == "" {
		t.Fatal("loopback not explained")
	}
	if !LoopbackEndpoint("https://LOCALHOST:17433") || !LoopbackListener("LOCALHOST:17433") {
		t.Fatal("case bypass")
	}
	for _, value := range []string{"", "   ", "127.0.0.1:17433", "0.0.0.0:17433"} {
		if err := ValidateOptionalListener(value); err != nil {
			t.Fatal("optional listener rejected", value, err)
		}
	}
	for _, value := range []string{"localhost:17433", "invalid", ":17433", "127.0.0.1:0"} {
		if ValidateOptionalListener(value) == nil {
			t.Fatal("optional listener accepted invalid", value)
		}
	}
}
