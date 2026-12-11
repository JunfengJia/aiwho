// Package aiwho says whether a connection comes from a known AI agent or
// crawler, by the operator's own published IP list.
//
// A Checker holds a table of sources (Sources), loads each operator's list,
// refreshes it once a day (Run), and checks an address, with or without a
// User-Agent, against what it holds (Classify, Lookup). It reports which
// source holds the address and that source's Kind; what a caller grants each
// kind is the caller's policy.
package aiwho

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Kind is what a source's traffic is.
type Kind int

const (
	// Crawler is an indexing or training crawler.
	Crawler Kind = iota + 1
	// Agent fetches for one user's request in real time.
	Agent
	// Outbound is a platform's shared egress: any of its customers can send
	// from it. It proves the platform, not a product; grant it no more than
	// the public gets.
	Outbound
)

func (k Kind) String() string {
	switch k {
	case Crawler:
		return "crawler"
	case Agent:
		return "agent"
	case Outbound:
		return "outbound"
	}
	return ""
}

// Source is one operator's published way to recognise its traffic.
type Source struct {
	// Name is a stable lower-case id used in results, logs and stats.
	Name string
	// Token is the product token the operator documents for its
	// User-Agent, matched as a case-sensitive substring. Empty for an
	// address-only source.
	Token string
	// URL is the operator's list in the standard shape
	// {"creationTime":..,"prefixes":[{"ipv4Prefix"|"ipv6Prefix":"<CIDR>"}]}.
	// Exactly one of URL and Prefixes is set.
	URL string
	// Prefixes are fixed ranges, for an operator that publishes prose.
	Prefixes []netip.Prefix
	Kind     Kind
	// Doc is the operator page that documents the list; not used by code.
	Doc string
}

// Options configures a Checker.
type Options struct {
	// Sources is required: pass Sources(), or a filtered copy of it. An empty
	// table is an error, so a filter that kept nothing never widens silently.
	// A filter should keep the Outbound rows: Classify uses them to refuse a
	// claim from a platform's shared egress.
	Sources []Source
	// Transport carries the fetches (a proxy, instrumentation); nil:
	// http.DefaultTransport. aiwho owns the rest of the client: a 20 s
	// deadline per fetch and redirects to https only.
	Transport http.RoundTripper
	UserAgent string       // "": aiwho/1 (+https://github.com/JunfengJia/aiwho)
	Logger    *slog.Logger // nil: slog.Default()
}

const defaultUserAgent = "aiwho/1 (+https://github.com/JunfengJia/aiwho)"

// Result is Classify's answer.
type Result struct {
	// Source holds the address: the claimed source, or an address-only
	// source. "" when none does.
	Source string
	// Kind is Source's kind; 0 when Source is "".
	Kind Kind
	// Claimed is the source the User-Agent names; "" when it names none.
	Claimed string
	// Unloaded is true when Claimed has no list yet, so the claim could not
	// be checked.
	Unloaded bool
}

// Verified reports whether the User-Agent's claim was proven by address.
func (r Result) Verified() bool { return r.Claimed != "" && r.Source == r.Claimed }

// Stat is one source's load state, for the caller's metrics endpoint.
type Stat struct {
	Name, URL string
	Kind      Kind
	// Prefixes is how many prefixes are held now (IPv4 and IPv6).
	Prefixes int
	// CreationTime is the list's creationTime as published; "" for static.
	CreationTime string
	// LoadedAt is the last successful load; zero if never.
	LoadedAt time.Time
	// AttemptedAt is the last fetch attempt; zero for static.
	AttemptedAt time.Time
	// LastError is the last attempt's error; "" after a success.
	LastError string
	// Loads and Failures count fetches since start.
	Loads, Failures int64
	// Skipped is how many malformed entries the last load skipped.
	Skipped int
	// FetchDuration is the last attempt's duration.
	FetchDuration time.Duration
}

