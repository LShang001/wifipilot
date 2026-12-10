package policy

import (
	"slices"
	"sort"
	"strings"
	"time"
)

// Reader returns the current Wi-Fi state.
type Reader interface {
	Read() (State, error)
}

// Prober produces one connectivity sample for the current association.
type Prober interface {
	Probe() Sample
}

// Switcher associates with a saved profile by SSID. Returning nil only means
// the operating system accepted the request; association is verified later.
type Switcher interface {
	Switch(ssid string) error
}

// Radio turns the Wi-Fi radio on.
type Radio interface {
	TurnOn() error
}

// Action is what one tick decided to do.
type Action int

const (
	ActionNone Action = iota
	ActionRadioOn
	ActionSwitch
	ActionFailback
	ActionSuspend
)

func (a Action) String() string {
	switch a {
	case ActionRadioOn:
		return "radio_on"
	case ActionSwitch:
		return "switch"
	case ActionFailback:
		return "failback"
	case ActionSuspend:
		return "suspend"
	default:
		return "none"
	}
}

// Trigger names why a switch was requested.
type Trigger string

const (
	TriggerNone         Trigger = ""
	TriggerHardDown     Trigger = "hard_down"
	TriggerIntermittent Trigger = "intermittent"
	TriggerSlow         Trigger = "sustained_slow"
	TriggerDisconnected Trigger = "disconnected"
	TriggerFailback     Trigger = "failback"
)

// Scored is one candidate with its score breakdown.
type Scored struct {
	SSID     string
	Score    float64
	Eligible bool
	Why      string
	Parts    map[string]float64
}

// Decision is the outcome of one tick.
type Decision struct {
	Action     Action
	Target     string
	Trigger    Trigger
	Reason     string
	Sample     Sample
	Candidates []Scored
}

// Event is emitted for logging and notifications.
type Event struct {
	Time    time.Time
	Kind    string
	SSID    string
	Target  string
	Health  Health
	Trigger Trigger
	Message string
}

type netStat struct {
	failStreak    int
	okStreak      int
	lastFail      time.Time
	lastOK        time.Time
	backoffUntil  time.Time
	latencyEMA    time.Duration
	hasLatency    bool
	samples       []Health
	degradedSince time.Time
	healthySince  time.Time
}

type pendingSwitch struct {
	target   string
	previous string
	kind     Action
	deadline time.Time
	attempts int
}

// Option customises a Controller.
type Option func(*Controller)

// WithClock replaces the time source; tests use a fake clock.
func WithClock(f func() time.Time) Option {
	return func(c *Controller) { c.now = f }
}

// WithEmitter installs an event sink.
func WithEmitter(f func(Event)) Option {
	return func(c *Controller) { c.emit = f }
}

// Controller implements the failover policy. It is not safe for concurrent
// use: one goroutine owns it.
type Controller struct {
	cfg      Config
	now      func() time.Time
	reader   Reader
	prober   Prober
	switcher Switcher
	radio    Radio
	emit     func(Event)

	stats      map[string]*netStat
	managed    map[string]NetworkPolicy
	hasManaged bool
	current    string
	lastSwitch time.Time
	pending    *pendingSwitch
	suspended  bool
}

// New builds a controller. radio may be nil, in which case a radio that is off
// is reported but never turned on.
func New(cfg Config, r Reader, p Prober, s Switcher, radio Radio, opts ...Option) *Controller {
	c := &Controller{
		cfg:      cfg,
		now:      time.Now,
		reader:   r,
		prober:   p,
		switcher: s,
		radio:    radio,
		stats:    map[string]*netStat{},
		managed:  map[string]NetworkPolicy{},
	}
	for _, o := range opts {
		o(c)
	}
	for _, n := range cfg.Networks {
		c.managed[normalize(n.SSID)] = n
	}
	c.hasManaged = len(cfg.Networks) > 0
	return c
}

// SetConfig replaces the tunables for future ticks. Per-network statistics
// and any pending verification are kept, so a live change cannot lose state.
func (c *Controller) SetConfig(cfg Config) {
	c.cfg = cfg
	c.managed = map[string]NetworkPolicy{}
	for _, n := range cfg.Networks {
		c.managed[normalize(n.SSID)] = n
	}
	c.hasManaged = len(cfg.Networks) > 0
}

