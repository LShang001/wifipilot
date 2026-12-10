package probe

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"wifipilot/internal/policy"
)

func hasReason(s policy.Sample, want policy.Reason) bool {
	for _, r := range s.Reasons {
		if r == want {
			return true
		}
	}
	return false
}

func TestMatchingEndpointIsHealthy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	p := New(Options{Endpoints: []Endpoint{{URL: srv.URL, Status: 204}}, SlowLatency: time.Second})
	s := p.Probe()
	if s.Health != policy.Healthy {
		t.Fatalf("want healthy, got %v (%v)", s.Health, s.Reasons)
	}
	if !hasReason(s, policy.ReasonOK) || s.Latency <= 0 {
		t.Fatalf("want ok reason and a latency, got %+v", s)
	}
}

func TestLoginPageIsNotInternet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, "<html>please sign in to continue</html>")
	}))
	defer srv.Close()
	p := New(Options{Endpoints: []Endpoint{{URL: srv.URL, Status: 200, Body: "Microsoft Connect Test"}}})
	s := p.Probe()
	if s.Health != policy.Failed {
		t.Fatalf("a portal page must not count as internet, got %v", s.Health)
	}
	if !hasReason(s, policy.ReasonPortal) {
		t.Fatalf("want captive_portal reason, got %v", s.Reasons)
	}
}

func TestRedirectIsPortal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://login.example/", http.StatusFound)
	}))
	defer srv.Close()
	p := New(Options{Endpoints: []Endpoint{{URL: srv.URL, Status: 204}}})
	s := p.Probe()
	if s.Health != policy.Failed || !hasReason(s, policy.ReasonPortal) {
		t.Fatalf("want portal failure, got %v %v", s.Health, s.Reasons)
	}
}

func TestSlowAnswerIsDegraded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(120 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	p := New(Options{Endpoints: []Endpoint{{URL: srv.URL, Status: 204}}, SlowLatency: 40 * time.Millisecond})
	s := p.Probe()
	if s.Health != policy.Degraded || !hasReason(s, policy.ReasonSlow) {
		t.Fatalf("want degraded/slow, got %v %v", s.Health, s.Reasons)
	}
}

func TestDeadEndpointFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()
	p := New(Options{Endpoints: []Endpoint{{URL: url, Status: 204}}, Timeout: time.Second})
	s := p.Probe()
	if s.Health != policy.Failed {
		t.Fatalf("want failed, got %v", s.Health)
	}
	if !hasReason(s, policy.ReasonTransport) && !hasReason(s, policy.ReasonTimeout) {
		t.Fatalf("want transport or timeout reason, got %v", s.Reasons)
	}
}

func TestOneWorkingEndpointIsEnough(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ok.Close()
	p := New(Options{Endpoints: []Endpoint{{URL: deadURL, Status: 204}, {URL: ok.URL, Status: 204}}, Timeout: time.Second})
	s := p.Probe()
	if s.Health != policy.Healthy {
		t.Fatalf("want healthy, got %v %v", s.Health, s.Reasons)
	}
}

func TestUnresolvableHostFails(t *testing.T) {
	p := New(Options{Endpoints: []Endpoint{{URL: "http://wifipilot-nonexistent.invalid/", Status: 204}}, Timeout: 2 * time.Second})
	s := p.Probe()
	if s.Health != policy.Failed {
		t.Fatalf("want failed, got %v", s.Health)
	}
	if !hasReason(s, policy.ReasonDNS) && !hasReason(s, policy.ReasonTransport) && !hasReason(s, policy.ReasonTimeout) {
		t.Fatalf("want a network-level reason, got %v", s.Reasons)
	}
}

func TestDefaultsAreFilledIn(t *testing.T) {
	p := New(Options{})
	if len(p.opts.Endpoints) == 0 || p.opts.Timeout <= 0 || p.opts.SlowLatency <= 0 {
		t.Fatalf("defaults not applied: %+v", p.opts)
	}
}

func TestFastEndpointsDefault(t *testing.T) {
	if got := New(Options{}).opts.FastEndpoints; got != 2 {
		t.Fatalf("want the default fast endpoint count 2, got %d", got)
	}
	if got := New(Options{FastEndpoints: -1}).opts.FastEndpoints; got != -1 {
		t.Fatalf("a negative fast endpoint count must stay negative, got %d", got)
	}
}

