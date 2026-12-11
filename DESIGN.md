# aiwho design

aiwho answers one question: is this connection from a known AI agent or crawler, by the operator's own
published IP list? It is a Go library. It holds a table of sources, loads each operator's list, refreshes
it once a day, and checks an address (and a User-Agent, when there is one) against what it holds.

Two kinds of caller shaped it:

1. A web gateway. It has the client IP and the User-Agent. A crawler or user agent proven by its
   operator's list gets its own access tier.
2. A TLS relay. It sees only the client IP (no HTTP, no User-Agent). It logs connections that come from
   outside the AI connectors' published addresses. So every answer must also work from the IP alone.

## 1. Source table

One Go literal table, `sources.go`, compiled in. A source is:

| field | meaning |
|---|---|
| `Name` | stable id, lower-case, used in logs and stats (`chatgpt-user`) |
| `Token` | the product token the operator documents for its User-Agent (`ChatGPT-User`); empty for an address-only source |
| `URL` | the operator's published list, standard shape (below); empty for a static source |
| `Prefixes` | fixed prefixes for an operator that publishes prose, not a file; empty for a URL source |
| `Kind` | `Crawler`, `Agent` or `Outbound` |
| `Doc` | the operator page that documents the list (a comment for the reader; not used by code) |

Exactly one of `URL` and `Prefixes` is set. Several sources may share one URL (Anthropic's three crawlers
are one file); the file is fetched once and installed for each.

Kinds:

- `Crawler`: an indexing or training crawler (Googlebot, GPTBot, ClaudeBot).
- `Agent`: fetches for one user's request in real time (ChatGPT-User, Claude-User, a ChatGPT connector).
- `Outbound`: a platform's shared egress. Any of its customers can send from it (Anthropic's API
  outbound ranges). It proves the platform, not a product; callers should not grant it more than the
  public would get.

aiwho reports the kind. The caller maps kinds to its own tiers or policy; aiwho has no tiers.

Standard shape, the only file format in v1:

```json
{"creationTime": "...", "prefixes": [{"ipv4Prefix": "1.2.3.0/24"}, {"ipv6Prefix": "2001:db8::/32"}]}
```

A source with a second shape would add a `Shape` field and a parser then; v1 has one shape, so no field.

`New` checks the table and returns an error when: the table is empty, a name is empty or repeats, a
kind is not one of the three, an `Outbound` source has a token (it would answer a verified claim of
a shared range), a source has both or neither of `URL` and `Prefixes`, a URL is not
https, a static prefix is invalid, two sources share a token, or one token contains another (token
matching is a case-sensitive substring match, so `Foo` inside `Foo-User` would make the table order
decide).

### Sources in v1

Checked 2026-12-11 against each operator's page (`sources.go` carries the page for each row): every
source the operator publishes in the standard shape, plus one static source:

| name | token | kind | list |
|---|---|---|---|
| googlebot | Googlebot | crawler | developers.google.com/static/crawling/ipranges/common-crawlers.json |
| google-agent | Google-Agent | agent | developers.google.com/static/crawling/ipranges/user-triggered-agents.json |
| bingbot | bingbot | crawler | www.bing.com/toolbox/bingbot.json |
| gptbot | GPTBot | crawler | openai.com/gptbot.json |
| oai-searchbot | OAI-SearchBot | crawler | openai.com/searchbot.json |
| chatgpt-user | ChatGPT-User | agent | openai.com/chatgpt-user.json |
| chatgpt-connectors | openai-mcp | agent | openai.com/chatgpt-connectors.json |
| perplexitybot | PerplexityBot | crawler | www.perplexity.ai/perplexitybot.json |
| perplexity-user | Perplexity-User | agent | www.perplexity.ai/perplexity-user.json |
| applebot | Applebot | crawler | search.developer.apple.com/applebot.json |
| claudebot | ClaudeBot | crawler | claude.com/crawling/bots.json |
| claude-searchbot | Claude-SearchBot | crawler | claude.com/crawling/bots.json |
| claude-user | Claude-User | agent | claude.com/crawling/bots.json |
| mistralai-user | MistralAI-User | agent | mistral.ai/mistralai-user-ips.json |
| mistralai-index | MistralAI-Index | crawler | mistral.ai/mistralai-index-ips.json |
| duckassistbot | DuckAssistBot | crawler | duckduckgo.com/duckassistbot.json |
| anthropic-outbound | (none) | outbound | static 160.79.104.0/21, 153.61.208.0/20 (platform.claude.com/docs/en/api/ip-addresses) |

