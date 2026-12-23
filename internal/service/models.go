package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/yuluo688/credit-manager/internal/store"
)

// cloakedModelPrefix marks non-Claude models in CLIProxyAPI's Anthropic model
// list: the prefix is followed by the real ID with its characters reversed.
const cloakedModelPrefix = "claude-fable-5-dd-"

func (s *Service) ModelDisabled(ctx context.Context, model string) (bool, error) {
	if s == nil || s.store == nil {
		return false, errors.New("service not open")
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return false, nil
	}
	rule, err := s.store.ResolvePricingRule(ctx, model)
	if err == nil {
		return !rule.Enabled, nil
	}
	if errors.Is(err, store.ErrPricingRuleNotFound) {
		trimmed := strings.TrimPrefix(model, "models/")
		if trimmed != model {
			return s.ModelDisabled(ctx, trimmed)
		}
		return false, nil
	}
	return false, err
}

func ParseModelDirectoryIDs(body []byte) []string {
	var payload any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil
	}
	root, ok := payload.(map[string]any)
	if !ok {
		return nil
	}
	ids := make([]string, 0)
	for _, field := range []string{"data", "models"} {
		raw, exists := root[field]
		if !exists {
			continue
		}
		items, isList := raw.([]any)
		if !isList {
			continue
		}
		for _, item := range items {
			if id := modelIDFromEntry(item); id != "" {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func (s *Service) HiddenDirectoryModels(ctx context.Context, catalog []string) []string {
	if s == nil || s.store == nil {
		return uniqueSortedStrings(nil)
	}
	rules, err := s.store.ListPricingRules(ctx)
	if err != nil {
		return uniqueSortedStrings(nil)
	}
	hidden := hiddenModelsByRules(rules, catalog)
	for _, rule := range rules {
		if rule.Enabled || rule.MatchKind != store.MatchExact {
			continue
		}
		if id := strings.TrimSpace(rule.Pattern); id != "" {
			hidden = append(hidden, id)
		}
	}
	return uniqueSortedStrings(hidden)
}

func (s *Service) FilterModelDirectory(ctx context.Context, body []byte) ([]byte, bool, error) {
	return s.filterModelDirectory(ctx, body, store.PluginKey{})
}

// FilterModelDirectoryForKey removes globally disabled models and, when the key
// has an allowlist or disables unmatched models, models that key cannot call.
// A zero key leaves the public catalog unchanged aside from disabled models.
func (s *Service) FilterModelDirectoryForKey(ctx context.Context, body []byte, key store.PluginKey) ([]byte, bool, error) {
	return s.filterModelDirectory(ctx, body, key)
}

// IsModelDirectoryBody reports whether body is an OpenAI, Anthropic, Gemini, or
// Codex model list.
func IsModelDirectoryBody(body []byte) bool {
	root, ok := decodeModelDirectory(body)
	return ok && looksLikeModelDirectory(root)
}

// AnnotateModelEfforts adds the reasoning levels a model accepts to every entry
// of an OpenAI or Anthropic model list: Anthropic lists carry the official
// capabilities.effort object, OpenAI lists the supported_reasoning_levels array
// of the Codex catalog. Existing values are kept, and models without known
// levels stay unchanged. Codex and Gemini lists are returned as they are.
func AnnotateModelEfforts(body []byte, levelsFor func(model string) []string) ([]byte, bool, error) {
	root, ok := decodeModelDirectory(body)
	if !ok || !looksLikeModelDirectory(root) {
		return body, false, nil
	}
	items, isList := root["data"].([]any)
	if !isList {
		return body, false, nil
	}
	_, anthropic := root["first_id"]
	changed := false
	for _, item := range items {
		entry, isObject := item.(map[string]any)
		if !isObject {
			continue
		}
		levels := levelsFor(modelIDFromEntry(item))
		if len(levels) == 0 {
			continue
		}
		if anthropic {
			changed = addAnthropicEffort(entry, levels) || changed
			continue
		}
		if _, exists := entry["supported_reasoning_levels"]; exists {
			continue
		}
		supported := make([]any, 0, len(levels))
		for _, level := range levels {
			supported = append(supported, map[string]any{"effort": level})
		}
		entry["supported_reasoning_levels"] = supported
		changed = true
	}
	if !changed {
		return body, false, nil
	}
	out, err := json.Marshal(root)
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}

// anthropicEffortLevels are the levels Anthropic's capabilities.effort names.
var anthropicEffortLevels = []string{"low", "medium", "high", "xhigh", "max"}

func addAnthropicEffort(entry map[string]any, levels []string) bool {
	capabilities, isObject := entry["capabilities"].(map[string]any)
	if !isObject {
		if entry["capabilities"] != nil {
			return false
		}
		capabilities = map[string]any{}
	}
	if capabilities["effort"] != nil {
		return false
	}
	effort := map[string]any{}
	supported := false
	for _, level := range anthropicEffortLevels {
		has := slices.Contains(levels, level)
		effort[level] = map[string]any{"supported": has}
		supported = supported || has
	}
	if !supported {
		return false
	}
	effort["supported"] = true
	capabilities["effort"] = effort
	entry["capabilities"] = capabilities
	return true
}

func (s *Service) filterModelDirectory(ctx context.Context, body []byte, key store.PluginKey) ([]byte, bool, error) {
	root, ok := decodeModelDirectory(body)
	if !ok || !looksLikeModelDirectory(root) {
		return body, false, nil
	}
	s.rememberDirectoryIDs(ParseModelDirectoryIDs(body))
	rules, err := s.store.ListPricingRules(ctx)
	if err != nil {
		return nil, false, err
	}
	changed := false
	for _, field := range []string{"data", "models"} {
		raw, exists := root[field]
		if !exists {
			continue
		}
		items, isList := raw.([]any)
		if !isList {
			continue
		}
		kept := make([]any, 0, len(items))
		for _, item := range items {
			id := modelIDFromEntry(item)
			if id == "" {
				kept = append(kept, item)
				continue
			}
			if modelDisabledByRules(id, rules) || !directoryModelVisible(key, id) {
				changed = true
				continue
			}
			kept = append(kept, item)
		}
		root[field] = kept
	}
	if !changed {
		return body, false, nil
	}
	updateDirectoryCursors(root)
	out, err := json.Marshal(root)
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}

func decodeModelDirectory(body []byte) (map[string]any, bool) {
	if len(body) == 0 {
		return nil, false
	}
	var payload any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, false
	}
	root, ok := payload.(map[string]any)
	return root, ok
}

func looksLikeModelDirectory(root map[string]any) bool {
	if obj, _ := root["object"].(string); obj == "list" {
		return true
	}
	// Anthropic lists have no "object" field; they are {data, has_more, first_id, last_id}.
	if _, isList := root["data"].([]any); isList {
		_, hasFirst := root["first_id"]
		_, hasLast := root["last_id"]
		if hasFirst && hasLast {
			return true
		}
	}
	if _, hasModels := root["models"]; hasModels {
		if _, hasChoices := root["choices"]; !hasChoices {
			return true
		}
	}
	return false
}

// updateDirectoryCursors keeps Anthropic's first_id and last_id on entries that
// survived filtering, so they cannot reveal a removed model.
func updateDirectoryCursors(root map[string]any) {
	items, isList := root["data"].([]any)
	if !isList {
		return
	}
	cursor := func(index int) string {
		if len(items) == 0 {
			return ""
		}
		entry, _ := items[index].(map[string]any)
		id, _ := entry["id"].(string)
		return id
	}
	if _, exists := root["first_id"]; exists {
		root["first_id"] = cursor(0)
	}
	if _, exists := root["last_id"]; exists {
		root["last_id"] = cursor(len(items) - 1)
	}
}

// directoryModelVisible reports whether this key may call id.
// An empty allowlist still means every model, matching reserve. Patterns may
// be written with or without the Gemini "models/" catalog prefix.
func directoryModelVisible(key store.PluginKey, id string) bool {
	if !directoryAllowlistAllows(key, id) {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(key.UnmatchedModelsMode), store.UnmatchedModelsDisabled) {
		return true
	}
	if _, ok := store.MatchModelTokenLimit(key.ModelTokenLimits, id); ok {
		return true
	}
	if !strings.HasPrefix(id, "models/") {
		if _, ok := store.MatchModelTokenLimit(key.ModelTokenLimits, "models/"+id); ok {
			return true
		}
	}
	return false
}

func directoryAllowlistAllows(key store.PluginKey, id string) bool {
	if len(key.AllowedModels) == 0 {
		return true
	}
	if store.ModelAllowed(key, id) {
		return true
	}
	if strings.HasPrefix(id, "models/") {
		return store.ModelAllowed(store.PluginKey{AllowedModels: key.AllowedModels}, strings.TrimPrefix(id, "models/"))
	}
	return store.ModelAllowed(store.PluginKey{AllowedModels: key.AllowedModels}, "models/"+id)
}

func modelIDFromEntry(item any) string {
	switch value := item.(type) {
	case string:
		return normalizeModelListID(value)
	case map[string]any:
		for _, key := range []string{"id", "name", "model", "slug"} {
			raw, _ := value[key].(string)
			if id := normalizeModelListID(raw); id != "" {
				return id
			}
		}
	}
	return ""
}

func normalizeModelListID(id string) string {
	id = strings.TrimSpace(id)
	id = strings.TrimPrefix(id, "models/")
	return uncloakModelID(strings.TrimSpace(id))
}

// uncloakModelID restores the real ID of a model renamed for Anthropic clients.
// Allowlists, pricing rules, and the remembered catalog all use real IDs.
func uncloakModelID(id string) string {
	encoded, cloaked := strings.CutPrefix(id, cloakedModelPrefix)
	if !cloaked || encoded == "" {
		return id
	}
	runes := []rune(encoded)
	slices.Reverse(runes)
	return string(runes)
}