// newCountingServer starts a server that answers with the given status and
// body and counts the requests it received.
func newCountingServer(t *testing.T, status int, body string) (string, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(status)
		if body != "" {
			io.WriteString(w, body)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &hits
}

// deadURLs returns URLs that nothing listens on anymore.
func deadURLs(t *testing.T, n int) []string {
	t.Helper()
	srvs := make([]*httptest.Server, n)
	urls := make([]string, n)
	for i := range srvs {
		srvs[i] = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		urls[i] = srvs[i].URL
	}
	for _, s := range srvs {
		s.Close()
	}
	return urls
}

func TestFastPathSkipsRemainingEndpoints(t *testing.T) {
	firstURL, firstHits := newCountingServer(t, http.StatusNoContent, "")
	secondURL, secondHits := newCountingServer(t, http.StatusNoContent, "")
	thirdURL, thirdHits := newCountingServer(t, http.StatusNoContent, "")
	p := New(Options{
		Endpoints: []Endpoint{
			{URL: firstURL, Status: 204},
			{URL: secondURL, Status: 204},
			{URL: thirdURL, Status: 204},
		},
		FastEndpoints: 2,
		SlowLatency:   time.Second,
		Timeout:       time.Second,
	})
	s := p.Probe()
	if s.Health != policy.Healthy {
		t.Fatalf("want healthy, got %v (%v)", s.Health, s.Reasons)
	}
	if firstHits.Load() == 0 || secondHits.Load() == 0 {
		t.Fatalf("the fast endpoints must be probed, got %d and %d hits", firstHits.Load(), secondHits.Load())
	}
	if n := thirdHits.Load(); n != 0 {
		t.Fatalf("the remaining endpoints must be skipped, got %d hits", n)
	}
}

func TestFastPathProbesRemainingEndpointsWhenFastOnesFail(t *testing.T) {
	badURL, badHits := newCountingServer(t, http.StatusInternalServerError, "")
	goodURL, goodHits := newCountingServer(t, http.StatusNoContent, "")
	dead := deadURLs(t, 1)
	p := New(Options{
		Endpoints: []Endpoint{
			{URL: badURL, Status: 204},
			{URL: dead[0], Status: 204},
			{URL: goodURL, Status: 204},
		},
		FastEndpoints: 2,
		SlowLatency:   time.Second,
		Timeout:       time.Second,
	})
	s := p.Probe()
	if s.Health != policy.Healthy {
		t.Fatalf("want healthy, got %v (%v)", s.Health, s.Reasons)
	}
	if badHits.Load() == 0 {
		t.Fatal("the first endpoint must be probed")
	}
	if n := goodHits.Load(); n == 0 {
		t.Fatal("the remaining endpoints must be probed after the fast ones failed")
	}
}

func TestAllEndpointsFail(t *testing.T) {
	badURL, _ := newCountingServer(t, http.StatusInternalServerError, "")
	dead := deadURLs(t, 1)
	p := New(Options{
		Endpoints: []Endpoint{
			{URL: badURL, Status: 204},
			{URL: dead[0], Status: 204},
		},
		FastEndpoints: 2,
		Timeout:       time.Second,
	})
	s := p.Probe()
	if s.Health != policy.Failed {
		t.Fatalf("want failed, got %v", s.Health)
	}
	if len(s.Reasons) == 0 {
		t.Fatal("a failed probe must report a reason")
	}
}

func TestPortalPageFailsAfterFastPath(t *testing.T) {
	portalURL, portalHits := newCountingServer(t, http.StatusOK, "<html>please sign in to continue</html>")
	dead := deadURLs(t, 2)
	p := New(Options{
		Endpoints: []Endpoint{
			{URL: dead[0], Status: 204},
			{URL: dead[1], Status: 204},
			{URL: portalURL, Status: 200, Body: "Microsoft Connect Test"},
		},
		FastEndpoints: 2,
		Timeout:       time.Second,
	})
	s := p.Probe()
	if s.Health != policy.Failed {
		t.Fatalf("a portal page must not count as internet, got %v", s.Health)
	}
	if !hasReason(s, policy.ReasonPortal) {
		t.Fatalf("want captive_portal reason, got %v", s.Reasons)
	}
	if portalHits.Load() == 0 {
		t.Fatal("the portal endpoint must be probed")
	}
}

func TestSlowAnswerAfterFastPathIsDegraded(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(120 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	dead := deadURLs(t, 2)
	p := New(Options{
		Endpoints: []Endpoint{
			{URL: dead[0], Status: 204},
			{URL: dead[1], Status: 204},
			{URL: srv.URL, Status: 204},
		},
		FastEndpoints: 2,
		SlowLatency:   40 * time.Millisecond,
		Timeout:       time.Second,
	})
	s := p.Probe()
	if s.Health != policy.Degraded || !hasReason(s, policy.ReasonSlow) {
		t.Fatalf("want degraded/slow, got %v %v", s.Health, s.Reasons)
	}
	if hits.Load() == 0 {
		t.Fatal("the slow endpoint must be probed")
	}
}

func TestNegativeFastEndpointsProbesEveryEndpoint(t *testing.T) {
	badURL, badHits := newCountingServer(t, http.StatusInternalServerError, "")
	goodURL, goodHits := newCountingServer(t, http.StatusNoContent, "")
	dead := deadURLs(t, 1)
	p := New(Options{
		Endpoints: []Endpoint{
			{URL: badURL, Status: 204},
			{URL: dead[0], Status: 204},
			{URL: goodURL, Status: 204},
		},
		FastEndpoints: -1,
		SlowLatency:   time.Second,
		Timeout:       time.Second,
	})
	s := p.Probe()
	if s.Health != policy.Healthy {
		t.Fatalf("want healthy, got %v (%v)", s.Health, s.Reasons)
	}
	if badHits.Load() == 0 {
		t.Fatal("every endpoint must be probed when the fast path is disabled")
	}
	if goodHits.Load() == 0 {
		t.Fatal("every endpoint must be probed when the fast path is disabled")
	}
}

func TestProbeRequiresAddressWhenSourceIsConfigured(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	p := New(Options{
		Endpoints: []Endpoint{{URL: server.URL, Status: http.StatusNoContent}},
		SourceIP:  func() string { return "" },
	})
	sample := p.Probe()
	if sample.Health != policy.Failed || len(sample.Reasons) != 1 || sample.Reasons[0] != policy.ReasonNoAddress || requests.Load() != 0 {
		t.Fatalf("expected no-address result and no traffic, got %+v and %d requests", sample, requests.Load())
	}
}

func TestSlowFastPathChecksRemainingEndpoints(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fast" {
			time.Sleep(150 * time.Millisecond)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	p := New(Options{
		Endpoints:   []Endpoint{{URL: server.URL + "/slow1", Status: 204}, {URL: server.URL + "/slow2", Status: 204}, {URL: server.URL + "/fast", Status: 204}},
		SlowLatency: 100 * time.Millisecond,
	})
	if sample := p.Probe(); sample.Health != policy.Healthy {
		t.Fatalf("the healthy fallback endpoint should prevent a false slowdown: %+v", sample)
	}
}

func TestFastPathVerdictMatchesFullSweep(t *testing.T) {
	goodURL, _ := newCountingServer(t, http.StatusNoContent, "")
	badURL, _ := newCountingServer(t, http.StatusInternalServerError, "")
	dead := deadURLs(t, 1)
	eps := []Endpoint{
		{URL: dead[0], Status: 204},
		{URL: badURL, Status: 204},
		{URL: goodURL, Status: 204},
	}
	fast := New(Options{Endpoints: eps, FastEndpoints: 2, SlowLatency: time.Second, Timeout: time.Second}).Probe()
	full := New(Options{Endpoints: eps, FastEndpoints: -1, SlowLatency: time.Second, Timeout: time.Second}).Probe()
	if fast.Health != full.Health {
		t.Fatalf("the fast path changed the verdict: %v vs %v", fast.Health, full.Health)
	}
	if len(fast.Reasons) != len(full.Reasons) {
		t.Fatalf("the fast path changed the reasons: %v vs %v", fast.Reasons, full.Reasons)
	}
	for i := range fast.Reasons {
		if fast.Reasons[i] != full.Reasons[i] {
			t.Fatalf("the fast path changed the reasons: %v vs %v", fast.Reasons, full.Reasons)
		}
	}
}
