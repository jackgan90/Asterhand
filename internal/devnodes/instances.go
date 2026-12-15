// Package devnodes describes the explicitly selected local development group.
// No environment variable or data directory enables this mode implicitly.
package devnodes

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

type Instance struct {
	Name, Web, Peer, Endpoint, Home string
	Headless                        bool
}

type group struct {
	root      string
	self      Instance
	peers     []Instance
	protected []string
}

// The launcher accepts exactly these three integer fields. Decoding directly
// into a struct also accepts case variants and repeated keys.
func readManifest(data []byte) (int, int, bool) {
	d := json.NewDecoder(bytes.NewReader(data))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return 0, 0, false
	}
	values := make(map[string]int, 3)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		var n int
		if err != nil || !ok || d.Decode(&n) != nil {
			return 0, 0, false
		}
		if _, duplicate := values[name]; duplicate {
			return 0, 0, false
		}
		values[name] = n
	}
	token, err = d.Token()
	count, base := values["count"], values["base_port"]
	ok := err == nil && token == json.Delim('}') && d.Decode(new(any)) == io.EOF &&
		len(values) == 3 && values["schema"] == 1 && count >= 2 && count <= 3 && base >= 1024 && base <= 65536-2*count
	return count, base, ok
}

// A development process serves exactly one instance for its lifetime.
var current atomic.Pointer[group]

func Current() (Instance, bool) {
	if g := current.Load(); g != nil {
		return g.self, true
	}
	return Instance{}, false
}

// Candidates returns only other local instances. Their identity and permissions
// must still be established through the normal peer protocol.
func Candidates() []Instance {
	if g := current.Load(); g != nil {
		return append([]Instance(nil), g.peers...)
	}
	return nil
}

// ProtectedRoots includes the complete development group (including peer
// homes) and the user's normal data locations. The workspace keeps its own
// explicit grant, as it does when running with a single home.
func ProtectedRoots() []string {
	if g := current.Load(); g != nil {
		return append([]string(nil), g.protected...)
	}
	return nil
}

func Activate(path, name string, headless bool, normalHomes ...string) (Instance, error) {
	g, err := readGroup(path, name)
	if err != nil {
		return Instance{}, err
	}
	g.self.Headless = headless
	g.protected = append(g.protected, normalHomes...)
	if !current.CompareAndSwap(nil, g) {
		return Instance{}, i18n.Err("err.devnodes.invalid_group")
	}
	return g.self, nil
}

func readGroup(path, name string) (*group, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	root := filepath.Dir(path)
	if filepath.Base(path) != "nodes.json" || filepath.Base(filepath.Dir(root)) != "dev-nodes" {
		return nil, i18n.Err("err.devnodes.invalid_group")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return nil, err
	}
	count, base, valid := readManifest(b)
	if len(b) > 4096 || !valid {
		return nil, i18n.Err("err.devnodes.invalid_group")
	}
	g := &group{root: root, protected: []string{root}}
	for index := 0; index < count; index++ {
		port := base + 2*index
		peer := fmt.Sprintf("127.0.0.1:%d", port+1)
		id := string(rune('A' + index))
		node := Instance{
			Name: id, Web: fmt.Sprintf("127.0.0.1:%d", port),
			Peer: peer, Endpoint: "https://" + peer,
			Home: filepath.Join(root, id, "home"),
		}
		if id == name {
			g.self = node
		} else {
			g.peers = append(g.peers, node)
		}
	}
	if g.self.Name == "" {
		return nil, i18n.Err("err.devnodes.invalid_group")
	}
	return g, nil
}