// SetProber replaces the prober used by future ticks.
func (c *Controller) SetProber(p Prober) {
	if p != nil {
		c.prober = p
	}
}

func normalize(ssid string) string {
	return strings.ToLower(strings.TrimSpace(ssid))
}

func (c *Controller) event(now time.Time, kind, ssid, target string, h Health, tr Trigger, msg string) {
	if c.emit == nil {
		return
	}
	c.emit(Event{Time: now, Kind: kind, SSID: ssid, Target: target, Health: h, Trigger: tr, Message: msg})
}

func (c *Controller) stat(ssid string) *netStat {
	key := normalize(ssid)
	s := c.stats[key]
	if s == nil {
		s = &netStat{}
		c.stats[key] = s
	}
	return s
}

func (c *Controller) isManaged(ssid string) bool {
	_, ok := c.managed[normalize(ssid)]
	return ok
}

// Tick evaluates the current state once. With dryRun the controller never
// touches the Wi-Fi layer; it only reports what it would do.
func (c *Controller) Tick(dryRun bool) Decision {
	now := c.now()
	st, err := c.reader.Read()
	if err != nil {
		msg := "read wifi state: " + err.Error()
		c.event(now, "error", "", "", Unknown, TriggerNone, msg)
		return Decision{Reason: msg}
	}

	if dryRun && c.pending != nil {
		return Decision{Reason: "dry-run: automatic verification is pending for " + c.pending.target}
	}
	cur := st.Current
	if c.current != cur || !st.RadioOn {
		if previous := c.stats[normalize(c.current)]; previous != nil {
			previous.healthySince = time.Time{}
			// 必须连「从什么时候开始慢」一起清：否则回到一个曾经慢过的网络时，
			// 第一个 Degraded 样本就会拿残留的起点立刻触发持续高延迟切换。
			previous.degradedSince = time.Time{}
		}
	}
	c.current = cur

	if !st.RadioOn {
		d := Decision{Action: ActionRadioOn, Reason: "wi-fi radio is off"}
		if !dryRun {
			switch {
			case c.radio == nil:
				d.Reason = "wi-fi radio is off and no radio control is available"
			default:
				if err := c.radio.TurnOn(); err != nil {
					d.Reason = "wi-fi radio is off; turning it on failed: " + err.Error()
					c.event(now, "error", "", "", Unknown, TriggerNone, d.Reason)
				} else {
					c.event(now, "radio", "", "", Unknown, TriggerNone, "wi-fi radio turned on")
				}
			}
		}
		return d
	}

	if c.pending != nil {
		if d, handled := c.verifyPending(now, st, dryRun); handled {
			return d
		}
	}

	if cur == "" {
		c.suspended = false
		if !c.cfg.RecoverDisconnected {
			return Decision{Action: ActionSuspend, Reason: "not associated and disconnected recovery is disabled"}
		}
		if !c.lastSwitch.IsZero() && now.Sub(c.lastSwitch) < c.cfg.MinSwitchGap {
			return Decision{Trigger: TriggerDisconnected, Reason: "waiting for the minimum switch gap"}
		}
		return c.switchTo(now, st, "", TriggerDisconnected, "nothing is associated", dryRun)
	}

	if c.hasManaged && !c.isManaged(cur) {
		if !c.suspended {
			c.suspended = true
			c.event(now, "suspend", cur, "", Unknown, TriggerNone, "on unmanaged network; leaving the connection alone")
		}
		return Decision{Action: ActionSuspend, Reason: "on unmanaged network " + cur}
	}
	c.suspended = false

	sample := c.prober.Probe()
	if sample.Health == Unknown {
		c.stat(cur).healthySince = time.Time{}
		return Decision{Sample: sample, Reason: "probe verdict unknown; retrying"}
	}
	c.record(cur, sample, now)

	trigger := c.triggerFor(cur, sample, now)
	if trigger == TriggerNone {
		if d, ok := c.maybeFailback(now, st, cur, sample, dryRun); ok {
			return d
		}
		return Decision{
			Sample:     sample,
			Reason:     "network " + cur + " is " + sample.Health.String() + "; staying",
			Candidates: c.rank(st, cur, now),
		}
	}

	if !c.lastSwitch.IsZero() && now.Sub(c.lastSwitch) < c.cfg.MinSwitchGap {
		return Decision{
			Sample:  sample,
			Trigger: trigger,
			Reason:  "trigger " + string(trigger) + " but the minimum switch gap has not elapsed",
		}
	}
	if trigger != TriggerHardDown && trigger != TriggerDisconnected &&
		!c.lastSwitch.IsZero() && now.Sub(c.lastSwitch) < c.cfg.Cooldown {
		return Decision{
			Sample:  sample,
			Trigger: trigger,
			Reason:  "trigger " + string(trigger) + " but the cooldown has not elapsed",
		}
	}
	return c.switchTo(now, st, cur, trigger, "current network "+cur+" triggered "+string(trigger), dryRun)
}

