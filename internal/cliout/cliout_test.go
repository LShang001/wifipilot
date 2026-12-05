package cliout

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"
)

type sampleNet struct {
	SSID   string `json:"ssid"`
	Signal int    `json:"signal"`
	Band   string `json:"band"`
}

func newBuffer() *bytes.Buffer { return &bytes.Buffer{} }

func TestDataJSONEnvelope(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatJSON})

	if err := w.Data(map[string]any{"ssid": "Home", "signal": 90}); err != nil {
		t.Fatalf("Data: %v", err)
	}

	want := "{\"ok\":true,\"data\":{\"signal\":90,\"ssid\":\"Home\"}}" + "\n"
	if got := out.String(); got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if errBuf.Len() != 0 {
		t.Errorf("stderr = %q, want empty", errBuf.String())
	}
	if got := w.ExitCode(); got != ExitOK {
		t.Errorf("ExitCode = %d, want %d", got, ExitOK)
	}
}

func TestDataJSONEnvelopeStruct(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatJSON})

	if err := w.Data(sampleNet{SSID: "Home", Signal: 70, Band: "5GHz"}); err != nil {
		t.Fatalf("Data: %v", err)
	}

	want := "{\"ok\":true,\"data\":{\"ssid\":\"Home\",\"signal\":70,\"band\":\"5GHz\"}}" + "\n"
	if got := out.String(); got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
}

func TestDataJSONDoesNotEscapeHTML(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatJSON})

	if err := w.Data(map[string]any{"url": "http://host/?a=1&b=2"}); err != nil {
		t.Fatalf("Data: %v", err)
	}

	if strings.Contains(out.String(), "\\u0026") {
		t.Errorf("stdout = %q, want unescaped ampersand", out.String())
	}
	if !strings.Contains(out.String(), "a=1&b=2") {
		t.Errorf("stdout = %q, want raw ampersand", out.String())
	}
}

func TestFailJSONEnvelope(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatJSON})

	w.Fail(ExitNotFound, "not_found", "no such network")

	want := "{\"ok\":false,\"error\":{\"code\":\"not_found\",\"message\":\"no such network\",\"exit\":3}}" + "\n"
	if got := errBuf.String(); got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
	if got := w.ExitCode(); got != ExitNotFound {
		t.Errorf("ExitCode = %d, want %d", got, ExitNotFound)
	}
}

func TestFailJSONLEnvelopeGoesToStderr(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatJSONL})

	w.Fail(ExitTimeout, "timeout", "probe timed out")

	want := "{\"ok\":false,\"error\":{\"code\":\"timeout\",\"message\":\"probe timed out\",\"exit\":4}}" + "\n"
	if got := errBuf.String(); got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
}

func TestFailEmptyNameFallsBackToCodeName(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatJSON})

	w.Fail(ExitTimeout, "", "probe timed out")

	if !strings.Contains(errBuf.String(), "\"code\":\"timeout\"") {
		t.Errorf("stderr = %q, want code timeout", errBuf.String())
	}
}

func TestEventJSONLWritesOneLinePerCall(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatJSONL})

	if err := w.Event(map[string]any{"kind": "switch", "ssid": "Home"}); err != nil {
		t.Fatalf("Event: %v", err)
	}
	if err := w.Event(map[string]any{"kind": "probe", "ssid": "Cafe"}); err != nil {
		t.Fatalf("Event: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2: %q", len(lines), out.String())
	}
	if lines[0] != "{\"kind\":\"switch\",\"ssid\":\"Home\"}" {
		t.Errorf("line 0 = %q", lines[0])
	}
	if lines[1] != "{\"kind\":\"probe\",\"ssid\":\"Cafe\"}" {
		t.Errorf("line 1 = %q", lines[1])
	}
	if !strings.HasSuffix(out.String(), "\n") {
		t.Errorf("stdout = %q, want trailing newline", out.String())
	}
}

func TestEventIsNoOpOutsideJSONL(t *testing.T) {
	for _, format := range []Format{FormatText, FormatJSON} {
		var out, errBuf bytes.Buffer
		w := New(&out, &errBuf, Options{Format: format})

		if err := w.Event(map[string]any{"kind": "switch"}); err != nil {
			t.Fatalf("Event: %v", err)
		}
		if out.Len() != 0 {
			t.Errorf("format %d: stdout = %q, want empty", format, out.String())
		}
		if errBuf.Len() != 0 {
			t.Errorf("format %d: stderr = %q, want empty", format, errBuf.String())
		}
	}
}

