package cmd

import (
	"strings"
	"testing"

	"github.com/ESP-ODIN/cli/internal"
)

func TestReinstallState(t *testing.T) {
	pinned := func(version, sha, subdir string) internal.Agent {
		return internal.Agent{Name: "doc-sync", Version: version, Source: &internal.AgentSource{URL: "u", Sha256: sha, Subdir: subdir}}
	}
	cur := pinned("0.1.0", "aaa", "doc-sync")
	cases := []struct {
		name      string
		prev      internal.Agent
		installed bool
		next      internal.Agent
		dirOK     bool
		upToDate  bool
		note      string
	}{
		{"not installed", internal.Agent{}, false, cur, false, false, ""},
		{"same published code", cur, true, cur, true, true, ""},
		{"files missing", cur, true, cur, false, false, "incomplète"},
		{"old odin clone", internal.Agent{Name: "doc-sync", Version: "0.1.0"}, true, cur, true, false, "ancienne version"},
		{"new version", cur, true, pinned("0.2.0", "bbb", "doc-sync"), true, false, "0.1.0 → 0.2.0"},
		{"unpinned --repo", cur, true, pinned("", "", "doc-sync"), true, false, "Remplace"},
	}
	for _, c := range cases {
		upToDate, note := reinstallState(c.prev, c.installed, c.next, c.dirOK)
		if upToDate != c.upToDate || !strings.Contains(note, c.note) || (c.note == "" && note != "") {
			t.Errorf("%s: got (%v, %q), want (%v, ~%q)", c.name, upToDate, note, c.upToDate, c.note)
		}
	}
}
