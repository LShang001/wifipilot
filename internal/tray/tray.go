package tray

import "wifipilot/internal/policy"

// Level is the severity of a notification.
type Level int

const (
	LevelInfo Level = iota
	LevelWarning
	LevelError
)

// Status is what the tray icon and its tooltip show.
type Status struct {
	SSID      string
	Health    policy.Health
	Detail    string
	Suspended bool
}

// Handler receives the menu actions. Every method is called on the tray thread,
// so an implementation must only signal other goroutines and return quickly.
type Handler interface {
	// Tick asks for one immediate policy evaluation.
	Tick()
	// OpenConfig asks for the configuration window.
	OpenConfig()
	// Quit asks the process to stop.
	Quit()
	// ReloadConfig asks for the configuration file to be read again.
	ReloadConfig()
}

// Commands a running tray accepts through the "wifipilot.ui.command" message
// that another process broadcasts.
const (
	CommandOpenSettings = 1
	CommandTick         = 2
	CommandQuit         = 3
	CommandReloadConfig = 4
)

// Tray is the platform tray icon.
type Tray interface {
	// Run pumps the tray message loop until Stop or the menu's Quit is used.
	Run() error
	// SetStatus updates the icon and the tooltip. Safe from any goroutine.
	SetStatus(s Status)
	// Notify shows a desktop notification. Safe from any goroutine.
	Notify(title, body string, level Level)
	// Post runs fn on the tray thread, which is the thread that owns every
	// window. Safe from any goroutine; fn must return quickly.
	Post(fn func())
	// Stop closes the tray icon.
	Stop()
}

// New returns the tray implementation for this platform.
func New(h Handler) (Tray, error) { return newTray(h) }

// AcquireInstance keeps a single tray per user session. When another instance
// already holds the lock it reports alreadyRunning and returns a no-op release.
func AcquireInstance() (release func(), alreadyRunning bool, err error) {
	return acquireInstance(`Local\wifipilot.tray.singleton`)
}

// AcquireDaemon prevents two automatic controllers from competing in one session.
func AcquireDaemon() (release func(), alreadyRunning bool, err error) {
	return acquireInstance(`Local\wifipilot.daemon.singleton`)
}