// verifyPending checks the network we just switched to. It returns handled=true
// whenever the tick is fully consumed by verification.
func (c *Controller) verifyPending(now time.Time, st State, dryRun bool) (Decision, bool) {
	p := c.pending
	cur := st.Current

	// The user took over: stop verifying and leave everything alone.
	if cur != "" && cur != p.target && cur != p.previous {
		c.pending = nil
		c.suspended = c.hasManaged && !c.isManaged(cur)
		c.event(now, "suspend", cur, p.target, Unknown, TriggerNone, "manual switch detected; verification cancelled")
		return Decision{Action: ActionSuspend, Reason: "manual switch to " + cur + " during verification"}, true
	}

	if cur != p.target {
		if now.Before(p.deadline) {
			return Decision{Reason: "waiting for association with " + p.target}, true
		}
		c.penalize(p.target, now)
		c.event(now, "verify", p.previous, p.target, Failed, TriggerNone, "association with "+p.target+" timed out")
		return c.afterVerifyFailure(now, st, p, dryRun), true
	}

	sample := c.prober.Probe()
	if (sample.Health == Unknown || slices.Contains(sample.Reasons, ReasonNoAddress)) && c.now().Before(p.deadline) {
		return Decision{Sample: sample, Reason: "verifying " + p.target + "; probe verdict unknown"}, true
	}
	if sample.Health == Healthy || sample.Health == Degraded {
		c.pending = nil
		c.lastSwitch = now
		c.record(p.target, sample, now)
		c.event(now, "verified", p.target, "", sample.Health, TriggerNone, "internet verified on "+p.target)
		return Decision{Sample: sample, Reason: "verified " + p.target}, true
	}
	now = c.now()
	c.penalize(p.target, now)
	message := p.target + " is associated but has no internet"
	if sample.Health == Unknown || slices.Contains(sample.Reasons, ReasonNoAddress) {
		message = "internet verification timed out on " + p.target
	}
	c.event(now, "verify", p.previous, p.target, Failed, TriggerNone, message)
	return c.afterVerifyFailure(now, st, p, dryRun), true
}

func (c *Controller) afterVerifyFailure(now time.Time, st State, p *pendingSwitch, dryRun bool) Decision {
	c.pending = nil
	c.lastSwitch = now
	cur := st.Current

	if p.kind == ActionFailback && p.previous != "" {
		if err := c.switcher.Switch(p.previous); err != nil {
			c.event(now, "error", cur, p.previous, Failed, TriggerFailback, "revert to "+p.previous+" failed: "+err.Error())
			return Decision{
				Trigger: TriggerFailback,
				Reason:  "failback failed and the revert to " + p.previous + " failed: " + err.Error(),
			}
		}
		c.pending = &pendingSwitch{target: p.previous, previous: cur, kind: ActionSwitch, deadline: now.Add(c.cfg.VerifyTimeout), attempts: 1}
		c.event(now, "revert", p.target, p.previous, Failed, TriggerFailback, "failback to "+p.target+" failed; requested return to "+p.previous)
		return Decision{
			Action:  ActionSwitch,
			Target:  p.previous,
			Trigger: TriggerFailback,
			Reason:  "failback failed; verifying return to " + p.previous,
		}
	}

	cands := c.rank(st, cur, now)
	best, ok := firstEligible(cands)
	if !ok {
		c.event(now, "status", cur, "", Failed, TriggerNone, "verification failed and no candidate is left")
		return Decision{Reason: "verification failed and no candidate is left", Candidates: cands}
	}
	if dryRun {
		return Decision{
			Action:     ActionSwitch,
			Target:     best.SSID,
			Reason:     "dry-run: would try " + best.SSID + " next",
			Candidates: cands,
		}
	}
	if err := c.switcher.Switch(best.SSID); err != nil {
		c.penalize(best.SSID, now)
		c.event(now, "error", cur, best.SSID, Failed, TriggerNone, "switch to "+best.SSID+" failed: "+err.Error())
		return Decision{Reason: "switch to " + best.SSID + " failed: " + err.Error(), Candidates: cands}
	}
	c.pending = &pendingSwitch{
		target:   best.SSID,
		previous: cur,
		kind:     ActionSwitch,
		deadline: now.Add(c.cfg.VerifyTimeout),
		attempts: p.attempts + 1,
	}
	c.event(now, "switch", cur, best.SSID, Failed, TriggerNone, "trying next candidate "+best.SSID)
	return Decision{
		Action:     ActionSwitch,
		Target:     best.SSID,
		Reason:     "verification failed; trying the next candidate",
		Candidates: cands,
	}
}

