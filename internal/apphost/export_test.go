package apphost

// Test hooks for core_test.

type CapRuleInfo struct{ Method, Pattern, Cap string }

func CapRulePatterns() []CapRuleInfo {
	out := make([]CapRuleInfo, len(capRules))
	for i, r := range capRules {
		out[i] = CapRuleInfo{r.Method, r.Pattern, r.Cap}
	}
	return out
}

func CapabilityFor(method, apiPath string) string { return capabilityFor(method, apiPath) }
