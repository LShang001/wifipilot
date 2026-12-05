package main

import (
	"reflect"
	"testing"
)

func TestSplitGlobals(t *testing.T) {
	cases := []struct {
		name string
		args []string
		cmd  string
		rest []string
		ok   bool
	}{
		{"plain", []string{"status"}, "status", nil, true},
		{"flags after", []string{"status", "--json"}, "status", []string{"--json"}, true},
		{"flag before", []string{"--json", "status"}, "status", []string{"--json"}, true},
		{"value before", []string{"--fields", "ssid,signal", "status"}, "status", []string{"--fields", "ssid,signal"}, true},
		{"equals before", []string{"--format=json", "status"}, "status", []string{"--format=json"}, true},
		{"mixed", []string{"--json", "status", "--timeout", "5s"}, "status", []string{"--json", "--timeout", "5s"}, true},
		{"subcommand", []string{"--json", "config", "get", "probe.fail_threshold"}, "config", []string{"--json", "get", "probe.fail_threshold"}, true},
		{"no command", []string{"--json"}, "", []string{"--json"}, false},
		{"empty", nil, "", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, rest, ok := splitGlobals(tc.args)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if cmd != tc.cmd {
				t.Errorf("cmd = %q, want %q", cmd, tc.cmd)
			}
			if tc.ok && !reflect.DeepEqual(rest, tc.rest) {
				t.Errorf("rest = %q, want %q", rest, tc.rest)
			}
		})
	}
}
