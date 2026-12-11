package aiwho

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Run loads every URL source at once, closes Ready, then refreshes until ctx
// ends: every list once a day, and a list that has never loaded every 30
// seconds until it does. A failed load keeps the last good list; a list that
// never loaded verifies nobody. Call Run once, usually as go c.Run(ctx); it
// returns ctx.Err() when ctx ends, or an error at once on a second call.
func (c *Checker) Run(ctx context.Context) error {
	if !c.running.CompareAndSwap(false, true) {
		return errors.New("aiwho: Run called twice")
	}
	c.round(ctx, c.urlList)
	close(c.ready)
	lastFull := time.Now()
	for {
		missing := c.unloaded()
		wait, full := nextRound(time.Now(), lastFull, len(missing) > 0, c.refreshEvery, c.retryEvery)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		if full {
			c.round(ctx, c.urlList)
			lastFull = time.Now()
		} else {
			c.round(ctx, missing)
		}
	}
}

// nextRound is the loop's next step: the full refresh when it is due, else a
// retry of the never-loaded lists while any is missing. A list that keeps
// failing never delays the daily refresh of the others.
func nextRound(now, lastFull time.Time, missing bool, refresh, retry time.Duration) (time.Duration, bool) {
	untilFull := lastFull.Add(refresh).Sub(now)
	if untilFull <= 0 {
		return 0, true
	}
	if missing && untilFull > retry {
		return retry, false
	}
	return untilFull, true
}

// unloaded lists the URL lists with no prefixes yet.
func (c *Checker) unloaded() []int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var out []int
	for _, at := range c.urlList {
		if len(c.lists[at].prefixes) == 0 {
			out = append(out, at)
		}
	}
	return out
}

// round fetches the given lists in parallel and installs each result.
func (c *Checker) round(ctx context.Context, lists []int) {
	var wg sync.WaitGroup
	for _, at := range lists {
		c.mu.RLock()
		url := c.lists[at].url
		c.mu.RUnlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			start := time.Now()
			got, err := c.fetch(ctx, url)
			if ctx.Err() != nil {
				return // shutting down: not the source's failure
			}
			c.install(at, start, got, err)
		}()
	}
	wg.Wait()
}

// install records one fetch: new prefixes on success, the error on failure
// (keeping the last good prefixes), and logs it.
func (c *Checker) install(at int, start time.Time, got parsed, err error) {
	now := time.Now()
	c.mu.Lock()
	l := c.lists[at]
	l.tried, l.took = start, now.Sub(start)
	names := strings.Join(l.names, ",")
	if err == nil {
		held := len(l.prefixes)
		l.prefixes, l.creation, l.skipped = got.prefixes, got.creation, got.skipped
		l.loadedAt, l.lastErr, l.loggedErr = now, "", ""
		l.loads++
		c.mu.Unlock()
		c.log.Info("aiwho: list loaded", "sources", names, "prefixes", len(got.prefixes),
			"held", held, "skipped", got.skipped, "creationTime", got.creation)
		return
	}
	l.lastErr = err.Error()
	l.failures++
	cause := innermost(err).Error()
	logIt := cause != l.loggedErr || now.Sub(l.loggedAt) >= c.logEvery
	if logIt {
		l.loggedErr, l.loggedAt = cause, now
	}
	held := len(l.prefixes)
	c.mu.Unlock()
	if logIt {
		c.log.Warn("aiwho: list not loaded", "sources", names, "error", err, "held", held)
	}
}

// innermost is the end of err's wrap chain: "connection reset by peer"
// rather than a line that names this attempt's local port.
func innermost(err error) error {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return err
		}
		err = next
	}
}

type parsed struct {
	prefixes []netip.Prefix
	creation string
	skipped  int
}

func (c *Checker) fetch(ctx context.Context, url string) (parsed, error) {
	ctx, cancel := context.WithTimeout(ctx, c.fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return parsed{}, err
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return parsed{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return parsed{}, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	if err != nil {
		return parsed{}, err
	}
	if int64(len(body)) > c.maxBody {
		return parsed{}, fmt.Errorf("body over %d bytes", c.maxBody)
	}
	return parse(body)
}

// parse reads the standard shape. A malformed entry (a bad prefix, a value
// of the wrong JSON type, an element that is not an object, a prefix of the
// other address family than its field names) is skipped and
// counted; a file with no valid prefix is an error. An entry with a bare
// address (no /len) is read as that one address.
func parse(body []byte) (parsed, error) {
	var file struct {
		CreationTime json.RawMessage   `json:"creationTime"`
		Prefixes     []json.RawMessage `json:"prefixes"`
	}
	if err := json.Unmarshal(body, &file); err != nil {
		return parsed{}, err
	}
	var out parsed
	var s string
	if json.Unmarshal(file.CreationTime, &s) == nil {
		out.creation = s
	} else if len(file.CreationTime) > 0 {
		out.creation = string(file.CreationTime)
	}
	for _, raw := range file.Prefixes {
		var e struct {
			IPv4 string `json:"ipv4Prefix"`
			IPv6 string `json:"ipv6Prefix"`
		}
		if json.Unmarshal(raw, &e) != nil {
			out.skipped++
			continue
		}
		n := 0
		for _, f := range []struct {
			raw string
			v4  bool
		}{{e.IPv4, true}, {e.IPv6, false}} {
			if f.raw == "" {
				continue
			}
			n++
			p, ok := parsePrefix(strings.TrimSpace(f.raw))
			if !ok || p.Addr().Is4() != f.v4 {
				out.skipped++
				continue
			}
			out.prefixes = append(out.prefixes, p)
		}
		if n == 0 {
			out.skipped++
		}
	}
	if len(out.prefixes) == 0 {
		return parsed{}, fmt.Errorf("no valid prefix (%d entries, %d skipped)", len(file.Prefixes), out.skipped)
	}
	return out, nil
}

func parsePrefix(raw string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(raw); err == nil {
		return p.Masked(), true
	}
	if a, err := netip.ParseAddr(raw); err == nil && a.Zone() == "" {
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}
