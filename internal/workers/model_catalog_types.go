package workers

import (
	"context"
	"time"
)

type ModelProbeSpec struct {
	Executable    string
	IncludeHidden bool
	AdmitResume   func(proc workerProcess, resume func() error) error
}

type HarnessModelsQuery struct {
	HarnessID     string
	Refresh       bool
	IncludeHidden bool
}

type HarnessModelInfo struct {
	ID                        string   `json:"id"`
	Aliases                   []string `json:"aliases,omitempty"`
	ResolvedModel             string   `json:"resolved_model,omitempty"`
	DisplayName               string   `json:"display_name,omitempty"`
	Description               string   `json:"description,omitempty"`
	IsDefault                 bool     `json:"is_default,omitempty"`
	IsDefaultAlias            bool     `json:"is_default_alias,omitempty"`
	Hidden                    bool     `json:"hidden,omitempty"`
	ReasoningEffortsKnown     bool     `json:"reasoning_efforts_known,omitempty"`
	DefaultReasoningEffort    string   `json:"default_reasoning_effort,omitempty"`
	SupportedReasoningEfforts []string `json:"supported_reasoning_efforts,omitempty"`
	SupportedServiceTiers     []string `json:"supported_service_tiers,omitempty"`
	DefaultServiceTier        string   `json:"default_service_tier,omitempty"`
}

type HarnessModelCatalog struct {
	HarnessID              string             `json:"harness_id"`
	Version                string             `json:"version,omitempty"`
	Status                 string             `json:"status"`
	Message                string             `json:"message,omitempty"`
	Source                 string             `json:"source"`
	Cached                 bool               `json:"cached"`
	CheckedAt              time.Time          `json:"checked_at"`
	AgeSeconds             int                `json:"age_seconds"`
	DefaultModel           string             `json:"default_model,omitempty"`
	DefaultModelSource     string             `json:"default_model_source,omitempty"`
	DefaultReasoningEffort string             `json:"default_reasoning_effort,omitempty"`
	MayBeIncomplete        bool               `json:"may_be_incomplete"`
	UpstreamTruncated      bool               `json:"upstream_truncated,omitempty"`
	Truncated              bool               `json:"truncated,omitempty"`
	TotalModels            int                `json:"total_models,omitempty"`
	Models                 []HarnessModelInfo `json:"models"`
	Warnings               []string           `json:"warnings,omitempty"`
	NextStep               string             `json:"next_step"`
}

// ModelCatalogAdapter is optionally implemented by adapters that support
// read-only, isolated discovery of native models for the current host login.
type ModelCatalogAdapter interface {
	ProbeModels(ctx context.Context, spec ModelProbeSpec) (HarnessModelCatalog, error)
}