// list is one loadable unit: a URL shared by one or more sources, or one
// source's static prefixes.
type list struct {
	url      string
	names    []string
	prefixes []netip.Prefix // replaced whole, never mutated
	creation string
	loadedAt time.Time
	tried    time.Time
	lastErr  string
	loads    int64
	failures int64
	skipped  int
	took     time.Duration
	// The last failure's cause logged (the innermost error, without the
	// addresses and ports that change on every attempt), so a failing list
	// logs on change, then hourly.
	loggedErr string
	loggedAt  time.Time
}

// Checker loads sources and answers lookups. It is safe for concurrent use.
type Checker struct {
	sources []Source
	client  *http.Client
	ua      string
	log     *slog.Logger

	mu      sync.RWMutex
	lists   []*list
	listOf  []int // source index -> lists index
	urlList []int // lists indexes that have a URL, in table order

	ready   chan struct{}
	running atomic.Bool

	refreshEvery time.Duration
	retryEvery   time.Duration
	logEvery     time.Duration
	fetchTimeout time.Duration
	maxBody      int64
}

// New checks the table and returns a Checker holding the static sources.
// URL sources stay empty, verifying nobody, until Run loads them.
func New(o Options) (*Checker, error) {
	srcs := o.Sources
	if len(srcs) == 0 {
		return nil, errors.New("aiwho: Options.Sources is empty")
	}
	if err := validate(srcs); err != nil {
		return nil, err
	}
	c := &Checker{
		sources:      make([]Source, len(srcs)),
		ua:           o.UserAgent,
		log:          o.Logger,
		listOf:       make([]int, len(srcs)),
		ready:        make(chan struct{}),
		refreshEvery: 24 * time.Hour,
		retryEvery:   30 * time.Second,
		logEvery:     time.Hour,
		fetchTimeout: 20 * time.Second,
		maxBody:      4 << 20,
	}
	c.client = &http.Client{Transport: o.Transport, CheckRedirect: httpsOnly}
	if c.ua == "" {
		c.ua = defaultUserAgent
	}
	if c.log == nil {
		c.log = slog.Default()
	}
	byURL := map[string]int{}
	now := time.Now()
	for i, s := range srcs {
		s.Prefixes = masked(s.Prefixes)
		c.sources[i] = s
		if s.URL == "" {
			c.listOf[i] = len(c.lists)
			c.lists = append(c.lists, &list{names: []string{s.Name}, prefixes: s.Prefixes, loadedAt: now})
			continue
		}
		at, ok := byURL[s.URL]
		if !ok {
			at = len(c.lists)
			byURL[s.URL] = at
			c.lists = append(c.lists, &list{url: s.URL})
			c.urlList = append(c.urlList, at)
		}
		c.lists[at].names = append(c.lists[at].names, s.Name)
		c.listOf[i] = at
	}
	return c, nil
}

func validate(srcs []Source) error {
	names := map[string]bool{}
	for i, s := range srcs {
		switch {
		case s.Name == "":
			return fmt.Errorf("aiwho: source %d has no name", i)
		case names[s.Name]:
			return fmt.Errorf("aiwho: source name %q repeats", s.Name)
		case s.Kind < Crawler || s.Kind > Outbound:
			return fmt.Errorf("aiwho: source %q has no valid kind", s.Name)
		case s.Kind == Outbound && s.Token != "":
			return fmt.Errorf("aiwho: outbound source %q has a token", s.Name)
		case (s.URL == "") == (len(s.Prefixes) == 0):
			return fmt.Errorf("aiwho: source %q needs exactly one of URL and Prefixes", s.Name)
		case s.URL != "" && !strings.HasPrefix(s.URL, "https://"):
			return fmt.Errorf("aiwho: source %q URL is not https", s.Name)
		}
		names[s.Name] = true
		for _, p := range s.Prefixes {
			if !p.IsValid() {
				return fmt.Errorf("aiwho: source %q has an invalid prefix", s.Name)
			}
		}
		for _, t := range srcs[:i] {
			if s.Token == "" || t.Token == "" {
				continue
			}
			if strings.Contains(s.Token, t.Token) || strings.Contains(t.Token, s.Token) {
				return fmt.Errorf("aiwho: tokens %q (%s) and %q (%s) overlap", t.Token, t.Name, s.Token, s.Name)
			}
		}
	}
	return nil
}

