package policy

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeClock struct{ t time.Time }

func newClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)}
}
func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

type fakeWifi struct {
	state      State
	switches   []string
	failSwitch map[string]error
	associate  bool
}

func (f *fakeWifi) Read() (State, error) { return f.state, nil }

func (f *fakeWifi) Switch(ssid string) error {
	f.switches = append(f.switches, ssid)
	if err := f.failSwitch[ssid]; err != nil {
		return err
	}
	if f.associate {
		f.setCurrent(ssid)
	}
	return nil
}

func (f *fakeWifi) setCurrent(ssid string) {
	f.state.Current = ssid
	for i := range f.state.Networks {
		f.state.Networks[i].Connected = f.state.Networks[i].SSID == ssid
	}
}

type fakeProbe struct {
	seq     []Sample
	i       int
	current Sample
	calls   int
}

func (p *fakeProbe) Probe() Sample {
	p.calls++
	if p.i < len(p.seq) {
		s := p.seq[p.i]
		p.i++
		return s
	}
	return p.current
}

type fakeRadio struct {
	calls int
	err   error
}

func (r *fakeRadio) TurnOn() error { r.calls++; return r.err }

func healthy() Sample {
	return Sample{Health: Healthy, Latency: 50 * time.Millisecond, Reasons: []Reason{ReasonOK}}
}

func degraded() Sample {
	return Sample{Health: Degraded, Latency: 3 * time.Second, Reasons: []Reason{ReasonSlow}}
}

func failed() Sample {
	return Sample{Health: Failed, Reasons: []Reason{ReasonTransport}}
}

func unknown() Sample { return Sample{Health: Unknown, Reasons: []Reason{ReasonBusy}} }

func net(ssid string, signal int, band Band, saved bool) Network {
	return Network{SSID: ssid, Signal: signal, Band: band, Saved: saved}
}

type harness struct {
	c      *Controller
	clock  *fakeClock
	wifi   *fakeWifi
	probe  *fakeProbe
	radio  *fakeRadio
	events []Event
}

func newHarness(cfg Config, st State) *harness {
	h := &harness{
		clock: newClock(),
		wifi:  &fakeWifi{state: st, associate: true, failSwitch: map[string]error{}},
		probe: &fakeProbe{current: healthy()},
		radio: &fakeRadio{},
	}
	h.c = New(cfg, h.wifi, h.probe, h.wifi, h.radio,
		WithClock(h.clock.now),
		WithEmitter(func(e Event) { h.events = append(h.events, e) }),
	)
	return h
}

func (h *harness) tick() Decision {
	h.clock.advance(h.c.cfg.CheckInterval)
	return h.c.Tick(false)
}

func (h *harness) ticks(n int) Decision {
	var d Decision
	for i := 0; i < n; i++ {
		d = h.tick()
	}
	return d
}

func managed(ssids ...string) []NetworkPolicy {
	out := make([]NetworkPolicy, 0, len(ssids))
	for i, s := range ssids {
		out = append(out, NetworkPolicy{SSID: s, Priority: i, Enabled: true})
	}
	return out
}

func TestHealthyStaysOnCurrentNetwork(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("Main", "Backup")
	h := newHarness(cfg, State{RadioOn: true, Current: "Main", Networks: []Network{
		net("Main", 90, Band5, true), net("Backup", 70, Band5, true),
	}})
	d := h.tick()
	if d.Action != ActionNone {
		t.Fatalf("want no action, got %v (%s)", d.Action, d.Reason)
	}
	if len(h.wifi.switches) != 0 {
		t.Fatalf("unexpected switches: %v", h.wifi.switches)
	}
}

func TestHardDownSwitchesToPreferredCandidate(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("Main", "Backup")
	h := newHarness(cfg, State{RadioOn: true, Current: "Main", Networks: []Network{
		net("Main", 90, Band5, true), net("Backup", 70, Band5, true),
	}})
	h.probe.current = failed()
	if d := h.ticks(cfg.HardFailThreshold - 1); d.Action != ActionNone {
		t.Fatalf("switched too early: %v %s", d.Action, d.Reason)
	}
	d := h.tick()
	if d.Action != ActionSwitch || d.Target != "Backup" {
		t.Fatalf("want switch to Backup, got %v %q (%s)", d.Action, d.Target, d.Reason)
	}
	if d.Trigger != TriggerHardDown {
		t.Fatalf("want hard_down trigger, got %q", d.Trigger)
	}
	if len(h.wifi.switches) != 1 || h.wifi.switches[0] != "Backup" {
		t.Fatalf("unexpected switches: %v", h.wifi.switches)
	}
}

