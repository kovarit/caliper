package adapter

import (
	"context"
	"strings"
	"sync"
)

// Registry holds the ordered set of Caliper CLI adapters (Wave 1 then Wave 2).
type Registry struct {
	ordered []Adapter
	byID    map[string]Adapter
}

// NewRegistry constructs a Registry containing all 6 adapters configured with
// any matching user overrides keyed by adapter ID.
func NewRegistry(overrides map[string]Override) *Registry {
	lookup := func(id string) Override {
		if overrides == nil {
			return Override{}
		}
		return overrides[id]
	}

	adapters := []Adapter{
		// Wave 1: native OSC 7501 status
		newCodexAdapter(lookup("codex")),
		newClaudeAdapter(lookup("claude")),
		newAgyAdapter(lookup("agy")),
		newOpenCodeAdapter(lookup("opencode")),
		// Wave 2: fallback status
		newGeminiAdapter(lookup("gemini")),
		newGrokAdapter(lookup("grok")),
	}

	byID := make(map[string]Adapter, len(adapters))
	for _, a := range adapters {
		byID[a.ID()] = a
	}
	return &Registry{
		ordered: adapters,
		byID:    byID,
	}
}

// Get looks up an adapter by ID (case-insensitive).
func (r *Registry) Get(id string) (Adapter, bool) {
	if r == nil {
		return nil, false
	}
	a, ok := r.byID[strings.ToLower(strings.TrimSpace(id))]
	return a, ok
}

// All returns a copy of all registered adapters ordered Wave 1 then Wave 2.
func (r *Registry) All() []Adapter {
	if r == nil {
		return nil
	}
	out := make([]Adapter, len(r.ordered))
	copy(out, r.ordered)
	return out
}

// Wave returns adapters belonging to the given rollout wave (1 or 2).
func (r *Registry) Wave(n int) []Adapter {
	if r == nil {
		return nil
	}
	var out []Adapter
	for _, a := range r.ordered {
		if a.Wave() == n {
			out = append(out, a)
		}
	}
	return out
}

// DetectAll probes every registered adapter concurrently and returns results
// preserving Wave 1 then Wave 2 order.
func (r *Registry) DetectAll(ctx context.Context) []DetectResult {
	if r == nil {
		return nil
	}
	results := make([]DetectResult, len(r.ordered))
	var wg sync.WaitGroup
	for i, a := range r.ordered {
		wg.Add(1)
		go func(idx int, adp Adapter) {
			defer wg.Done()
			results[idx] = adp.Detect(ctx)
		}(i, a)
	}
	wg.Wait()
	return results
}