func (c *Controller) switchTo(now time.Time, st State, cur string, trigger Trigger, why string, dryRun bool) Decision {
	cands := c.rank(st, cur, now)
	best, ok := firstEligible(cands)
	if !ok {
		c.event(now, "status", cur, "", Failed, trigger, "no eligible candidate ("+why+")")
		return Decision{Trigger: trigger, Reason: "no eligible candidate (" + why + ")", Candidates: cands}
	}
	if dryRun {
		return Decision{
			Action:     ActionSwitch,
			Target:     best.SSID,
			Trigger:    trigger,
			Reason:     "dry-run: would switch to " + best.SSID + " (" + why + ")",
			Candidates: cands,
		}
	}
	if err := c.switcher.Switch(best.SSID); err != nil {
		c.penalize(best.SSID, now)
		c.event(now, "error", cur, best.SSID, Failed, trigger, "switch to "+best.SSID+" failed: "+err.Error())
		return Decision{Trigger: trigger, Reason: "switch to " + best.SSID + " failed: " + err.Error(), Candidates: cands}
	}
	c.pending = &pendingSwitch{
		target:   best.SSID,
		previous: cur,
		kind:     ActionSwitch,
		deadline: now.Add(c.cfg.VerifyTimeout),
		attempts: 1,
	}
	c.lastSwitch = now
	c.event(now, "switch", cur, best.SSID, Failed, trigger, "switching to "+best.SSID+" ("+why+")")
	return Decision{Action: ActionSwitch, Target: best.SSID, Trigger: trigger, Reason: why, Candidates: cands}
}

func (c *Controller) maybeFailback(now time.Time, st State, cur string, sample Sample, dryRun bool) (Decision, bool) {
	if !c.cfg.Failback || !c.hasManaged || sample.Health != Healthy {
		return Decision{}, false
	}
	if since := c.stat(cur).healthySince; since.IsZero() || now.Sub(since) < c.cfg.FailbackStable {
		return Decision{}, false
	}
	if !st.Visible || (!c.lastSwitch.IsZero() && now.Sub(c.lastSwitch) < max(c.cfg.MinSwitchGap, c.cfg.Cooldown)) {
		return Decision{}, false
	}
	pref := c.preferred()
	if pref == "" || normalize(pref) == normalize(cur) {
		return Decision{}, false
	}
	eligible := false
	for _, candidate := range c.rank(st, cur, now) {
		if normalize(candidate.SSID) == normalize(pref) && candidate.Eligible {
			pref = candidate.SSID
			eligible = true
			break
		}
	}
	if !eligible {
		return Decision{}, false
	}
	d := Decision{
		Action:  ActionFailback,
		Target:  pref,
		Trigger: TriggerFailback,
		Reason:  "preferred network " + pref + " is available again",
	}
	if dryRun {
		d.Reason = "dry-run: would fail back to " + pref
		return d, true
	}
	if err := c.switcher.Switch(pref); err != nil {
		c.penalize(pref, now)
		c.event(now, "error", cur, pref, sample.Health, TriggerFailback, "failback switch failed: "+err.Error())
		return Decision{Trigger: TriggerFailback, Reason: "failback switch to " + pref + " failed: " + err.Error()}, true
	}
	c.pending = &pendingSwitch{
		target:   pref,
		previous: cur,
		kind:     ActionFailback,
		deadline: now.Add(c.cfg.VerifyTimeout),
		attempts: 1,
	}
	c.lastSwitch = now
	c.event(now, "failback", cur, pref, sample.Health, TriggerFailback, "failing back to preferred network "+pref)
	return d, true
}

