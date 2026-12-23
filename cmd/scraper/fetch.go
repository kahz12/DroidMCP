// HTTP fetch pipeline used by every scraper tool. Wraps the SSRF-safe
// transport in an http.Client, applies per-request limits (timeout, max body,
// custom headers / user agent), and optionally retries until a wait_selector
// matches. The LRU cache fronts the whole thing so repeated calls in the same
// session do not re-hit the network, and concurrent identical fetches share
// one request.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
)

const (
	defaultUserAgent      = "DroidMCP-Scraper/1.0 (+https://github.com/kahz12/droidmcp)"
	defaultRequestTimeout = 20 * time.Second
	maxWaitAttempts       = 10
	defaultWaitInterval   = 1 * time.Second
	maxWaitInterval       = 30 * time.Second
)

// maxBodyBytes caps a response body (10 MiB). It is a var only so tests can
// shrink it.
var maxBodyBytes int64 = 10 * 1024 * 1024

// fetchOptions is the per-call surface every handler can populate from MCP
// arguments. Anything here that is left zero falls back to a sane default.
type fetchOptions struct {
	URL       string
	UserAgent string
	Headers   map[string]string
	Timeout   time.Duration
	NoCache   bool

	// WaitSelector, if set, makes fetch request the page up to WaitAttempts
	// times, WaitInterval apart, until the body matches the CSS selector. It
	// covers servers that answer the first GET with an empty shell while they
	// prepare the data. No JavaScript runs, so content a page builds in the
	// browser never appears however long it waits.
	WaitSelector string
	WaitAttempts int
	WaitInterval time.Duration
}

// normalize fills in the defaults and clamps the retry options, which bounds how
// long one call can go on requesting the same page.
func (o *fetchOptions) normalize() {
	if o.UserAgent == "" {
		o.UserAgent = defaultUserAgent
	}
	if o.Timeout <= 0 {
		o.Timeout = defaultRequestTimeout
	}
	if o.WaitSelector != "" {
		if o.WaitAttempts <= 0 {
			o.WaitAttempts = 3
		}
		if o.WaitAttempts > maxWaitAttempts {
			o.WaitAttempts = maxWaitAttempts
		}
		if o.WaitInterval <= 0 {
			o.WaitInterval = defaultWaitInterval
		}
		if o.WaitInterval > maxWaitInterval {
			o.WaitInterval = maxWaitInterval
		}
	}
}

// safeClient is the http.Client every fetch goes through. It uses the SSRF-safe
// transport and re-validates every redirect target. There is a single one so
// fetches to the same host can reuse its idle connections.
var safeClient = &http.Client{
	Transport:     newSafeTransport(),
	CheckRedirect: safeCheckRedirect,
}

// fetchCache is the in-process LRU. It is a package var so tests can swap it
// for a fresh cache instead of bleeding state between cases.
var fetchCache = newLRUCache(cacheDefaultMax, cacheDefaultTTL)

// fetch validates the URL against the SSRF policy, answers from the cache when
// it can, and otherwise fetches the page: shared with identical calls in
// progress for a plain fetch (fetchShared), or retried until WaitSelector
// matches (fetchNetwork). Every caller gets its own copy of the response,
// never the cached entry itself.
func fetch(ctx context.Context, opts fetchOptions) (*cachedResponse, error) {
	opts.normalize()
	if err := validateURL(opts.URL); err != nil {
		return nil, err
	}

	key := cacheKey(opts)
	// stale is a cached page that does not satisfy WaitSelector. It is not served
	// (the page may have finished loading since), but it is what a failing
	// network falls back to, as a plain fetch of the same URL would.
	var stale *cachedResponse
	if !opts.NoCache {
		if hit, ok := fetchCache.Get(key); ok {
			if opts.WaitSelector == "" || selectorMatches(hit.Body, opts.WaitSelector) {
				// Defensive copy so callers cannot mutate the cached entry.
				out := hit.clone()
				out.FromCache = true
				return out, nil
			}
			stale = hit
		}
	}

	if !opts.NoCache && opts.WaitSelector == "" {
		return fetchShared(ctx, key, opts)
	}
	return fetchNetwork(ctx, key, opts, stale)
}

