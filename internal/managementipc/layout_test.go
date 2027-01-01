package managementipc

import "testing"

func TestWindowLayoutCommand(t *testing.T) {
	check := func(c WindowCommand, valid bool) {
		t.Helper()
		m := Message{Type: WindowAction, ID: "a", Payload: Body(c)}
		if (Validate(m, FromHost) == nil) != valid || Validate(m, FromNode) == nil {
			t.Fatalf("unexpected command admission: %+v", c)
		}
	}
	check(WindowCommand{Action: "open_chat"}, true)
	check(WindowCommand{Action: "restore"}, true)
	for _, v := range []Layout{
		{Nodes: 220, Commands: 194, Workers: 270},
		{Nodes: 340, Commands: 360, Workers: 300, Expanded: true},
	} {
		check(WindowCommand{Action: "layout", Layout: &v}, true)
		check(WindowCommand{Action: "layout", Layout: &v, Placement: &Placement{}}, false)
		check(WindowCommand{Action: "open_chat", Layout: &v}, false)
		check(WindowCommand{Action: "restore", Layout: &v}, false)
		v.Nodes = 341
		check(WindowCommand{Action: "layout", Layout: &v}, false)
	}
	check(WindowCommand{Action: "layout"}, false)
}