The four new standard-shape lists (google-agent, both Mistral, DuckAssistBot) cost a table row each and
no code, so they ship.

Wait for v2 (each needs a parser of its own):

- Claude-Agent, `claude.com/.well-known/sail` (SAIL TOML draft). Needs a TOML parser, a new
  dependency. Its one listed address checked so far,
  153.61.208.16, is already inside the `anthropic-outbound` /20, so an IP-only caller sees it as
  outbound today.
- Amazonbot, Amzn-SearchBot, Amzn-User: JSON embedded in an HTML page, bare addresses, so the parser
  would scrape HTML, which breaks when the page changes. Amazonbot is the first v2 candidate.

Not added: lists of rentable cloud ranges any customer can use, lists of fetchers that are not AI
agents or crawlers, and lists the operator does not publish itself.

## 2. Loader

- Fetch: `GET` with a `User-Agent` the caller may set (default `aiwho/1 (+https://github.com/JunfengJia/aiwho)`),
  a 20 s deadline per request set by the loader through the request context, redirects only to https.
  The caller may pass only a `Transport` (a proxy, instrumentation), never a whole client, so no caller
  setting can drop the deadline or follow a redirect to plain http and install a list from it. status must be 200, a body over 4 MiB fails, decoded as
  the standard shape. A table URL must be https (`New` checks). Each distinct URL is fetched once a round, all URLs in parallel.
- Parse: a malformed entry (a bad prefix, a value of the wrong JSON type, an element that is not an
  object, an IPv6 prefix under `ipv4Prefix` or the reverse) is skipped and counted; the rest of the file still counts. An entry
  with a bare address (no `/len`) is read as that one address. Prefixes are masked. A file with
  no valid prefix is a failed load. `creationTime` is kept as the raw string (operators write it in
  several formats; it is only shown in stats).
- Install: a successful load replaces the source's prefixes in one step. A failed load keeps the last
  good list, with no age limit (an operator that stops serving its file keeps its last list; stats show
  the age and the error).
- Never loaded: a source with no successful load yet verifies nobody (fail closed). It is retried every
  30 s until it loads; failures log when the cause changes, then at most hourly. The cause is the
  innermost error (`connection reset by peer`, `status 503`), not the full text, which names a new
  local port on every attempt; `Stat.LastError` keeps the full text.
- Refresh: every 24 h after the previous full round, all URLs are fetched again. A source that fails the
  daily refresh keeps its last list and is tried again at the next daily round.
- First load: `Run` starts with one round of every URL. `Ready()` returns a channel closed when that
  first round has returned (each URL loaded or failed). The caller decides whether and how long to wait
  on it (a web gateway might wait a few seconds before serving; a relay need not).
- Static sources are installed by `New` and never fetched.
- No disk cache: after a restart, URL sources are empty until their first fetch returns.

## 3. API

```go
package aiwho

type Kind int
const (Crawler Kind = iota + 1; Agent; Outbound)
func (k Kind) String() string

type Source struct {
    Name, Token, URL, Doc string
    Prefixes []netip.Prefix
    Kind     Kind
}

// Sources returns a copy of the v1 table; a caller may filter it before New.
func Sources() []Source

type Options struct {
    Sources   []Source     // required: Sources() or a filtered copy; empty is an error
    Transport http.RoundTripper // nil: http.DefaultTransport; aiwho owns timeout and redirect policy
    UserAgent string       // "": the default above (not exported)
    Logger    *slog.Logger // nil: slog.Default()
}

func New(o Options) (*Checker, error)

// Run loads every URL source, then refreshes on the schedule above until ctx ends.
// Call it once, usually as `go c.Run(ctx)`; it returns ctx.Err() when ctx ends, and a second call
// returns an error at once. A fetch cut short by ctx is not counted as the source's failure.
func (c *Checker) Run(ctx context.Context) error

// Ready is closed when Run's first round has returned.
func (c *Checker) Ready() <-chan struct{}

type Result struct {
    Source   string // the source that holds the address; "" for none
    Kind     Kind   // Source's kind; 0 for none
    Claimed  string // the source the User-Agent names; "" for none
    Unloaded bool   // Claimed has no list yet, so the claim could not be checked
}

// Verified reports Claimed != "" && Source == Claimed: the claim was proven by address.
// It exists so a caller does not grant a claim's tier to an Outbound answer by mistake.
func (r Result) Verified() bool

// Classify checks a User-Agent claim against its source's list, by the rules below.
func (c *Checker) Classify(ip netip.Addr, userAgent string) Result

// Lookup returns every source, in table order, whose loaded list holds ip. IP only.
func (c *Checker) Lookup(ip netip.Addr) []string

// Stats returns one row per source, in table order.
func (c *Checker) Stats() []Stat
```

