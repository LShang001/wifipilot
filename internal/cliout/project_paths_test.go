package cliout

import (
	"reflect"
	"testing"
)

func project(t *testing.T, v any, fields ...string) any {
	t.Helper()
	out, err := Project(v, fields)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	return out
}

func TestProjectDottedPath(t *testing.T) {
	v := map[string]any{
		"radio_on": true,
		"current":  map[string]any{"ssid": "home", "signal": 84},
	}
	got := project(t, v, "current.ssid")
	want := map[string]any{"current": map[string]any{"ssid": "home"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectDottedPathLeafKeepsSubtree(t *testing.T) {
	v := map[string]any{
		"current": map[string]any{
			"link": map[string]any{"rate": float64(100), "band": "5g"},
			"ssid": "home",
		},
	}
	got := project(t, v, "current.link")
	want := map[string]any{"current": map[string]any{
		"link": map[string]any{"rate": float64(100), "band": "5g"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectDottedPathInArray(t *testing.T) {
	v := map[string]any{"networks": []any{
		map[string]any{"ssid": "a", "signal": 70},
		map[string]any{"other": 1},
		map[string]any{"ssid": "b", "signal": 40},
	}}
	got := project(t, v, "networks.ssid")
	want := map[string]any{"networks": []any{
		map[string]any{"ssid": "a"},
		map[string]any{"ssid": "b"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectDottedAndPlainMerge(t *testing.T) {
	v := map[string]any{
		"radio_on": true,
		"current":  map[string]any{"ssid": "home", "signal": 84},
	}
	got := project(t, v, "radio_on", "current.ssid")
	want := map[string]any{
		"radio_on": true,
		"current":  map[string]any{"ssid": "home"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectDottedPathMissing(t *testing.T) {
	v := map[string]any{"current": map[string]any{"ssid": "home"}}
	got := project(t, v, "current.nope")
	want := map[string]any{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectPlainBehaviourUnchanged(t *testing.T) {
	v := map[string]any{
		"radio_on": true,
		"current":  map[string]any{"ssid": "home", "signal": 84},
	}
	got := project(t, v, "current")
	want := map[string]any{"current": map[string]any{}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("plain name projected a nested object: got %#v, want %#v", got, want)
	}
}
