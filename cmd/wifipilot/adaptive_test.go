package main

import (
	"testing"
	"time"

	"wifipilot/internal/policy"
)

func TestStepInterval(t *testing.T) {
	base := 10 * time.Second
	healthy := policy.Decision{Action: policy.ActionNone, Sample: policy.Sample{Health: policy.Healthy}}

	if d, s := stepInterval(base, false, 100, healthy); d != base || s != 0 {
		t.Errorf("with the option off: interval = %v, streak = %d; want %v and 0", d, s, base)
	}

	streak := 0
	for i := 1; i < adaptiveHealthyTicks; i++ {
		var d time.Duration
		d, streak = stepInterval(base, true, streak, healthy)
		if d != base {
			t.Fatalf("after %d healthy evaluations the interval widened to %v", i, d)
		}
	}
	if streak != adaptiveHealthyTicks-1 {
		t.Fatalf("streak = %d; want %d", streak, adaptiveHealthyTicks-1)
	}
	if d, s := stepInterval(base, true, streak, healthy); d != quietProbeInterval || s != adaptiveHealthyTicks {
		t.Errorf("after %d healthy evaluations: interval = %v, streak = %d; want %v and %d",
			adaptiveHealthyTicks, d, s, quietProbeInterval, adaptiveHealthyTicks)
	}

	// Anything that is not "healthy and staying" must reset both.
	for _, dec := range []policy.Decision{
		{Action: policy.ActionSwitch, Sample: policy.Sample{Health: policy.Failed}},
		{Action: policy.ActionNone, Sample: policy.Sample{Health: policy.Degraded}},
		{Action: policy.ActionNone, Sample: policy.Sample{Health: policy.Unknown}},
		{Action: policy.ActionSuspend},
		{Action: policy.ActionRadioOn},
	} {
		if d, s := stepInterval(base, true, 100, dec); d != base || s != 0 {
			t.Errorf("verdict %v/%v did not reset: interval = %v, streak = %d",
				dec.Action, dec.Sample.Health, d, s)
		}
	}
}
