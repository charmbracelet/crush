package config

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/jq"
	"github.com/charmbracelet/crush/internal/oauth"
)

// WebSearchDuckDuckGo is the free provider web_search uses unless another
// is selected. It scrapes DuckDuckGo's HTML page, so it is built in rather
// than described by a WebSearchProvider.
const WebSearchDuckDuckGo = "duckduckgo"

// ToolWebSearch picks the search engine behind the web_search tool and
// declares custom engines or overrides of the built-in ones.
type ToolWebSearch struct {
	Provider  string                       `json:"provider,omitempty" jsonschema:"description=Provider the web_search tool uses: duckduckgo (free)\\, a built-in API provider (brave\\, kagi)\\, or a name defined under providers,default=duckduckgo,example=kagi,example=brave"`
	Providers map[string]WebSearchProvider `json:"providers,omitempty" jsonschema:"description=Custom web search providers by name. An entry named after a built-in provider overrides its fields\\, such as api_key."`
}

// WebSearchProvider is a search engine reached over HTTP. A search sends
// one request built from URL, Headers, and Body, and maps the JSON response
// to results with the Results jq program.
type WebSearchProvider struct {
	URL     string            `json:"url,omitempty" jsonschema:"description=Request URL. {query}\\, {count}\\, and {api_key} are replaced with URL-escaped values. Supports $VAR and $(command).,example=https://searx.example.com/search?q={query}&format=json"`
	APIKey  string            `json:"api_key,omitempty" jsonschema:"description=API key\\, available to url and headers as {api_key}. Supports $VAR and $(command).,example=$KAGI_API_KEY"`
	Headers map[string]string `json:"headers,omitempty" jsonschema:"description=Request headers. {api_key} is replaced in values. Supports $VAR and $(command)."`
	Body    string            `json:"body,omitempty" jsonschema:"description=jq program that builds the JSON request body from {query\\, count}. When set the request is a POST.,example={query: .query\\, limit: .count}"`
	Results string            `json:"results,omitempty" jsonschema:"description=jq program that maps the JSON response to an array of {title\\, url\\, snippet},example=[.results[] | {title\\, url\\, snippet: .content}]"`
	Paid    bool              `json:"paid,omitempty" jsonschema:"description=Whether each search is billed. The model is told searches cost money and permission prompts say so.,default=false"`

	// Name is how the provider is shown to the model and in permission
	// prompts. It is not configurable: presets carry their brand name and
	// custom providers use their key.
	Name string `json:"-"`

	// KeyEnv is the environment variable a preset reads its API key from
	// while the user has not set api_key, so a missing key can be named
	// without echoing the api_key setting.
	KeyEnv string `json:"-"`
}

// webSearchPresets are the API providers Crush knows out of the box. Adding
// one is a single entry: where to send the query, where the key goes, and
// a jq program that maps the response to {title, url, snippet}. Every
// preset that bills per search must set Paid.
var webSearchPresets = map[string]WebSearchProvider{
	"brave": {
		Name:    "Brave",
		URL:     "https://api.search.brave.com/res/v1/web/search?q={query}&count={count}&text_decorations=false",
		KeyEnv:  "BRAVE_SEARCH_API_KEY",
		Headers: map[string]string{"X-Subscription-Token": "{api_key}"},
		Results: "[.web.results[]? | {title, url, snippet: .description}]",
		Paid:    true,
	},
	"kagi": {
		Name:    "Kagi",
		URL:     "https://kagi.com/api/v1/search",
		KeyEnv:  "KAGI_API_KEY",
		Headers: map[string]string{"Authorization": "Bearer {api_key}"},
		Body:    "{query: .query, limit: .count}",
		Results: "[.data.search[]? | {title, url, snippet}]",
		Paid:    true,
	},
}

// WebSearchPresetNames returns the built-in API providers, sorted.
func WebSearchPresetNames() []string {
	return slices.Sorted(maps.Keys(webSearchPresets))
}

// Selected returns the name and settings of the provider web_search uses,
// with the user's fields laid over the built-in preset of the same name.
// ok is false when DuckDuckGo, the default, is selected.
func (t ToolWebSearch) Selected() (name string, p WebSearchProvider, ok bool) {
	if t.Provider == "" || t.Provider == WebSearchDuckDuckGo {
		return WebSearchDuckDuckGo, WebSearchProvider{}, false
	}
	return t.Provider, t.provider(t.Provider), true
}