// preferred returns the enabled managed network with the lowest priority value.
func (c *Controller) preferred() string {
	best := ""
	bestPrio := 0
	for _, n := range c.cfg.Networks {
		if !n.Enabled {
			continue
		}
		if best == "" || n.Priority < bestPrio {
			best, bestPrio = n.SSID, n.Priority
		}
	}
	return best
}

// Rank exposes the candidate ranking for a state snapshot, for the CLI.
func (c *Controller) Rank(st State, now time.Time) []Scored {
	return c.rank(st, st.Current, now)
}

// rank scores every visible network. Eligible candidates come first, ordered by
// score; ineligible ones follow with the reason.
func (c *Controller) rank(st State, cur string, now time.Time) []Scored {
	out := make([]Scored, 0, len(st.Networks))
	for _, n := range st.Networks {
		s := Scored{SSID: n.SSID, Eligible: true, Parts: map[string]float64{}}
		switch {
		case normalize(n.SSID) == normalize(cur):
			s.Eligible, s.Why = false, "current network"
		case !n.Saved:
			s.Eligible, s.Why = false, "no saved profile"
		case c.hasManaged && !c.isManaged(n.SSID):
			s.Eligible, s.Why = false, "not in the managed list"
		case c.hasManaged && !c.managed[normalize(n.SSID)].Enabled:
			s.Eligible, s.Why = false, "disabled in the configuration"
		case c.cfg.ExcludeHotspot && n.Hotspot:
			s.Eligible, s.Why = false, "hotspot excluded"
		case c.cfg.ExcludeMetered && n.Metered:
			s.Eligible, s.Why = false, "metered network excluded"
		}
		if s.Eligible {
			if stat := c.stats[normalize(n.SSID)]; stat != nil && now.Before(stat.backoffUntil) {
				s.Eligible = false
				s.Why = "backing off until " + stat.backoffUntil.Format(time.RFC3339)
			}
		}
		s.Parts = c.scoreParts(n)
		for _, v := range s.Parts {
			s.Score += v
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Eligible != out[j].Eligible {
			return out[i].Eligible
		}
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].SSID < out[j].SSID
	})
	return out
}