func TestDataJSONLWritesOneLineWithoutEnvelope(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatJSONL})

	if err := w.Data(map[string]any{"ssid": "Home"}); err != nil {
		t.Fatalf("Data: %v", err)
	}

	want := "{\"ssid\":\"Home\"}\n"
	if got := out.String(); got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
}

func TestFormatTextDataWritesNothing(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatText})

	if err := w.Data(sampleNet{SSID: "Home"}); err != nil {
		t.Fatalf("Data: %v", err)
	}

	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
	if errBuf.Len() != 0 {
		t.Errorf("stderr = %q, want empty", errBuf.String())
	}
}

func TestFormatTextFailWritesErrorLine(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatText})

	w.Fail(ExitInvalid, "invalid", "bad value")

	want := "error: bad value\n"
	if got := errBuf.String(); got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
	if got := w.ExitCode(); got != ExitInvalid {
		t.Errorf("ExitCode = %d, want %d", got, ExitInvalid)
	}
}

func TestProjectStruct(t *testing.T) {
	got, err := Project(sampleNet{SSID: "Home", Signal: 70, Band: "5GHz"}, []string{"ssid", "signal"})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}

	want := map[string]any{"ssid": "Home", "signal": float64(70)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectMap(t *testing.T) {
	got, err := Project(map[string]any{"a": 1, "b": 2, "c": 3}, []string{"a", "c"})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}

	want := map[string]any{"a": float64(1), "c": float64(3)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectSliceOfStructsKeepsOrder(t *testing.T) {
	in := []sampleNet{
		{SSID: "A", Signal: 10, Band: "2.4GHz"},
		{SSID: "B", Signal: 20, Band: "5GHz"},
		{SSID: "C", Signal: 30, Band: "6GHz"},
	}

	got, err := Project(in, []string{"ssid"})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}

	want := []any{
		map[string]any{"ssid": "A"},
		map[string]any{"ssid": "B"},
		map[string]any{"ssid": "C"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectNestedObject(t *testing.T) {
	in := map[string]any{
		"ssid":  "Home",
		"radio": map[string]any{"ssid": "inner", "band": "5GHz", "channel": 36},
	}

	got, err := Project(in, []string{"ssid", "radio"})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}

	want := map[string]any{
		"ssid":  "Home",
		"radio": map[string]any{"ssid": "inner"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}

	// A nested object is only reachable when its own key is requested.
	got, err = Project(in, []string{"ssid"})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	want = map[string]any{"ssid": "Home"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectNestedArrayElements(t *testing.T) {
	in := map[string]any{
		"ssid": "Home",
		"nets": []any{
			map[string]any{"ssid": "A", "band": "5GHz"},
			map[string]any{"ssid": "B", "band": "2.4GHz"},
		},
	}

	got, err := Project(in, []string{"ssid", "nets"})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}

	want := map[string]any{
		"ssid": "Home",
		"nets": []any{
			map[string]any{"ssid": "A"},
			map[string]any{"ssid": "B"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectUnknownFieldIsAbsentNotError(t *testing.T) {
	got, err := Project(map[string]any{"a": 1}, []string{"nope"})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}

	want := map[string]any{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectCaseInsensitive(t *testing.T) {
	got, err := Project(map[string]any{"SSID": "Home", "Signal": 70}, []string{"ssid"})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}

	want := map[string]any{"SSID": "Home"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}

	got, err = Project(sampleNet{SSID: "Home", Signal: 70}, []string{"SSID"})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	want = map[string]any{"ssid": "Home"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectWithoutFieldsReturnsValueUnchanged(t *testing.T) {
	in := sampleNet{SSID: "Home", Signal: 70}

	got, err := Project(in, nil)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if !reflect.DeepEqual(got, in) {
		t.Errorf("got %#v, want %#v", got, in)
	}

	got, err = Project(in, []string{})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if !reflect.DeepEqual(got, in) {
		t.Errorf("got %#v, want %#v", got, in)
	}
}

func TestProjectScalarAndScalarSliceUnchanged(t *testing.T) {
	got, err := Project("hello", []string{"a"})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if got != "hello" {
		t.Errorf("got %#v, want %q", got, "hello")
	}

	got, err = Project([]string{"a", "b"}, []string{"a"})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	want := []any{"a", "b"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestProjectRejectsUnserializableValue(t *testing.T) {
	if _, err := Project(map[string]any{"fn": func() {}}, []string{"fn"}); err == nil {
		t.Fatal("Project: want error for unserializable value")
	}
}

func TestDataAppliesFieldsProjection(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatJSON, Fields: []string{"ssid"}})

	if err := w.Data(sampleNet{SSID: "Home", Signal: 70, Band: "5GHz"}); err != nil {
		t.Fatalf("Data: %v", err)
	}

	want := "{\"ok\":true,\"data\":{\"ssid\":\"Home\"}}\n"
	if got := out.String(); got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
}

func TestParseFields(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"a, b,,c", []string{"a", "b", "c"}},
		{"a", []string{"a"}},
		{"  a  ,  b  ", []string{"a", "b"}},
		{"", nil},
		{"   ", nil},
		{",,", nil},
	}

	for _, tc := range cases {
		got := ParseFields(tc.in)
		if len(got) != len(tc.want) {
			t.Errorf("ParseFields(%q) = %#v, want %#v", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("ParseFields(%q) = %#v, want %#v", tc.in, got, tc.want)
				break
			}
		}
	}
}

func TestExitCodeKeepsFirstFailureAndStillWritesMessages(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatJSON})

	w.Fail(ExitNotFound, "not_found", "first")
	w.Fail(ExitError, "error", "second")

	if got := w.ExitCode(); got != ExitNotFound {
		t.Errorf("ExitCode = %d, want %d", got, ExitNotFound)
	}

	lines := strings.Split(strings.TrimSuffix(errBuf.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d stderr lines, want 2: %q", len(lines), errBuf.String())
	}
	if !strings.Contains(lines[0], "first") || !strings.Contains(lines[1], "second") {
		t.Errorf("stderr = %q, want both messages", errBuf.String())
	}
}

func TestExitCodeIsOKWithoutFailure(t *testing.T) {
	w := New(newBuffer(), newBuffer(), Options{})
	if got := w.ExitCode(); got != ExitOK {
		t.Errorf("ExitCode = %d, want %d", got, ExitOK)
	}
}

func TestNameForCode(t *testing.T) {
	want := map[int]string{
		ExitOK:          "ok",
		ExitError:       "error",
		ExitUsage:       "usage",
		ExitNotFound:    "not_found",
		ExitTimeout:     "timeout",
		ExitInvalid:     "invalid",
		ExitNoCandidate: "no_candidate",
		ExitDegraded:    "degraded",
		ExitUnhealthy:   "unhealthy",
	}

	for code, name := range want {
		if got := NameForCode(code); got != name {
			t.Errorf("NameForCode(%d) = %q, want %q", code, got, name)
		}
	}

	for _, code := range []int{7, 99, -1} {
		if got := NameForCode(code); got != "error" {
			t.Errorf("NameForCode(%d) = %q, want %q", code, got, "error")
		}
	}
}

func TestExitCodeTableIsSortedAndComplete(t *testing.T) {
	table := ExitCodeTable()

	known := []int{
		ExitOK, ExitError, ExitUsage, ExitNotFound, ExitTimeout,
		ExitInvalid, ExitNoCandidate, ExitDegraded, ExitUnhealthy,
	}
	if len(table) != len(known) {
		t.Fatalf("table has %d entries, want %d", len(table), len(known))
	}

	for i, e := range table {
		if i > 0 && table[i-1].Code >= e.Code {
			t.Errorf("table not ascending: %d then %d", table[i-1].Code, e.Code)
		}
		if e.Name == "" || e.Summary == "" {
			t.Errorf("entry %d incomplete: %+v", e.Code, e)
		}
	}

	for _, code := range known {
		found := false
		for _, e := range table {
			if e.Code == code {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("code %d missing from table", code)
		}
	}
}

func TestNilWritersDoNotPanic(t *testing.T) {
	w := New(nil, nil, Options{Format: FormatJSON})

	if err := w.Data(sampleNet{SSID: "Home"}); err != nil {
		t.Errorf("Data: %v", err)
	}
	if err := w.Event(map[string]any{"kind": "switch"}); err != nil {
		t.Errorf("Event: %v", err)
	}
	w.Fail(ExitError, "error", "boom")
	if got := w.ExitCode(); got != ExitError {
		t.Errorf("ExitCode = %d, want %d", got, ExitError)
	}
}

func TestTimeoutIsExposedUnchanged(t *testing.T) {
	w := New(newBuffer(), newBuffer(), Options{Timeout: 7 * time.Second})
	if got := w.Timeout(); got != 7*time.Second {
		t.Errorf("Timeout = %v, want %v", got, 7*time.Second)
	}
}
