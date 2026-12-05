package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestCheckColorAcceptsTheDocumentedValues(t *testing.T) {
	for _, value := range []string{"", "auto", "always", "never", "AUTO", "Never", " always "} {
		c := common{color: value}
		if err := c.checkColor(); err != nil {
			t.Errorf("checkColor(%q) = %v, want nil", value, err)
		}
	}
}

func TestCheckColorRejectsAnUnknownValue(t *testing.T) {
	c := common{color: "bogus"}
	if err := c.checkColor(); err == nil {
		t.Error("checkColor(bogus) = nil, want an error")
	}
}

func TestColorIsAGlobalFlagWithAValue(t *testing.T) {
	if !globalFlagTakesValue("color") {
		t.Error("the color flag does not take a value")
	}
}

func TestSplitGlobalsKeepsTheColorValue(t *testing.T) {
	cmd, rest, ok := splitGlobals([]string{"--color", "always", "status"})
	if !ok {
		t.Fatal("splitGlobals did not find a command")
	}
	if cmd != "status" {
		t.Errorf("cmd = %q, want status", cmd)
	}
	want := []string{"--color", "always"}
	if !reflect.DeepEqual(rest, want) {
		t.Errorf("rest = %q, want %q", rest, want)
	}
}

func TestCapabilitiesDescribesTheColorFlag(t *testing.T) {
	for _, f := range capabilitiesGlobalFlags() {
		if f.Name != "color" {
			continue
		}
		if f.Type != "string" {
			t.Errorf("type = %q, want string", f.Type)
		}
		if f.Default != "auto" {
			t.Errorf("default = %q, want auto", f.Default)
		}
		if f.Summary == "" {
			t.Error("the summary is empty")
		}
		return
	}
	t.Error("the color flag is missing from the global flags")
}

func TestUsageDocumentsTheColorFlag(t *testing.T) {
	var buf bytes.Buffer
	usage(&buf)
	if !strings.Contains(buf.String(), "--color") {
		t.Error("the usage does not mention --color")
	}
}

func TestWriterAppliesTheColorFlagToTheTextOutput(t *testing.T) {
	c := common{format: "text", color: "always"}
	if !c.writer().Palette().Enabled() {
		t.Error("the text writer has no active palette")
	}

	c = common{format: "json", color: "always"}
	if c.writer().Palette().Enabled() {
		t.Error("the JSON writer has an active palette")
	}

	c = common{format: "text", color: "never"}
	if c.writer().Palette().Enabled() {
		t.Error("the text writer has an active palette")
	}
}