func TestPriorityBeatsSignal(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = []NetworkPolicy{
		{SSID: "A", Priority: 2, Enabled: true},
		{SSID: "B", Priority: 0, Enabled: true},
		{SSID: "C", Priority: 1, Enabled: true},
	}
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true),
		net("B", 30, Band24, true),
		net("C", 99, Band6, true),
	}})
	h.probe.current = failed()
	d := h.ticks(cfg.HardFailThreshold)
	if d.Action != ActionSwitch || d.Target != "B" {
		t.Fatalf("want switch to B (best priority), got %v %q", d.Action, d.Target)
	}
}

func TestHotspotExcludedByDefault(t *testing.T) {
	cfg := DefaultConfig()
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 80, Band5, true),
		{SSID: "Phone", Signal: 99, Band: Band5, Saved: true, Hotspot: true},
	}})
	h.probe.current = failed()
	d := h.ticks(cfg.HardFailThreshold)
	if d.Action != ActionNone || !strings.Contains(d.Reason, "no eligible candidate") {
		t.Fatalf("hotspot must be excluded, got %v (%s)", d.Action, d.Reason)
	}
	if len(h.wifi.switches) != 0 {
		t.Fatalf("unexpected switches: %v", h.wifi.switches)
	}
}

func TestHotspotAllowedWhenConfigured(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ExcludeHotspot = false
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 80, Band5, true),
		{SSID: "Phone", Signal: 99, Band: Band5, Saved: true, Hotspot: true},
	}})
	h.probe.current = failed()
	d := h.ticks(cfg.HardFailThreshold)
	if d.Action != ActionSwitch || d.Target != "Phone" {
		t.Fatalf("want switch to Phone, got %v %q (%s)", d.Action, d.Target, d.Reason)
	}
}

func TestUnsavedNetworkIsNeverACandidate(t *testing.T) {
	cfg := DefaultConfig()
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 80, Band5, true),
		net("Open", 99, Band5, false),
	}})
	h.probe.current = failed()
	d := h.ticks(cfg.HardFailThreshold)
	if d.Action != ActionNone {
		t.Fatalf("unsaved network must not be used, got %v %q", d.Action, d.Target)
	}
}

func TestVerificationFailureTriesNextCandidate(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B", "C")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true), net("C", 70, Band5, true),
	}})
	h.probe.current = failed()
	h.ticks(cfg.HardFailThreshold) // switches to B
	h.probe.current = healthy()
	d := h.tick() // B verifies fine
	if !strings.Contains(d.Reason, "verified") {
		t.Fatalf("want verification, got %q", d.Reason)
	}
	if len(h.wifi.switches) != 1 || h.wifi.switches[0] != "B" {
		t.Fatalf("unexpected switches: %v", h.wifi.switches)
	}
}

func TestVerificationFailureMovesToNextCandidate(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B", "C")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true), net("C", 70, Band5, true),
	}})
	h.probe.current = failed()
	h.ticks(cfg.HardFailThreshold) // switches to B
	d := h.tick()                  // B has no internet either
	if d.Action != ActionSwitch || d.Target != "C" {
		t.Fatalf("want next candidate C, got %v %q (%s)", d.Action, d.Target, d.Reason)
	}
	if len(h.wifi.switches) != 2 || h.wifi.switches[1] != "C" {
		t.Fatalf("unexpected switches: %v", h.wifi.switches)
	}
}

func TestBackoffExcludesCandidateUntilItExpires(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BackoffBase = 30 * time.Second
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true),
	}})
	now := h.clock.now()
	h.c.penalize("B", now)

	cands := h.c.rank(h.wifi.state, "A", now)
	for _, s := range cands {
		if s.SSID == "B" && s.Eligible {
			t.Fatalf("B must be backing off, got %+v", s)
		}
	}
	h.clock.advance(31 * time.Second)
	cands = h.c.rank(h.wifi.state, "A", h.clock.now())
	for _, s := range cands {
		if s.SSID == "B" && !s.Eligible {
			t.Fatalf("B must be eligible again, got %+v", s)
		}
	}
}

func TestBackoffGrowsExponentially(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BackoffBase = 30 * time.Second
	cfg.BackoffMax = 5 * time.Minute
	h := newHarness(cfg, State{RadioOn: true})
	now := h.clock.now()
	h.c.penalize("B", now)
	if got := h.c.stats["b"].backoffUntil.Sub(now); got != 30*time.Second {
		t.Fatalf("first backoff = %v, want 30s", got)
	}
	h.c.penalize("B", now)
	if got := h.c.stats["b"].backoffUntil.Sub(now); got != 60*time.Second {
		t.Fatalf("second backoff = %v, want 60s", got)
	}
	for i := 0; i < 10; i++ {
		h.c.penalize("B", now)
	}
	if got := h.c.stats["b"].backoffUntil.Sub(now); got != cfg.BackoffMax {
		t.Fatalf("capped backoff = %v, want %v", got, cfg.BackoffMax)
	}
}

