package money

// DisplayInputTotal includes cached input across provider usage formats. Raw
// input and the price book remain unchanged for billing and historical audit.
func DisplayInputTotal(usage TokenUsage, model, provider string) int64 {
	read := usage.CacheRead
	if read == 0 {
		read = usage.Cached
	}
	cache := saturatingAdd(read, usage.CacheCreation)
	input := usage.Input
	if usage.ReportedTotal > 0 {
		// Reasoning is already included in output by the provider's usage.
		// Legacy Cached may alias cache creation; the official total wins.
		return max(0, usage.ReportedTotal-usage.Output)
	} else if DefaultAccountingMode(model, provider) == AccountingInputExcludesCache {
		input = saturatingAdd(input, cache)
	}
	return max(0, input, cache)
}
