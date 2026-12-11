package aiwho

import "net/netip"

// anthropicCrawlers is one file for all three of Anthropic's crawlers.
const anthropicCrawlers = "https://claude.com/crawling/bots.json"

// sources is the v1 table, checked against each operator's page on
// 2026-12-11. Every URL serves the standard shape (see parse). Order matters
// only for reading: New rejects tokens that could match the same User-Agent.
var sources = []Source{
	{Name: "googlebot", Token: "Googlebot", Kind: Crawler,
		URL: "https://developers.google.com/static/crawling/ipranges/common-crawlers.json",
		Doc: "https://developers.google.com/crawling/docs/crawlers-fetchers/verify-google-requests"},
	{Name: "google-agent", Token: "Google-Agent", Kind: Agent,
		URL: "https://developers.google.com/static/crawling/ipranges/user-triggered-agents.json",
		Doc: "https://developers.google.com/crawling/docs/crawlers-fetchers/google-user-triggered-fetchers"},
	{Name: "bingbot", Token: "bingbot", Kind: Crawler,
		URL: "https://www.bing.com/toolbox/bingbot.json",
		Doc: "https://www.bing.com/webmasters/help/verifying-that-bingbot-is-bingbot-3905dc26"},
	{Name: "gptbot", Token: "GPTBot", Kind: Crawler,
		URL: "https://openai.com/gptbot.json",
		Doc: "https://platform.openai.com/docs/bots"},
	{Name: "oai-searchbot", Token: "OAI-SearchBot", Kind: Crawler,
		URL: "https://openai.com/searchbot.json",
		Doc: "https://platform.openai.com/docs/bots"},
	{Name: "chatgpt-user", Token: "ChatGPT-User", Kind: Agent,
		URL: "https://openai.com/chatgpt-user.json",
		Doc: "https://platform.openai.com/docs/bots"},
	// ChatGPT's apps (MCP connectors) send "openai-mcp/<version>". OpenAI
	// serves this file but no current doc page links it.
	{Name: "chatgpt-connectors", Token: "openai-mcp", Kind: Agent,
		URL: "https://openai.com/chatgpt-connectors.json",
		Doc: "https://openai.com/chatgpt-connectors.json"},
	{Name: "perplexitybot", Token: "PerplexityBot", Kind: Crawler,
		URL: "https://www.perplexity.ai/perplexitybot.json",
		Doc: "https://docs.perplexity.ai/guides/bots"},
	{Name: "perplexity-user", Token: "Perplexity-User", Kind: Agent,
		URL: "https://www.perplexity.ai/perplexity-user.json",
		Doc: "https://docs.perplexity.ai/guides/bots"},
	{Name: "applebot", Token: "Applebot", Kind: Crawler,
		URL: "https://search.developer.apple.com/applebot.json",
		Doc: "https://support.apple.com/en-us/119829"},
	{Name: "claudebot", Token: "ClaudeBot", Kind: Crawler,
		URL: anthropicCrawlers, Doc: "https://support.claude.com/en/articles/8896518"},
	{Name: "claude-searchbot", Token: "Claude-SearchBot", Kind: Crawler,
		URL: anthropicCrawlers, Doc: "https://support.claude.com/en/articles/8896518"},
	{Name: "claude-user", Token: "Claude-User", Kind: Agent,
		URL: anthropicCrawlers, Doc: "https://support.claude.com/en/articles/8896518"},
	{Name: "mistralai-user", Token: "MistralAI-User", Kind: Agent,
		URL: "https://mistral.ai/mistralai-user-ips.json",
		Doc: "https://docs.mistral.ai/robots"},
	{Name: "mistralai-index", Token: "MistralAI-Index", Kind: Crawler,
		URL: "https://mistral.ai/mistralai-index-ips.json",
		Doc: "https://docs.mistral.ai/robots"},
	{Name: "duckassistbot", Token: "DuckAssistBot", Kind: Crawler,
		URL: "https://duckduckgo.com/duckassistbot.json",
		Doc: "https://duckduckgo.com/duckduckgo-help-pages/results/duckassistbot"},
	// Anthropic publishes its API outbound ranges as prose, not a file. Every
	// Anthropic customer shares them (connectors, web fetch, any API call), so
	// they prove the platform, not a product: kind Outbound, no token.
	{Name: "anthropic-outbound", Kind: Outbound,
		Prefixes: []netip.Prefix{
			netip.MustParsePrefix("160.79.104.0/21"),
			netip.MustParsePrefix("153.61.208.0/20"),
		},
		Doc: "https://platform.claude.com/docs/en/api/ip-addresses"},
}

// Sources returns a copy of the v1 table. A caller may filter it before New.
func Sources() []Source {
	out := make([]Source, len(sources))
	for i, s := range sources {
		s.Prefixes = append([]netip.Prefix(nil), s.Prefixes...)
		out[i] = s
	}
	return out
}