func TestCooldownBlocksSoftTrigger(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Cooldown = 300 * time.Second
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true),
	}})
	h.probe.current = failed()
	h.ticks(cfg.HardFailThreshold) // switch to B
	h.probe.current = healthy()
	h.tick() // B verified

	h.probe.current = degraded()
	d := h.ticks(13) // just past the 120s slow window
	if d.Action != ActionNone || !strings.Contains(d.Reason, "cooldown") {
		t.Fatalf("cooldown must block the soft trigger, got %v (%s)", d.Action, d.Reason)
	}
	h.clock.advance(200 * time.Second)
	d = h.tick()
	if d.Action != ActionSwitch || d.Trigger != TriggerSlow {
		t.Fatalf("want sustained_slow switch after cooldown, got %v %q (%s)", d.Action, d.Trigger, d.Reason)
	}
}

func TestHardDownIgnoresCooldownButRespectsMinGap(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Cooldown = 300 * time.Second
	// 把最小间隔设得比冷却更长，才能把「最小间隔」这条分支真正走到：
	// 原来的 15 秒在上一次切换后 30 秒就过期了，那段断言其实是空断言。
	cfg.MinSwitchGap = 60 * time.Second
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true),
	}})
	h.probe.current = failed()
	h.ticks(cfg.HardFailThreshold) // switch to B
	h.probe.current = healthy()
	h.tick() // verified, last switch is now

	h.probe.current = failed()
	d := h.ticks(cfg.HardFailThreshold) // hard down, but inside the minimum gap
	if d.Action != ActionNone || !strings.Contains(d.Reason, "minimum switch gap") {
		t.Fatalf("hard down must wait for the minimum switch gap, got %v (%s)", d.Action, d.Reason)
	}
	h.clock.advance(cfg.MinSwitchGap) // the gap has now elapsed
	d = h.tick()
	if d.Action != ActionSwitch || d.Trigger != TriggerHardDown {
		t.Fatalf("hard down must override cooldown, got %v %q (%s)", d.Action, d.Trigger, d.Reason)
	}
}

func TestIntermittentTrigger(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true),
	}})
	seq := []Sample{}
	for i := 0; i < 6; i++ {
		seq = append(seq, failed(), healthy())
	}
	h.probe.seq = seq
	var d Decision
	for i := 0; i < len(seq); i++ {
		d = h.tick()
		if d.Action == ActionSwitch {
			break
		}
	}
	if d.Action != ActionSwitch || d.Trigger != TriggerIntermittent {
		t.Fatalf("want intermittent switch, got %v %q (%s)", d.Action, d.Trigger, d.Reason)
	}
}

func TestSustainedSlowTrigger(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true),
	}})
	h.probe.current = degraded()
	if d := h.ticks(12); d.Action != ActionNone {
		t.Fatalf("switched before the slow window elapsed: %v (%s)", d.Action, d.Reason)
	}
	d := h.tick()
	if d.Action != ActionSwitch || d.Trigger != TriggerSlow {
		t.Fatalf("want sustained_slow switch, got %v %q (%s)", d.Action, d.Trigger, d.Reason)
	}
}

func TestUnmanagedNetworkSuspends(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "Guest", Networks: []Network{
		net("Guest", 90, Band5, true), net("A", 80, Band5, true), net("B", 70, Band5, true),
	}})
	h.probe.current = failed()
	d := h.tick()
	if d.Action != ActionSuspend {
		t.Fatalf("want suspend on unmanaged network, got %v (%s)", d.Action, d.Reason)
	}
	if h.probe.calls != 0 {
		t.Fatalf("must not probe an unmanaged network, calls=%d", h.probe.calls)
	}
	if len(h.wifi.switches) != 0 {
		t.Fatalf("unexpected switches: %v", h.wifi.switches)
	}
}

func TestDisconnectedRecovery(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "", Networks: []Network{
		net("A", 80, Band5, true), net("B", 70, Band5, true),
	}})
	d := h.tick()
	if d.Action != ActionSwitch || d.Target != "A" || d.Trigger != TriggerDisconnected {
		t.Fatalf("want disconnected recovery to A, got %v %q %q (%s)", d.Action, d.Target, d.Trigger, d.Reason)
	}

	cfg.RecoverDisconnected = false
	h2 := newHarness(cfg, State{RadioOn: true, Current: "", Networks: []Network{
		net("A", 80, Band5, true),
	}})
	d = h2.tick()
	if d.Action != ActionSuspend {
		t.Fatalf("want suspend when recovery is disabled, got %v (%s)", d.Action, d.Reason)
	}
}