`Classify` rules:

1. Unmap an IPv4-mapped IPv6 address. An invalid address returns the zero `Result`.
2. The first source in table order whose `Token` is a case-sensitive substring of the User-Agent is
   the claim (`Claimed`). Tokens are checked by `New` to be distinct and not nested, so at most one
   realistic match exists; a User-Agent stuffed with several tokens gets only the first.
3. If an `Outbound` source in the table holds the address, the result is that source, with `Claimed`
   kept and not verified, even when the claimed list also holds the address (see "Shared egress
   wins" below). For example a Claude-User claim from Anthropic's outbound range gives
   `Source: anthropic-outbound`, `Kind: Outbound`, `Claimed: claude-user`. This holds only for the
   `Outbound` rows the caller's table keeps: a caller that filters `Sources()` keeps them.
4. If the claimed source's list holds the address, the result is that source (verified).
5. Otherwise the address-only sources (no `Token`, another kind) are checked: if one holds the
   address, the result is that source. v1 ships none.
6. A User-Agent with no token checks only steps 3 and 5. Sources with a token are never matched by
   address alone in `Classify`: a crawler's address without its token proves nothing about this
   request.

Trust model: the address proves the operator; the token only says which of that operator's products
sent the request. aiwho trusts an operator to label its own traffic, so a substring match is enough
(`Googlebot-Image` from Google's list is Googlebot, kind crawler). A third party can write any
User-Agent, but cannot send from the operator's addresses, so a spoofed token from elsewhere gets no
source. Where one file covers several products (Anthropic's three crawlers), the token picks the row;
the file does not let aiwho check that pairing further.

Shared egress wins (decided 2026-12-11). The trust model holds only where the operator alone sends
from the address. An `Outbound` range is shared by the platform's customers, so an address inside one
proves the platform and nothing more, whatever product list also holds it. This case is real:
`claude.com/crawling/bots.json` lists 153.61.208.192/27, inside the shared 153.61.208.0/20, and
Anthropic's IP page says a request from that range "shows that it came through Anthropic, not which
customer sent it". So a Claude-User claim from that /27 answers `anthropic-outbound`, not verified.
The cost: a genuine Anthropic bot in that /27 gets the outbound answer. `Lookup` still lists both.

`Lookup` is the IP-only call. It does not look at tokens: it lists every source whose list holds the
address (an address can sit in more than one: `9.129.0.0/16` is in both `chatgpt-user` and
`chatgpt-connectors` today). The relay either filters `Sources()` to the connectors it trusts before
`New` and treats a non-empty answer as inside, or checks the names itself.

`Lookup` unmaps an IPv4-mapped address and returns nil for an invalid one, as `Classify` does.

Sources that share one URL hold the same addresses, so `Lookup` cannot tell them apart (an address in
`claude.com/crawling/bots.json` is in `claudebot`, `claude-searchbot` and `claude-user`).

Lookup cost: a linear scan of about 2,000 prefixes in total, a few microseconds; fine per request or per
connection. A trie can replace it later behind the same calls.

Both calls are safe for concurrent use with `Run`.

## 4. Stats and logs

```go
type Stat struct {
    Name, URL      string
    Kind           Kind
    Prefixes       int       // prefixes held now (v4 + v6)
    CreationTime   string    // as the file published it; "" for static
    LoadedAt       time.Time // last successful load; zero if never
    AttemptedAt    time.Time // last fetch attempt
    LastError      string    // "" after a success
    Loads, Failures int64    // since start
    Skipped        int       // malformed entries skipped in the last load
    FetchDuration  time.Duration // last attempt
}
```

The caller serves `Stats()` on its own metrics endpoint. aiwho logs through the `slog.Logger`: one line
per URL per successful load (names, prefix count, the count held before, creationTime), one per failure
(rate-limited as above). No addresses or User-Agents of the caller's clients are logged.

## 5. Out of scope

- Reverse DNS verification (every v1 source publishes a list; a request never waits on a lookup).
- Web Bot Auth / HTTP message signatures, Cloudflare's verified-bot signals, robots.txt tokens.
- Access tiers, rate limits, blocking: the caller's policy.
- A disk cache, a service or daemon, fetching the table itself from the network.
- The non-standard shapes above (v2), and any list an operator does not publish itself.
