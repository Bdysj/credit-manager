package modelsdev

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// effortRetryDelay spaces catalog downloads started by effort lookups while
// models.dev is unreachable.
const effortRetryDelay = 5 * time.Minute

// effortProviders are the catalog providers whose own models are indexed.
// Resellers list the same IDs with levels their own endpoints accept.
var effortProviders = []string{
	"anthropic", "openai", "google", "xai", "deepseek", "moonshotai", "alibaba", "zai", "minimax", "mistral",
}

// EffortLevels returns the named reasoning levels models.dev publishes for a
// model, or nil when the catalog is not loaded yet or lists none. It never
// waits for the network: a missing or expired catalog is refreshed in the
// background, and the previous one keeps answering meanwhile. Nothing is
// downloaded before the first WarmEfforts call.
func (c *Client) EffortLevels(model string) []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	warmed := !c.effortsUntil.IsZero()
	c.mu.Unlock()
	if warmed {
		c.WarmEfforts()
	}
	model = strings.ToLower(strings.TrimSpace(model))
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.efforts[model]...)
}

// WarmEfforts loads the reasoning levels in the background when they are
// missing or expired. The disk cache is read first so a restart does not have
// to wait for models.dev.
func (c *Client) WarmEfforts() {
	if c == nil {
		return
	}
	now := c.now()
	c.mu.Lock()
	if c.effortsLoading || c.effortsUntil.After(now) {
		c.mu.Unlock()
		return
	}
	c.effortsLoading = true
	empty := c.efforts == nil
	c.mu.Unlock()

	go func() {
		if empty {
			if disk, ok := c.readCacheFile(); ok {
				c.storeEfforts(effortIndex(disk.Providers))
			}
		}
		catalog := c.Get(context.Background(), false)
		index := effortIndex(catalog.Providers)
		ttl := c.CacheTTL
		if ttl <= 0 {
			ttl = cacheTTL
		}
		if catalog.Error != "" || len(index) == 0 {
			ttl = effortRetryDelay
		}
		if len(index) > 0 {
			c.storeEfforts(index)
		}
		c.mu.Lock()
		c.effortsLoading = false
		c.effortsUntil = c.now().Add(ttl)
		c.mu.Unlock()
	}()
}

func (c *Client) storeEfforts(index map[string][]string) {
	c.mu.Lock()
	c.efforts = index
	c.mu.Unlock()
}

// effortIndex maps lowercase model IDs to their reasoning levels. Providers are
// decoded one at a time and malformed ones are skipped.
func effortIndex(raw json.RawMessage) map[string][]string {
	var providers map[string]json.RawMessage
	if json.Unmarshal(raw, &providers) != nil {
		return nil
	}
	index := make(map[string][]string)
	for _, name := range effortProviders {
		var provider struct {
			Models map[string]struct {
				ReasoningOptions []struct {
					Type   string `json:"type"`
					Values []any  `json:"values"`
				} `json:"reasoning_options"`
			} `json:"models"`
		}
		if json.Unmarshal(providers[name], &provider) != nil {
			continue
		}
		for id, model := range provider.Models {
			id = strings.ToLower(strings.TrimSpace(id))
			if _, exists := index[id]; exists {
				continue
			}
			for _, option := range model.ReasoningOptions {
				if option.Type != "effort" {
					continue
				}
				var levels []string
				for _, value := range option.Values {
					if level, ok := value.(string); ok && strings.TrimSpace(level) != "" {
						levels = append(levels, strings.ToLower(strings.TrimSpace(level)))
					}
				}
				if len(levels) > 0 {
					index[id] = levels
				}
				break
			}
		}
	}
	return index
}