func TestRadioOffIsTurnedOn(t *testing.T) {
	cfg := DefaultConfig()
	h := newHarness(cfg, State{RadioOn: false})
	d := h.tick()
	if d.Action != ActionRadioOn {
		t.Fatalf("want radio_on, got %v", d.Action)
	}
	if h.radio.calls != 1 {
		t.Fatalf("radio.TurnOn calls = %d, want 1", h.radio.calls)
	}
}

func TestFailbackDisabledByDefault(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "B", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true),
	}})
	d := h.tick()
	if d.Action != ActionNone {
		t.Fatalf("failback must be off by default, got %v (%s)", d.Action, d.Reason)
	}
}

func TestFailbackVerifiesPreferredNetwork(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Failback = true
	cfg.FailbackStable = time.Second
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Visible: true, Current: "B", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true),
	}})
	if d := h.tick(); d.Action != ActionNone {
		t.Fatalf("first healthy sample must start the stability window: %+v", d)
	}
	d := h.tick()
	if d.Action != ActionFailback || d.Target != "A" {
		t.Fatalf("want failback to A, got %v %q (%s)", d.Action, d.Target, d.Reason)
	}
	h.probe.current = healthy()
	d = h.tick()
	if !strings.Contains(d.Reason, "verified") {
		t.Fatalf("want verification of A, got %q", d.Reason)
	}
	if h.c.Status().Pending != "" {
		t.Fatalf("pending must be cleared after verification")
	}
}

func TestFailbackRevertsWhenPreferredHasNoInternet(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Failback = true
	cfg.FailbackStable = time.Second
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Visible: true, Current: "B", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true),
	}})
	h.ticks(2) // failback to A once B has been healthy long enough
	h.probe.current = failed()
	h.c.Tick(true)
	if len(h.wifi.switches) != 1 || h.c.Status().Pending != "A" {
		t.Fatalf("dry-run modified the pending failback: %v", h.wifi.switches)
	}
	d := h.tick() // A has no internet -> revert
	if d.Action != ActionSwitch || d.Target != "B" {
		t.Fatalf("want revert to B, got %v %q (%s)", d.Action, d.Target, d.Reason)
	}
	if len(h.wifi.switches) != 2 || h.wifi.switches[1] != "B" {
		t.Fatalf("unexpected switches: %v", h.wifi.switches)
	}
	if s := h.c.stats["a"]; s.backoffUntil.IsZero() {
		t.Fatalf("A must be backing off after a failed failback")
	}
	if h.c.Status().Pending != "B" {
		t.Fatal("rollback must await verification")
	}
	h.probe.current = healthy()
	if d := h.tick(); h.c.Status().Current != "B" || h.c.Status().Pending != "" || d.Sample.Health != Healthy {
		t.Fatalf("rollback must verify B: %+v", d)
	}
}

func TestVerificationWaitsForAddressAndExpires(t *testing.T) {
	cfg := DefaultConfig()
	cfg.HardFailThreshold = 1
	h := newHarness(cfg, State{RadioOn: true, Visible: true, Current: "A", Networks: []Network{
		net("A", 70, Band5, true), net("B", 90, Band5, true),
	}})
	h.probe.current = failed()
	if d := h.tick(); d.Target != "B" {
		t.Fatalf("setup should switch to B: %+v", d)
	}
	h.probe.current = Sample{Health: Failed, Reasons: []Reason{ReasonNoAddress}}
	if d := h.tick(); len(h.wifi.switches) != 1 || h.c.Status().Pending != "B" {
		t.Fatalf("must allow DHCP to complete: %+v", d)
	}
	h.probe.current = unknown()
	h.clock.advance(cfg.VerifyTimeout)
	h.tick()
	if h.c.Status().Pending == "B" || !h.c.stats["b"].backoffUntil.After(h.clock.now()) {
		t.Fatal("verification must expire and back off after the deadline")
	}
}

