package config

import "fmt"

// CredentialFields are the global config keys that hold what signing in to
// a provider stored, which signing out removes: the OAuth token, the API
// key that mirrors its access token, and any model catalog the sign-in
// fetched.
func CredentialFields(provider string) []string {
	fields := []string{
		fmt.Sprintf("providers.%s.oauth", provider),
		fmt.Sprintf("providers.%s.api_key", provider),
	}
	switch provider {
	case "openai":
		fields = append(fields, "providers.openai.chatgpt_models")
	case "xai":
		fields = append(fields, "providers.xai.grok_models")
	}
	return fields
}

// SignedIn lists the providers with a stored sign-in.
func (c *Config) SignedIn() []string {
	var ids []string
	for id, p := range c.Providers.Seq2() {
		if p.OAuthToken != nil {
			ids = append(ids, id)
		}
	}
	return ids
}
