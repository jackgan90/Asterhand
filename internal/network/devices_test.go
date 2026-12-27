package network

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestVisibleDevicesFromTailnetOnly(t *testing.T) {
	var status tailStatus
	err := json.Unmarshal([]byte(`{"BackendState":"Running","Peer":{
  "b":{"HostName":"b","OS":"macOS","Online":false,"TailscaleIPs":["100.127.255.254"]},
  "mobile":{"OS":"iOS","Online":false,"TailscaleIPs":["100.64.0.3"]},
  "tablet":{"OS":"ANDROID","Online":true,"TailscaleIPs":["100.64.0.4"]},
  "a":{"DNSName":"a.tail.","Online":true,"TailscaleIPs":["fd7a:115c:a1e0::1","100.64.0.2"]},
  "c":{"HostName":"c","Online":true,"TailscaleIPs":["10.0.0.4","100.63.255.255","100.128.0.1","127.0.0.1"]}
 }}`), &status)
	rows, allowed, online := status.devices()
	if err != nil || len(rows) != 2 || rows[0].Name != "a.tail" || rows[0].Endpoint != "https://100.64.0.2:17433" || rows[1].Online {
		t.Fatalf("unexpected peer list: %v %v", rows, err)
	}
	if len(allowed) != 4 || !allowed["https://100.64.0.3:17433"] || !allowed["https://100.64.0.4:17433"] {
		t.Fatal("the display filter changed tailnet membership")
	}
	if !online["https://100.64.0.2:17433"] || online["https://100.127.255.254:17433"] || online["https://100.64.0.3:17433"] || !online["https://100.64.0.4:17433"] {
		t.Fatalf("unexpected online map: %v", online)
	}
	if _, known := EndpointReachability(t.Context(), "127.0.0.1:17433", "https://127.0.0.1:17434"); known {
		t.Fatal("loopback listener should not report known Tailnet reachability")
	}
	status.BackendState = "NeedsLogin"
	if rows, allowed, online := status.devices(); rows != nil || allowed != nil || online != nil {
		t.Fatal("accepted inactive network")
	}
}

func TestBoundedSharedStatus(t *testing.T) {
	var output statusOutput
	if _, err := output.Write(make([]byte, maxStatusBytes)); err != nil {
		t.Fatal(err)
	}
	if _, err := output.Write([]byte{0}); err == nil || !output.oversized || output.buf.Len() != maxStatusBytes {
		t.Fatal("output cap not enforced")
	}
	var runs atomic.Int32
	ready := make(chan struct{})
	c := statusCache{load: func() snapshot {
		runs.Add(1)
		<-ready
		return snapshot{status: Status{State: "Running"}}
	}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if c.read(ctx).status.State != "error" {
		t.Fatal("cancelled waiter did not return")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if c.read(t.Context()).status.State != "Running" {
				t.Error("lost shared status")
			}
		})
	}
	close(ready)
	wg.Wait()
	if runs.Load() != 1 {
		t.Fatal("concurrent queries not combined")
	}
	c.until = time.Time{}
	if c.read(t.Context()).status.State != "Running" || runs.Load() != 2 {
		t.Fatal("cache did not expire")
	}
}
