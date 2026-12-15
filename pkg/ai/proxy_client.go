package ai

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ProviderOptions configures instantiation of a streaming Provider with optional headers and proxy routing.
type ProviderOptions struct {
	Driver       Driver
	BaseURL      string
	APIKey       string
	HTTPClient   *http.Client
	ExtraHeaders map[string]string
	ProxyURL     string
}

// HTTPClientWithProxy returns an *http.Client that routes requests through proxyURL when non-empty.
// Supports http, https, socks5, and socks5h schemes. When proxyURL is empty, base (or http.DefaultClient) is returned.
func HTTPClientWithProxy(base *http.Client, proxyURL string) (*http.Client, error) {
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed == "" {
		if base != nil {
			return base, nil
		}
		return http.DefaultClient, nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("ai: invalid proxy url %q: %w", proxyURL, err)
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("ai: unsupported proxy scheme %q", parsed.Scheme)
	}
	if strings.TrimSpace(parsed.Host) == "" {
		return nil, fmt.Errorf("ai: proxy url %q missing host", proxyURL)
	}

	var tr *http.Transport
	if base != nil && base.Transport != nil {
		if existingTr, ok := base.Transport.(*http.Transport); ok && existingTr != nil {
			tr = existingTr.Clone()
		}
	}
	if tr == nil {
		if defTr, ok := http.DefaultTransport.(*http.Transport); ok && defTr != nil {
			tr = defTr.Clone()
		} else {
			tr = &http.Transport{}
		}
	}
	tr.Proxy = http.ProxyURL(parsed)

	cloned := &http.Client{Transport: tr}
	if base != nil {
		cloned.Timeout = base.Timeout
		cloned.CheckRedirect = base.CheckRedirect
		cloned.Jar = base.Jar
	}
	return cloned, nil
}

// NewProviderWithOptions instantiates a streaming Provider with optional extra headers and proxy URL.
func NewProviderWithOptions(opts ProviderOptions) (Provider, error) {
	hc, err := HTTPClientWithProxy(opts.HTTPClient, opts.ProxyURL)
	if err != nil {
		return nil, err
	}
	switch opts.Driver {
	case DriverOpenAIResponses:
		return NewOpenAIResponsesProvider(OpenAIResponsesConfig{
			BaseURL:      opts.BaseURL,
			APIKey:       opts.APIKey,
			HTTPClient:   hc,
			ExtraHeaders: opts.ExtraHeaders,
		}), nil
	case DriverOpenAIChat:
		return NewOpenAIChatProvider(OpenAIChatConfig{
			BaseURL:      opts.BaseURL,
			APIKey:       opts.APIKey,
			HTTPClient:   hc,
			ExtraHeaders: opts.ExtraHeaders,
		}), nil
	case DriverAnthropic:
		return NewAnthropicProvider(AnthropicConfig{
			BaseURL:      opts.BaseURL,
			APIKey:       opts.APIKey,
			HTTPClient:   hc,
			ExtraHeaders: opts.ExtraHeaders,
		}), nil
	default:
		return nil, fmt.Errorf("ai: unsupported provider driver %q", opts.Driver)
	}
}
