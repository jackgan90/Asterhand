package privatedirs

import "testing"

func TestCommonIncludesNodeAndExtraHomes(t *testing.T) {
	roots := Common("/node/home", "/dev/group", "", "/dev/peer")
	want := map[string]bool{
		"/node/home": false,
		"/dev/group": false,
		"/dev/peer":  false,
	}
	for _, r := range roots {
		if r.Label == "asterhand-home" {
			if r.Path == "" {
				t.Fatal("unexpected empty asterhand-home path")
			}
			if _, ok := want[r.Path]; ok {
				want[r.Path] = true
			}
		}
	}
	for p, seen := range want {
		if !seen {
			t.Errorf("missing expected asterhand-home root %q", p)
		}
	}
}