func (c *Controller) scoreParts(n Network) map[string]float64 {
	parts := map[string]float64{}

	priority := 0.5
	if c.hasManaged {
		p := c.managed[normalize(n.SSID)].Priority
		if p < 0 {
			p = 0
		}
		priority = 1 / (1 + float64(p))
	}
	parts["priority"] = 40 * priority

	success, latency := 0.5, 0.5
	penalty := 0.0
	if st := c.stats[normalize(n.SSID)]; st != nil {
		if len(st.samples) > 0 {
			good := 0
			for _, h := range st.samples {
				if h == Healthy || h == Degraded {
					good++
				}
			}
			success = float64(good) / float64(len(st.samples))
		}
		if st.hasLatency && c.cfg.SlowLatency > 0 {
			r := float64(st.latencyEMA) / float64(c.cfg.SlowLatency)
			if r > 1 {
				r = 1
			}
			latency = 1 - r
		}
		if st.failStreak > 0 {
			penalty = 12 * float64(st.failStreak)
			if penalty > 60 {
				penalty = 60
			}
		}
	}
	parts["success"] = 25 * success
	parts["latency"] = 15 * latency
	parts["signal"] = 10 * clamp01(float64(n.Signal)/100)
	parts["band"] = 10 * bandScore(n.Band)
	parts["penalty"] = -penalty
	return parts
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func bandScore(b Band) float64 {
	switch b {
	case Band6:
		return 1
	case Band5:
		return 0.8
	case Band24:
		return 0.4
	default:
		return 0.6
	}
}

func firstEligible(cands []Scored) (Scored, bool) {
	for _, s := range cands {
		if s.Eligible {
			return s, true
		}
	}
	return Scored{}, false
}

// record folds one sample into the per-network statistics.
func (c *Controller) record(ssid string, s Sample, now time.Time) {
	st := c.stat(ssid)
	st.samples = append(st.samples, s.Health)
	if w := c.cfg.IntermittentWindow; w > 0 && len(st.samples) > w {
		st.samples = st.samples[len(st.samples)-w:]
	}
	if s.Latency > 0 {
		if st.hasLatency {
			st.latencyEMA = time.Duration(float64(st.latencyEMA)*0.7 + float64(s.Latency)*0.3)
		} else {
			st.latencyEMA = s.Latency
			st.hasLatency = true
		}
	}
	switch s.Health {
	case Healthy:
		st.failStreak = 0
		st.okStreak++
		st.lastOK = now
		st.degradedSince = time.Time{}
		st.backoffUntil = time.Time{}
		if st.healthySince.IsZero() {
			st.healthySince = now
		}
	case Degraded:
		st.failStreak = 0
		st.okStreak = 0
		st.healthySince = time.Time{}
		if st.degradedSince.IsZero() {
			st.degradedSince = now
		}
	case Failed:
		st.failStreak++
		st.okStreak = 0
		st.lastFail = now
		st.healthySince = time.Time{}
		st.degradedSince = time.Time{}
	}
}

// penalize applies exponential backoff to a network that failed verification.
func (c *Controller) penalize(ssid string, now time.Time) {
	st := c.stat(ssid)
	st.failStreak++
	st.okStreak = 0
	st.lastFail = now
	d := c.cfg.BackoffBase
	if d <= 0 {
		d = 30 * time.Second
	}
	for i := 1; i < st.failStreak && (c.cfg.BackoffMax <= 0 || d < c.cfg.BackoffMax); i++ {
		d *= 2
	}
	if c.cfg.BackoffMax > 0 && d > c.cfg.BackoffMax {
		d = c.cfg.BackoffMax
	}
	st.backoffUntil = now.Add(d)
}

func (c *Controller) triggerFor(ssid string, s Sample, now time.Time) Trigger {
	st := c.stat(ssid)
	if st.failStreak >= c.cfg.HardFailThreshold {
		return TriggerHardDown
	}
	if c.cfg.IntermittentThreshold > 0 && len(st.samples) >= c.cfg.IntermittentThreshold {
		failed := 0
		for _, h := range st.samples {
			if h == Failed {
				failed++
			}
		}
		// 只有当前这次也不健康时才按间歇故障处理：网络刚恢复健康，
		// 不该因为窗口里还留着几次历史失败就被换走。
		if failed >= c.cfg.IntermittentThreshold && s.Health != Healthy {
			return TriggerIntermittent
		}
	}
	if s.Health == Degraded && !st.degradedSince.IsZero() && now.Sub(st.degradedSince) >= c.cfg.SlowWindow {
		return TriggerSlow
	}
	return TriggerNone
}

// NetStatus is a read-only view of one network's statistics.
type NetStatus struct {
	SSID         string
	FailStreak   int
	OKStreak     int
	BackoffUntil time.Time
	LatencyEMA   time.Duration
	Recent       []Health
	LastFail     time.Time
	LastOK       time.Time
}

// Status is a read-only view of the controller.
type Status struct {
	Current    string
	Pending    string
	Suspended  bool
	LastSwitch time.Time
	Networks   []NetStatus
}

// Status returns the current statistics.
func (c *Controller) Status() Status {
	out := Status{Current: c.current, Suspended: c.suspended, LastSwitch: c.lastSwitch}
	if c.pending != nil {
		out.Pending = c.pending.target
	}
	keys := make([]string, 0, len(c.stats))
	for k := range c.stats {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s := c.stats[k]
		recent := make([]Health, len(s.samples))
		copy(recent, s.samples)
		out.Networks = append(out.Networks, NetStatus{
			SSID:         k,
			FailStreak:   s.failStreak,
			OKStreak:     s.okStreak,
			BackoffUntil: s.backoffUntil,
			LatencyEMA:   s.latencyEMA,
			Recent:       recent,
			LastFail:     s.lastFail,
			LastOK:       s.lastOK,
		})
	}
	return out
}