// fetchNetwork requests the page, retrying until WaitSelector matches when it
// is set, and caches the response unless NoCache. stale is a cached response
// to fall back on when every attempt fails.
func fetchNetwork(ctx context.Context, key string, opts fetchOptions, stale *cachedResponse) (*cachedResponse, error) {
	attempts := 1
	if opts.WaitSelector != "" {
		attempts = opts.WaitAttempts
	}

	var last *cachedResponse
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			if !sleepWithCtx(ctx, opts.WaitInterval) {
				return nil, ctx.Err()
			}
		}
		resp, err := doRequest(ctx, opts)
		if err != nil {
			lastErr = err
			continue
		}
		last = resp
		lastErr = nil
		if opts.WaitSelector == "" || selectorMatches(resp.Body, opts.WaitSelector) {
			break
		}
	}
	if last == nil {
		if stale != nil {
			out := stale.clone()
			out.FromCache = true
			return out, nil
		}
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, errors.New("fetch produced no response")
	}
	if !opts.NoCache {
		fetchCache.Set(key, last.clone())
	}
	return last, nil
}

// inflight coalesces concurrent cache misses for the same page: the first
// caller fetches it and the others wait for that response instead of sending
// the same request again. An agent that fans out over one URL, or retries
// while the first call is still loading, then costs one request.
var inflight = struct {
	mu    sync.Mutex
	calls map[string]*flight
}{calls: map[string]*flight{}}

// flight is one fetch in progress. res and err are written before done is
// closed, so whoever waits on done can read them without the lock.
type flight struct {
	done chan struct{}
	res  *cachedResponse
	err  error
}

// fetchShared is fetchNetwork for a plain cacheable fetch, joined to an
// identical one already in progress when there is one. Each caller gets its
// own copy of the response. A follower waits at most its own timeout, and when
// the request it waited on ended only because that caller's context did, it
// fetches for itself.
func fetchShared(ctx context.Context, key string, opts fetchOptions) (*cachedResponse, error) {
	inflight.mu.Lock()
	if f, ok := inflight.calls[key]; ok {
		inflight.mu.Unlock()
		timer := time.NewTimer(opts.Timeout)
		defer timer.Stop()
		select {
		case <-f.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return nil, fmt.Errorf("fetch %s: %w", opts.URL, context.DeadlineExceeded)
		}
		if errors.Is(f.err, context.Canceled) || errors.Is(f.err, context.DeadlineExceeded) {
			return fetchNetwork(ctx, key, opts, nil)
		}
		if f.err != nil {
			return nil, f.err
		}
		return f.res.clone(), nil
	}
	f := &flight{done: make(chan struct{})}
	inflight.calls[key] = f
	inflight.mu.Unlock()

	f.res, f.err = fetchNetwork(ctx, key, opts, nil)
	inflight.mu.Lock()
	delete(inflight.calls, key)
	inflight.mu.Unlock()
	close(f.done)
	if f.err != nil {
		return nil, f.err
	}
	return f.res.clone(), nil
}

// doRequest sends one GET and reads the whole body. One over maxBodyBytes is an
// error rather than a cut page, which the tools would take for the full one.
func doRequest(ctx context.Context, opts fetchOptions) (*cachedResponse, error) {
	reqCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, opts.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", opts.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	for k, v := range opts.Headers {
		req.Header.Set(k, v)
	}

	resp, err := safeClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBodyBytes {
		return nil, fmt.Errorf("response exceeded max body size of %d bytes", maxBodyBytes)
	}

	return &cachedResponse{
		URL:       resp.Request.URL.String(),
		Status:    resp.StatusCode,
		Header:    resp.Header,
		Body:      toUTF8(body, resp.Header.Get("Content-Type")),
		FetchedAt: time.Now(),
	}, nil
}

// selectorMatches reports whether the supplied CSS selector resolves to at
// least one element in body. Errors (malformed HTML / bad selector) count as
// "no match" so the caller will keep waiting up to WaitAttempts.
func selectorMatches(body []byte, selector string) bool {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return false
	}
	return doc.Find(selector).Length() > 0
}

// cacheKey builds a stable hash for the opts that affect the response. URL +
// sorted headers + user agent are enough (every fetch is a GET); the cache TTL
// handles volatility.
func cacheKey(opts fetchOptions) string {
	h := sha256.New()
	h.Write([]byte(opts.URL))
	h.Write([]byte("\x00"))
	h.Write([]byte(opts.UserAgent))
	h.Write([]byte("\x00"))
	keys := make([]string, 0, len(opts.Headers))
	for k := range opts.Headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h.Write([]byte(strings.ToLower(k)))
		h.Write([]byte("="))
		h.Write([]byte(opts.Headers[k]))
		h.Write([]byte("\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func sleepWithCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
