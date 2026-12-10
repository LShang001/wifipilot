package probe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"wifipilot/internal/policy"
)

// Endpoint is one connectivity check. Status is the HTTP status that must come
// back (0 accepts any 2xx); Body is a fragment that must appear in the response
// body. Both guards exist because a captive portal answers HTTP with a login
// page, which must never be mistaken for working internet.
type Endpoint struct {
	URL    string `json:"url"`
	Status int    `json:"status"`
	Body   string `json:"body,omitempty"`
}

// Options configures a Prober.
type Options struct {
	Endpoints   []Endpoint
	Timeout     time.Duration
	SlowLatency time.Duration
	// FastEndpoints is how many endpoints are tried first. When any of them
	// answers as expected the remaining endpoints are skipped, which keeps a
	// healthy link cheap. 0 means the default (2); a negative value disables
	// the fast path and probes every endpoint, as older versions did.
	FastEndpoints int
	// SourceIP returns the local address to bind to, so that a VPN or TUN
	// adapter cannot answer on behalf of the Wi-Fi link. It may return "".
	SourceIP func() string
}

// DefaultEndpoints returns endpoints that are reachable from mainland China and
// that a captive portal cannot fake: the 204 endpoints must answer with exactly
// 204 and the 200 endpoints must return a known body.
func DefaultEndpoints() []Endpoint {
	return []Endpoint{
		{URL: "http://connect.rom.miui.com/generate_204", Status: 204},
		{URL: "http://wifi.vivo.com.cn/generate_204", Status: 204},
		{URL: "http://connectivitycheck.platform.hicloud.com/generate_204", Status: 204},
		{URL: "http://www.msftconnecttest.com/connecttest.txt", Status: 200, Body: "Microsoft Connect Test"},
		{URL: "http://captive.apple.com/hotspot-detect.html", Status: 200, Body: "Success"},
		{URL: "https://cp.cloudflare.com/generate_204", Status: 204},
	}
}

// Prober checks internet reachability.
type Prober struct {
	opts   Options
	client *http.Client
}

// New builds a Prober, filling in defaults for zero values.
func New(opts Options) *Prober {
	if opts.Timeout <= 0 {
		opts.Timeout = 5 * time.Second
	}
	if opts.SlowLatency <= 0 {
		opts.SlowLatency = 2500 * time.Millisecond
	}
	if opts.FastEndpoints == 0 {
		opts.FastEndpoints = 2
	}
	if len(opts.Endpoints) == 0 {
		opts.Endpoints = DefaultEndpoints()
	}
	p := &Prober{opts: opts}
	p.client = &http.Client{
		Transport:     p.transport(),
		Timeout:       opts.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return p
}

func (p *Prober) transport() *http.Transport {
	base := &net.Dialer{Timeout: p.opts.Timeout}
	return &http.Transport{
		// No proxy: a proxy can make an offline link look online.
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if p.opts.SourceIP != nil {
				if ip := net.ParseIP(p.opts.SourceIP()); ip != nil {
					d := *base
					d.LocalAddr = &net.TCPAddr{IP: ip}
					return d.DialContext(ctx, network, addr)
				}
				return nil, errNoSourceAddress
			}
			return base.DialContext(ctx, network, addr)
		},
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   p.opts.Timeout,
		ResponseHeaderTimeout: p.opts.Timeout,
	}
}

var errNoSourceAddress = errors.New("no usable wireless source address")

type result struct {
	ok      bool
	latency time.Duration
	reason  policy.Reason
	portal  bool
}