// provider merges the user's entry for name over its preset, if any.
func (t ToolWebSearch) provider(name string) WebSearchProvider {
	p := webSearchPresets[name]
	user := t.Providers[name]
	p.URL = cmp.Or(user.URL, p.URL)
	if user.APIKey != "" {
		p.APIKey, p.KeyEnv = user.APIKey, ""
	} else if p.KeyEnv != "" {
		p.APIKey = "$" + p.KeyEnv
	}
	p.Body = cmp.Or(user.Body, p.Body)
	p.Results = cmp.Or(user.Results, p.Results)
	// A user cannot mark a billed preset as free.
	p.Paid = p.Paid || user.Paid
	headers := maps.Clone(p.Headers)
	if len(user.Headers) > 0 && headers == nil {
		headers = make(map[string]string, len(user.Headers))
	}
	maps.Copy(headers, user.Headers)
	p.Headers = headers
	p.Name = cmp.Or(p.Name, name)
	return p
}

// Resolved returns p with its URL, API key, and headers expanded through r.
// It fails without sending anything when the provider needs an API key and
// none is set, so a paid provider is never called anonymously.
func (p WebSearchProvider) Resolved(r VariableResolver) (WebSearchProvider, error) {
	if r == nil {
		r = IdentityResolver()
	}
	out := p
	var err error
	if out.URL, err = r.ResolveValue(p.URL); err != nil {
		return p, fmt.Errorf("%s url: %w", p.Name, err)
	}
	if !strings.HasPrefix(out.URL, "https://") && !strings.HasPrefix(out.URL, "http://") {
		return p, fmt.Errorf("%s url must start with https:// or http://", p.Name)
	}
	if p.APIKey != "" {
		// Errors name the field, never its value or the resolver's message:
		// both can quote the key, and they reach logs and the model.
		if out.APIKey, err = r.ResolveValue(p.APIKey); err != nil {
			return p, fmt.Errorf("%s api_key could not be expanded; check the variable or command it uses", p.Name)
		}
	}
	out.Headers = make(map[string]string, len(p.Headers))
	for _, k := range slices.Sorted(maps.Keys(p.Headers)) {
		v, err := r.ResolveValue(p.Headers[k])
		if err != nil {
			return p, fmt.Errorf("%s header %s could not be expanded; check the variable or command it uses", p.Name, k)
		}
		out.Headers[k] = v
	}
	if out.APIKey == "" && p.usesAPIKey() {
		switch {
		case p.KeyEnv != "":
			return p, fmt.Errorf("%s needs an API key; set %s or its api_key", p.Name, p.KeyEnv)
		case p.APIKey == "":
			return p, fmt.Errorf("%s needs an API key; set api_key for it", p.Name)
		default:
			return p, fmt.Errorf("%s needs an API key; its api_key is empty", p.Name)
		}
	}
	return out, nil
}

// usesAPIKey reports whether the request references {api_key}.
func (p WebSearchProvider) usesAPIKey() bool {
	if strings.Contains(p.URL, "{api_key}") {
		return true
	}
	for _, v := range p.Headers {
		if strings.Contains(v, "{api_key}") {
			return true
		}
	}
	return false
}

// redacted returns a copy of p with its key and header values replaced.
func (p WebSearchProvider) redacted() WebSearchProvider {
	p.APIKey = oauth.RedactSecret(p.APIKey)
	p.Headers = redactMap(p.Headers)
	return p
}

// ValidateWebSearch rejects an unknown provider and incomplete or invalid
// provider definitions, so a typo fails at startup instead of on the first
// search.
func (c *Config) ValidateWebSearch() error {
	ws := c.Tools.WebSearch
	if _, ok := ws.Providers[WebSearchDuckDuckGo]; ok {
		return errors.New("duckduckgo is built in and cannot be redefined; pick another name")
	}
	for _, name := range slices.Sorted(maps.Keys(ws.Providers)) {
		p := ws.provider(name)
		if p.URL == "" {
			return fmt.Errorf("web search provider %s needs a url", name)
		}
		if p.Results == "" {
			return fmt.Errorf("web search provider %s needs a results jq program", name)
		}
		for field, program := range map[string]string{"body": p.Body, "results": p.Results} {
			if program == "" {
				continue
			}
			if _, err := jq.Compile(program); err != nil {
				return fmt.Errorf("web search provider %s %s: %w", name, field, err)
			}
		}
	}
	if name, _, ok := ws.Selected(); ok {
		if _, preset := webSearchPresets[name]; !preset {
			if _, custom := ws.Providers[name]; !custom {
				return fmt.Errorf("unknown web search provider %q, expected %s, %s, or one defined under tools.web_search.providers",
					name, WebSearchDuckDuckGo, strings.Join(WebSearchPresetNames(), ", "))
			}
		}
	}
	return nil
}
