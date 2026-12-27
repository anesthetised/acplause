package agent

import (
	"cmp"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anesthetised/acplause/internal/acp"
	"github.com/anesthetised/acplause/internal/llm"
)

// Config option ids.
const (
	configMode   = "mode"
	configModel  = "model"
	configEffort = "reasoning_effort"
	configSpeed  = "speed"
)

// catalogTTL is how long a loaded catalog is served before the next
// session/new or resume reloads it in the background.
const catalogTTL = time.Hour

// effortDefault leaves reasoning effort to the provider.
const effortDefault = "default"

var errNoInitialModel = errors.New("no usable model is selected. Set ACPLAUSE_DEFAULT_MODEL in the launcher environment to a model ID with tool support from the provider's /models catalog and restart acplause")

var efforts = []acp.ConfigOptionValue{
	{Value: effortDefault, Name: "Default", Description: "The provider's default"},
	{Value: "minimal", Name: "Minimal"},
	{Value: "low", Name: "Low"},
	{Value: "medium", Name: "Medium"},
	{Value: "high", Name: "High"},
}

// cacheCatalog keeps only a successful load, so one provider outage does not
// fail new sessions and resumes after it recovers. Callers that arrive during
// the first load share it, failure included. Once loaded, a catalog older
// than ttl is reloaded in the background: callers keep getting the previous
// one without waiting, and a failed reload leaves it in place (warned about
// and retried by a later caller). At most one load is in flight.
func cacheCatalog(load func() (*catalog, error), ttl time.Duration, log *slog.Logger) func() (*catalog, error) {
	var (
		mu       sync.Mutex
		loaded   *catalog
		loadedAt time.Time
		attempt  chan struct{} // closed when the load in flight ends
		err      error         // of the last finished load
	)
	start := func() chan struct{} { // mu held
		done := make(chan struct{})
		attempt = done
		go func() {
			c, e := load()
			mu.Lock()
			if e == nil {
				loaded, loadedAt = c, time.Now()
			} else if loaded != nil {
				log.Warn("model catalog reload failed; keeping the previous list", "error", e)
			}
			err, attempt = e, nil
			mu.Unlock()
			close(done)
		}()
		return done
	}
	return func() (*catalog, error) {
		mu.Lock()
		if loaded != nil {
			if attempt == nil && time.Since(loadedAt) >= ttl {
				start()
			}
			defer mu.Unlock()
			return loaded, nil
		}
		done := attempt
		if done == nil {
			done = start()
		}
		mu.Unlock()
		<-done
		mu.Lock()
		defer mu.Unlock()
		if loaded != nil {
			return loaded, nil
		}
		return nil, err
	}
}

// catalog is the set of models a session may use: those that accept tools.
type catalog struct {
	models  map[string]llm.Model
	choices []acp.ConfigOptionValue
	groups  []acp.ConfigOptionValue // nil when a flat list suffices
}

func newCatalog(listed []llm.Model) *catalog {
	c := &catalog{models: make(map[string]llm.Model)}
	for _, m := range listed {
		if m.ID != "" && m.Supports("tools") {
			c.models[m.ID] = m
		}
	}
	for _, m := range c.models {
		c.choices = append(c.choices, acp.ConfigOptionValue{Value: m.ID, Name: cmp.Or(m.Name, m.ID)})
	}
	slices.SortFunc(c.choices, func(x, y acp.ConfigOptionValue) int { return cmp.Compare(x.Value, y.Value) })
	groups := map[string]acp.ConfigOptionValue{}
	for _, choice := range c.choices {
		id, name := "unqualified", "Other models"
		if prefix, rest, found := strings.Cut(choice.Value, "/"); found && prefix != "" && rest != "" {
			id, name = "provider:"+prefix, prefix
		}
		group := groups[id]
		group.GroupID, group.Name = id, name
		group.Options = append(group.Options, choice)
		groups[id] = group
	}
	if len(groups) > 1 {
		for _, id := range slices.Sorted(maps.Keys(groups)) {
			c.groups = append(c.groups, groups[id])
		}
	}
	return c
}

func (c *catalog) has(model string) bool {
	_, ok := c.models[model]
	return ok
}

// initialSelection uses only an available saved choice or an explicit launcher
// default. An empty model can still be resolved by an explicit setup entry.
// Effort belongs to the saved model and never carries to a fallback.
func (c *catalog) initialSelection(saved modelSelection, fallback string) modelSelection {
	if c.has(saved.model) {
		if !c.reasons(saved.model) || !validEffort(saved.effort) {
			saved.effort = effortDefault
		}
		return saved
	}
	if c.has(fallback) {
		return modelSelection{model: fallback, effort: effortDefault}
	}
	return modelSelection{effort: effortDefault}
}

// contextLength is the model's context window, or 0 if unknown.
func (c *catalog) contextLength(model string) uint64 { return c.models[model].ContextLength }

// outputLimit is the advertised output ceiling, which can be much smaller
// than the context window. Zero means the provider did not publish a limit.
func (c *catalog) outputLimit(model string) uint64 {
	return c.models[model].TopProvider.MaxCompletionTokens
}

// vision reports whether the model is known to accept images. Unlike
// parameters, missing modality metadata is unknown, not support (ADR 0009).
func (c *catalog) vision(model string) bool { return c.models[model].Vision() }

// reasons reports whether the model is known to take a reasoning effort.
func (c *catalog) reasons(model string) bool {
	m := c.models[model]
	return m.SupportedParameters != nil && m.Supports("reasoning")
}

// speed reports the fast routing supported by the selected model, if any.
func (c *catalog) speed(model string) llm.SpeedMode { return c.models[model].Speed }

// options lists the config options for a session's current settings. The
// effort option only exists for models that reason.
func (c *catalog) options(model, effort, mode string) []acp.ConfigOption {
	choices := c.choices
	if len(c.groups) > 0 {
		choices = c.groups
	}
	options := []acp.ConfigOption{{
		ConfigID:     configModel,
		Name:         "Model",
		Category:     acp.CategoryModel,
		Type:         acp.ConfigTypeSelect,
		CurrentValue: model,
		Options:      choices,
	}}
	if c.reasons(model) {
		options = append(options, acp.ConfigOption{
			ConfigID:     configEffort,
			Name:         "Reasoning effort",
			Category:     acp.CategoryThoughtLevel,
			Type:         acp.ConfigTypeSelect,
			CurrentValue: effort,
			Options:      efforts,
		})
	}
	return append(options, acp.ConfigOption{
		ConfigID: configMode, Name: "Mode", Category: "mode", Type: acp.ConfigTypeSelect, CurrentValue: mode,
		Description: "Applies to the next turn, including queued prompts. The current turn keeps its mode.",
		Options:     []acp.ConfigOptionValue{{Value: modeBuild, Name: "Build"}, {Value: modePlan, Name: "Plan"}},
	})
}

func validEffort(effort string) bool {
	return slices.ContainsFunc(efforts, func(v acp.ConfigOptionValue) bool { return v.Value == effort })
}
