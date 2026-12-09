package discoveryreceiver

import (
	"strings"

	"github.com/spf13/cast"
)

func redactConfig(cfg map[string]any) map[string]any {
	redactedConfig := make(map[string]any)

	for k, v := range cfg {
		redactedConfig[k] = redactValue(k, v)
	}

	return redactedConfig
}

func redactValue(k string, v any) any {
	switch value := v.(type) {
	case map[string]any:
		v = redactConfig(value)
	case map[any]any:
		v = redactConfig(cast.ToStringMap(value))
	case []any:
		redacted := make([]any, len(value))
		for i, vi := range value {
			redacted[i] = redactValue(k, vi)
		}
		v = redacted
	default:
		if shouldRedactKey(k) && v != nil {
			v = "[REDACTED]"
		}
	}
	return v
}

func shouldRedactKey(k string) bool {
	keyFragments := []string{
		"access",
		"api_key",
		"apikey",
		"auth",
		"credential",
		"creds",
		"login",
		"password",
		"pwd",
		"token", // Any key containing "token" will be redacted
		"user",
	}

	lowerCaseKey := strings.ToLower(k)
	for _, fragment := range keyFragments {
		if strings.Contains(lowerCaseKey, fragment) {
			return true
		}
	}

	return false
}