func TestManualInterventionCancelsVerification(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true), net("Guest", 60, Band5, true),
	}})
	h.probe.current = failed()
	h.ticks(cfg.HardFailThreshold) // switch to B, pending verification
	h.wifi.setCurrent("Guest")
	d := h.tick()
	if d.Action != ActionSuspend {
		t.Fatalf("want suspend on manual switch, got %v (%s)", d.Action, d.Reason)
	}
	if h.c.Status().Pending != "" {
		t.Fatalf("pending must be cleared")
	}
	if len(h.wifi.switches) != 1 {
		t.Fatalf("no further switches expected, got %v", h.wifi.switches)
	}
}

func TestAssociationTimeoutPenalisesTarget(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true),
	}})
	h.wifi.associate = false // the OS never associates
	h.probe.current = failed()
	h.ticks(cfg.HardFailThreshold)
	h.clock.advance(cfg.VerifyTimeout + time.Second)
	d := h.tick()
	if !strings.Contains(d.Reason, "no candidate is left") {
		t.Fatalf("want no candidate left, got %q", d.Reason)
	}
	if s := h.c.stats["b"]; s.backoffUntil.IsZero() {
		t.Fatalf("B must be backing off after an association timeout")
	}
}

func TestUnknownProbeDoesNotChangeState(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true),
	}})
	h.probe.current = unknown()
	d := h.ticks(5)
	if d.Action != ActionNone || !strings.Contains(d.Reason, "unknown") {
		t.Fatalf("want no action on unknown verdict, got %v (%s)", d.Action, d.Reason)
	}
	if s := h.c.stats["a"]; s != nil && (s.failStreak != 0 || len(s.samples) != 0) {
		t.Fatalf("unknown samples must not be recorded: %+v", s)
	}
}

func TestDryRunNeverSwitches(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true),
	}})
	h.probe.current = failed()
	var d Decision
	for i := 0; i < cfg.HardFailThreshold; i++ {
		h.clock.advance(cfg.CheckInterval)
		d = h.c.Tick(true)
	}
	if d.Action != ActionSwitch || d.Target != "B" {
		t.Fatalf("dry run must still report the decision, got %v %q", d.Action, d.Target)
	}
	if len(h.wifi.switches) != 0 {
		t.Fatalf("dry run must not switch, got %v", h.wifi.switches)
	}
	if h.c.Status().Pending != "" {
		t.Fatalf("dry run must not create a pending verification")
	}
}

func TestSwitchErrorPenalisesTarget(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true), net("B", 80, Band5, true),
	}})
	h.wifi.failSwitch["B"] = errors.New("access denied")
	h.probe.current = failed()
	d := h.ticks(cfg.HardFailThreshold)
	if d.Action != ActionNone || !strings.Contains(d.Reason, "access denied") {
		t.Fatalf("want reported switch failure, got %v (%s)", d.Action, d.Reason)
	}
	if s := h.c.stats["b"]; s.backoffUntil.IsZero() {
		t.Fatalf("B must be backing off after a failed switch request")
	}
}

func TestRankPutsEligibleFirst(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Networks = managed("A", "B", "C")
	h := newHarness(cfg, State{RadioOn: true, Current: "A", Networks: []Network{
		net("A", 90, Band5, true),
		net("B", 80, Band5, true),
		net("C", 99, Band5, false),
	}})
	cands := h.c.rank(h.wifi.state, "A", h.clock.now())
	if len(cands) != 3 {
		t.Fatalf("want 3 candidates, got %d", len(cands))
	}
	if cands[0].SSID != "B" || !cands[0].Eligible {
		t.Fatalf("first candidate must be the eligible B, got %+v", cands[0])
	}
	for _, s := range cands[1:] {
		if s.Eligible {
			t.Fatalf("only B is eligible, got %+v", s)
		}
	}
}

func TestValidateConfig(t *testing.T) {
	if err := DefaultConfig().Validate(); err != nil {
		t.Fatalf("default config must be valid: %v", err)
	}
	cases := map[string]func(*Config){
		"zero interval":     func(c *Config) { c.CheckInterval = 0 },
		"zero hard fail":    func(c *Config) { c.HardFailThreshold = 0 },
		"bad intermittent":  func(c *Config) { c.IntermittentThreshold = 99 },
		"zero slow latency": func(c *Config) { c.SlowLatency = 0 },
		"bad backoff":       func(c *Config) { c.BackoffMax = time.Second },
		"empty ssid":        func(c *Config) { c.Networks = []NetworkPolicy{{SSID: ""}} },
		"duplicate ssid": func(c *Config) {
			c.Networks = []NetworkPolicy{{SSID: "A"}, {SSID: "a"}}
		},
		"negative priority": func(c *Config) { c.Networks = []NetworkPolicy{{SSID: "A", Priority: -1}} },
	}
	for name, mutate := range cases {
		cfg := DefaultConfig()
		mutate(&cfg)
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}