func httpsOnly(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return errors.New("aiwho: redirect to a non-https URL")
	}
	if len(via) >= 10 {
		return errors.New("aiwho: too many redirects")
	}
	return nil
}

func masked(ps []netip.Prefix) []netip.Prefix {
	if len(ps) == 0 {
		return nil
	}
	out := make([]netip.Prefix, len(ps))
	for i, p := range ps {
		out[i] = p.Masked()
	}
	return out
}

// Ready is closed when Run's first round has returned: every URL source has
// loaded or failed once. It never closes if Run is not called.
func (c *Checker) Ready() <-chan struct{} { return c.ready }

// Classify checks the User-Agent's claim against its source's list:
//
//  1. The first source whose Token is in userAgent (case-sensitive) is the
//     claim (Claimed).
//  2. If an Outbound source holds ip, it is the answer, with Claimed kept and
//     not Verified, even when the claimed list also holds ip: a platform's
//     shared egress proves the platform, not which product or customer sent
//     the request.
//  3. If the claimed source's list holds ip, that source is the answer
//     (Verified).
//  4. Otherwise, if an address-only source (no Token) holds ip, it is the
//     answer, with Claimed kept.
//
// A source with a Token is never the answer by address alone: a crawler's
// address without its token proves nothing about this request. Use Lookup for
// address-only questions.
func (c *Checker) Classify(ip netip.Addr, userAgent string) Result {
	if !ip.IsValid() {
		return Result{}
	}
	ip = ip.Unmap()
	c.mu.RLock()
	defer c.mu.RUnlock()
	var r Result
	claim := -1
	for i, s := range c.sources {
		if s.Token != "" && strings.Contains(userAgent, s.Token) {
			claim = i
			r.Claimed = s.Name
			r.Unloaded = len(c.lists[c.listOf[i]].prefixes) == 0
			break
		}
	}
	for i, s := range c.sources {
		if s.Kind == Outbound && contains(c.lists[c.listOf[i]].prefixes, ip) {
			r.Source, r.Kind = s.Name, s.Kind
			return r
		}
	}
	if claim >= 0 && contains(c.lists[c.listOf[claim]].prefixes, ip) {
		return Result{Source: r.Claimed, Kind: c.sources[claim].Kind, Claimed: r.Claimed}
	}
	for i, s := range c.sources {
		if s.Token == "" && contains(c.lists[c.listOf[i]].prefixes, ip) {
			r.Source, r.Kind = s.Name, s.Kind
			return r
		}
	}
	return r
}

// Lookup returns the name of every source, in table order, whose loaded list
// holds ip, ignoring tokens. An address can sit in more than one list.
func (c *Checker) Lookup(ip netip.Addr) []string {
	if !ip.IsValid() {
		return nil
	}
	ip = ip.Unmap()
	c.mu.RLock()
	defer c.mu.RUnlock()
	var names []string
	for i, s := range c.sources {
		if contains(c.lists[c.listOf[i]].prefixes, ip) {
			names = append(names, s.Name)
		}
	}
	return names
}

func contains(ps []netip.Prefix, ip netip.Addr) bool {
	for _, p := range ps {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Stats returns one row per source, in table order.
func (c *Checker) Stats() []Stat {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]Stat, len(c.sources))
	for i, s := range c.sources {
		l := c.lists[c.listOf[i]]
		out[i] = Stat{
			Name: s.Name, URL: s.URL, Kind: s.Kind,
			Prefixes: len(l.prefixes), CreationTime: l.creation,
			LoadedAt: l.loadedAt, AttemptedAt: l.tried, LastError: l.lastErr,
			Loads: l.loads, Failures: l.failures, Skipped: l.skipped, FetchDuration: l.took,
		}
	}
	return out
}
