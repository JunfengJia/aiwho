# aiwho

aiwho tells you which AI agent or crawler sent a request. It loads each operator's own published IP list
and checks an address against it, with or without a User-Agent.

```go
c, err := aiwho.New(aiwho.Options{Sources: aiwho.Sources()}) // or a filtered copy; keep the Outbound rows
if err != nil { ... }
go c.Run(ctx) // first load now, then every 24 h; lists that never loaded retry every 30 s

// A web gateway: IP and User-Agent.
r := c.Classify(ip, userAgent)
if r.Verified() && r.Kind == aiwho.Agent { ... } // e.g. ChatGPT-User from OpenAI's list

// A TLS relay: IP only.
names := c.Lookup(ip) // every source whose list holds ip, e.g. ["chatgpt-user" "chatgpt-connectors"]

// Metrics: one row per source (prefix count, last load, last error, creationTime).
stats := c.Stats()
```

`c.Ready()` returns a channel that closes once the first load of every list has returned. Wait on it,
with your own timeout, if requests in the first seconds after start matter.

An address inside a platform's shared egress (Anthropic's API outbound ranges) is never a verified
claim, even when a product list also holds it: any customer of that platform can send from it. This
needs the Outbound rows in the table, so a filter of `Sources()` should keep them.

Sources (v1): Googlebot, Google-Agent, bingbot, GPTBot, OAI-SearchBot, ChatGPT-User, ChatGPT connectors
(openai-mcp), PerplexityBot, Perplexity-User, Applebot, ClaudeBot, Claude-SearchBot, Claude-User,
MistralAI-User, MistralAI-Index, DuckAssistBot, and Anthropic's API outbound ranges (address only).
See `DESIGN.md` for the rules and what is out of scope.

Report a bug or a missing source in an issue. This repository does not take pull requests.

MIT license.
