# AnySearch web search

Crush's built-in `web_search` tool can use AnySearch directly without an MCP
shim. This keeps search available to the agentic fetch subagent while making
the credential explicit and easy to rotate.

## Configure

Set the key in the environment used to start Crush:

```sh
export ANYSEARCH_API_KEY="..."
crush
```

The key is read at request time and is never written to `crushrc`, tool output,
or logs. Requests go to `https://api.anysearch.com` by default. For a compatible
gateway or a local test server, set `ANYSEARCH_API_URL`; it may be an API root
or an endpoint ending in `/v1/search` or `/v1/extract`.

Without `ANYSEARCH_API_KEY`, Crush keeps its existing anonymous DuckDuckGo
fallback. This makes the integration backwards-compatible and avoids an
unconfigured installation failing at startup.

## Search capabilities

`web_search` always supports the existing `query` and `max_results` fields. With
AnySearch configured it also accepts the following optional fields. AnySearch's
API limits `max_results` to 10, so requests above 10 are capped only on the
AnySearch path; the existing anonymous DuckDuckGo path keeps Crush's 20-result
limit.

- `tag`: a discovered vertical capability such as `finance.quote`.
- `params`: the parameters required by that capability.
- `zone`: for example `cn` or `intl`.
- `language`: for example `zh-CN` or `en`.

The tool is a parallel agent tool, so independent calls can be issued together.
Crush preserves the result title, URL and snippet. AnySearch `content` is used
as a bounded snippet only when a result has no snippet.

`web_fetch` and the search subagent's URL mode use AnySearch `POST /v1/extract`
when the key is configured. This returns cleaned page content and the page
title. When `ANYSEARCH_API_KEY` is not configured, Crush keeps its existing
direct HTTP fetch behavior unchanged. AnySearch extraction is limited to
publicly accessible HTTP(S) pages, as required by the API; it does not add
login, cookie, or browser-session capabilities.

## Errors and privacy

Non-2xx responses include the HTTP status and `X-Request-ID` for support, but
never echo the response body or API key. The request context controls
cancellation and the HTTP client timeout remains the caller's responsibility.
Do not commit `ANYSEARCH_API_KEY` or put it in a project configuration file.

## Verification

Unit tests run against an `httptest` server and verify bearer authentication,
vertical parameters, URL extraction, and request-ID-safe error handling:

```sh
go test ./internal/agent/tools -run 'Test(SearchAnySearch|ExtractAnySearch|AnySearchError|NewWebSearchToolCapsAnySearchMaxResults)'
```