// Probe queries the endpoints in two phases. The first FastEndpoints are
// probed in parallel. If one meets the health threshold, skip the remaining
// endpoints. A slow or failed first phase still needs the remaining endpoints.
func (p *Prober) Probe() policy.Sample {
	if p.opts.SourceIP != nil && net.ParseIP(p.opts.SourceIP()) == nil {
		return policy.Sample{Health: policy.Failed, Reasons: []policy.Reason{policy.ReasonNoAddress}}
	}
	eps := p.opts.Endpoints
	fast := p.opts.FastEndpoints
	if fast < 0 || fast >= len(eps) {
		return p.aggregate(p.probeAll(eps))
	}
	head := p.probeAll(eps[:fast])
	for _, r := range head {
		if r.ok && r.latency <= p.opts.SlowLatency {
			return p.aggregate(head)
		}
	}
	tail := p.probeAll(eps[fast:])
	merged := make([]result, 0, len(head)+len(tail))
	merged = append(merged, head...)
	merged = append(merged, tail...)
	return p.aggregate(merged)
}

// probeAll queries the given endpoints in parallel and returns one result per
// endpoint, in endpoint order.
func (p *Prober) probeAll(eps []Endpoint) []result {
	results := make([]result, len(eps))
	var wg sync.WaitGroup
	for i, ep := range eps {
		wg.Add(1)
		go func(i int, ep Endpoint) {
			defer wg.Done()
			results[i] = p.probeOne(ep)
		}(i, ep)
	}
	wg.Wait()
	return results
}

// aggregate folds the per-endpoint results into one sample: any success means
// the link is up and the fastest success sets the latency, while the failures
// only matter when nothing answered.
func (p *Prober) aggregate(results []result) policy.Sample {
	var best time.Duration
	ok := false
	reasons := map[policy.Reason]bool{}
	portal := false
	for _, r := range results {
		if r.ok {
			ok = true
			if best == 0 || r.latency < best {
				best = r.latency
			}
			continue
		}
		reasons[r.reason] = true
		if r.portal {
			portal = true
		}
	}
	if ok {
		if best > p.opts.SlowLatency {
			return policy.Sample{Health: policy.Degraded, Latency: best, Reasons: []policy.Reason{policy.ReasonSlow}}
		}
		return policy.Sample{Health: policy.Healthy, Latency: best, Reasons: []policy.Reason{policy.ReasonOK}}
	}
	if portal {
		reasons[policy.ReasonPortal] = true
	}
	list := make([]policy.Reason, 0, len(reasons))
	for r := range reasons {
		list = append(list, r)
	}
	sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
	return policy.Sample{Health: policy.Failed, Reasons: list}
}

func (p *Prober) probeOne(ep Endpoint) result {
	req, err := http.NewRequest(http.MethodGet, ep.URL, nil)
	if err != nil {
		return result{reason: policy.ReasonTransport}
	}
	req.Header.Set("User-Agent", "wifipilot-probe/1")
	start := time.Now()
	resp, err := p.client.Do(req)
	if err != nil {
		return result{reason: classify(err)}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	latency := time.Since(start)

	statusOK := resp.StatusCode >= 200 && resp.StatusCode < 300
	if ep.Status > 0 {
		statusOK = resp.StatusCode == ep.Status
	}
	bodyOK := ep.Body == "" || strings.Contains(string(body), ep.Body)
	if statusOK && bodyOK {
		return result{ok: true, latency: latency}
	}
	// Something answered, but not the endpoint we asked for: a captive portal
	// or a filtering middlebox is intercepting the connection.
	return result{reason: policy.ReasonPortal, portal: true}
}

func classify(err error) policy.Reason {
	if errors.Is(err, errNoSourceAddress) {
		return policy.ReasonNoAddress
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return policy.ReasonDNS
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return policy.ReasonTimeout
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return policy.ReasonTimeout
	}
	var unknownAuthority *x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthority) {
		return policy.ReasonTLS
	}
	var invalidCert *x509.CertificateInvalidError
	if errors.As(err, &invalidCert) {
		return policy.ReasonTLS
	}
	var recordHeader tls.RecordHeaderError
	if errors.As(err, &recordHeader) {
		return policy.ReasonTLS
	}
	msg := err.Error()
	if strings.Contains(msg, "x509:") || strings.Contains(msg, "tls:") {
		return policy.ReasonTLS
	}
	return policy.ReasonTransport
}
