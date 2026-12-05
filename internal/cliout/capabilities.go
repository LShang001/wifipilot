// Machine-readable description of the CLI, printed by the capabilities
// command so that an agent can discover what it can call.

package cliout

// Capabilities is the machine-readable description of the CLI, printed by a
// "capabilities" command so an agent can discover what it can call.
type Capabilities struct {
	Name        string      `json:"name"`
	Version     string      `json:"version"`
	Platform    string      `json:"platform"`
	GlobalFlags []Flag      `json:"global_flags"`
	Commands    []Command   `json:"commands"`
	ExitCodes   []ExitCode  `json:"exit_codes"`
	ConfigKeys  []ConfigKey `json:"config_keys"`
}

// Command describes one callable command.
type Command struct {
	Name           string `json:"name"`
	Summary        string `json:"summary"`
	Usage          string `json:"usage"`
	MutatesNetwork bool   `json:"mutates_network"` // true when it can change the Wi-Fi association
	Flags          []Flag `json:"flags"`
	ExitCodes      []int  `json:"exit_codes"`
}

// Flag describes one command line flag.
type Flag struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Default string `json:"default,omitempty"`
	Summary string `json:"summary"`
}

// ExitCode describes one stable exit code.
type ExitCode struct {
	Code    int    `json:"code"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
}

// ConfigKey describes one configuration key.
type ConfigKey struct {
	Key     string `json:"key"`
	Type    string `json:"type"`
	Default string `json:"default,omitempty"`
	Summary string `json:"summary"`
}

// ExitCodeTable returns the documented exit codes, in ascending order, with
// the names used in the error envelope (for example ExitNotFound becomes
// "not_found").
func ExitCodeTable() []ExitCode {
	return []ExitCode{
		{Code: ExitOK, Name: "ok", Summary: "success"},
		{Code: ExitError, Name: "error", Summary: "unexpected runtime failure"},
		{Code: ExitUsage, Name: "usage", Summary: "bad flags or arguments"},
		{Code: ExitNotFound, Name: "not_found", Summary: "unknown network name or unknown config key"},
		{Code: ExitTimeout, Name: "timeout", Summary: "the operation did not finish in time"},
		{Code: ExitInvalid, Name: "invalid", Summary: "a value was rejected by validation"},
		{Code: ExitNoCandidate, Name: "no_candidate", Summary: "nothing eligible to switch to"},
		{Code: ExitDegraded, Name: "degraded", Summary: "probe verdict: reachable but slow"},
		{Code: ExitUnhealthy, Name: "unhealthy", Summary: "probe verdict: no internet"},
	}
}

// NameForCode maps an exit code to its envelope name; unknown codes map to
// "error".
func NameForCode(code int) string {
	for _, e := range ExitCodeTable() {
		if e.Code == code {
			return e.Name
		}
	}
	return "error"
}
