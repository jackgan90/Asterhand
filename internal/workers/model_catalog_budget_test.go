package workers

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestFitModelCatalogBudgetNeverTruncatesIDsAndClearsOversizedDefault(t *testing.T) {
	hugeID := "huge-default-" + strings.Repeat("x", maxModelCatalogJSONBytes+1024)
	cat := HarnessModelCatalog{
		HarnessID:              harnesses.HarnessCodex,
		Status:                 "ready",
		DefaultModel:           hugeID,
		DefaultModelSource:     "catalog_default",
		DefaultReasoningEffort: "high",
		Models: []HarnessModelInfo{
			{ID: hugeID, IsDefault: true, Description: "oversized default"},
			{ID: "gpt-safe-1", Description: strings.Repeat("d", 100)},
			{ID: "gpt-safe-2", Hidden: true},
		},
		NextStep: "Use listed id.",
	}
	trimmed := fitModelCatalogBudget(cat)
	b, _ := json.Marshal(trimmed)
	if len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("trimmed catalog still exceeds 44 KiB: %d", len(b))
	}
	if !trimmed.Truncated {
		t.Fatal("expected Truncated=true")
	}
	if trimmed.DefaultModel != "" || trimmed.DefaultModelSource != "" || trimmed.DefaultReasoningEffort != "" {
		t.Fatalf("expected top-level default metadata cleared when oversized default entry is dropped: %+v", trimmed)
	}
	for _, m := range trimmed.Models {
		if m.ID != "gpt-safe-1" && m.ID != "gpt-safe-2" {
			t.Fatalf("unexpected or truncated id kept: %q", m.ID)
		}
	}
}

func TestFitModelCatalogBudgetExactBoundsAndOversizedDefault(t *testing.T) {
	// 1. Oversized top-level DefaultModel string + oversized default item must NOT wipe normal models.
	models := []HarnessModelInfo{
		{ID: "huge-default-id-" + strings.Repeat("d", 46000), IsDefault: true},
		{ID: "gpt-visible-ok", DisplayName: "Visible OK"},
		{ID: "gpt-hidden-ok", Hidden: true},
	}
	fitted := fitModelCatalogBudget(HarnessModelCatalog{
		HarnessID:              harnesses.HarnessCodex,
		Status:                 "ready",
		DefaultModel:           "huge-default-id-" + strings.Repeat("d", 46000),
		DefaultModelSource:     "catalog_default",
		DefaultReasoningEffort: "high",
		NextStep:               "Use listed ids.",
		Models:                 models,
	})
	if b, _ := json.Marshal(fitted); len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("fitted oversized catalog exceeded 44 KiB: %d", len(b))
	}
	if fitted.DefaultModel != "" || !fitted.Truncated {
		t.Fatalf("expected oversized default cleared cleanly, got %+v", fitted)
	}
	if len(fitted.Models) != 2 || fitted.Models[0].ID != "gpt-visible-ok" {
		t.Fatalf("expected normal non-default models preserved, got %+v", fitted.Models)
	}

	// 1b. 24,000-byte default ID appearing in both DefaultModel and item.ID (sum > 44 KiB) must drop BOTH cleanly
	//     for three-way consistency (DefaultModel=="", no item with IsDefault:true, and DefaultModelDropped warning).
	def24K := "def-24k-" + strings.Repeat("d", 24000)
	consCat := fitModelCatalogBudget(HarnessModelCatalog{
		HarnessID:              harnesses.HarnessCodex,
		Status:                 "ready",
		DefaultModel:           def24K,
		DefaultModelSource:     "catalog_default",
		DefaultReasoningEffort: "high",
		NextStep:               "Choose model id.",
		Models: []HarnessModelInfo{
			{ID: def24K, IsDefault: true},
			{ID: "small-visible-model"},
		},
	})
	if b, _ := json.Marshal(consCat); len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("24K catalog exceeded 44 KiB: %d", len(b))
	}
	if consCat.DefaultModel != "" {
		t.Fatalf("expected DefaultModel cleared, got len=%d", len(consCat.DefaultModel))
	}
	for _, m := range consCat.Models {
		if m.IsDefault {
			t.Fatalf("expected NO item with is_default=true when top-level default_model was omitted, got %+v", m)
		}
	}
	if len(consCat.Models) != 1 || consCat.Models[0].ID != "small-visible-model" {
		t.Fatalf("expected small-visible-model kept cleanly, got %+v", consCat.Models)
	}

	// 1d. 50,000-byte unrelated Version string with short DefaultModel ("gpt-6.2-sol") must trim Version
	//     and KEEP both DefaultModel and the IsDefault item intact.
	verCat := fitModelCatalogBudget(HarnessModelCatalog{
		HarnessID:              harnesses.HarnessCodex,
		Status:                 "ready",
		Version:                strings.Repeat("v", 50000),
		DefaultModel:           "gpt-6.2-sol",
		DefaultModelSource:     "catalog_default",
		DefaultReasoningEffort: "high",
		NextStep:               "Choose model id.",
		Models: []HarnessModelInfo{
			{ID: "gpt-6.2-sol", IsDefault: true},
			{ID: "gpt-other"},
		},
	})
	if b, _ := json.Marshal(verCat); len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("50K version catalog exceeded 44 KiB: %d", len(b))
	}
	if verCat.DefaultModel != "gpt-6.2-sol" || len(verCat.Models) != 2 || !verCat.Models[0].IsDefault {
		t.Fatalf("oversized version wrongly wiped valid default_model/default item: %+v", verCat)
	}

	// 1e. 44,500-byte Version (shell fits under 45,056) + 1,024-byte default display_name must trim Version first
	//     and preserve BOTH default_model and the default item!
	ver44K := fitModelCatalogBudget(HarnessModelCatalog{
		HarnessID:              harnesses.HarnessCodex,
		Status:                 "ready",
		Version:                strings.Repeat("v", 44500),
		DefaultModel:           "gpt-6.2-sol",
		DefaultModelSource:     "catalog_default",
		DefaultReasoningEffort: "high",
		NextStep:               "Choose model id.",
		Models: []HarnessModelInfo{
			{ID: "gpt-6.2-sol", DisplayName: strings.Repeat("N", 1024), IsDefault: true},
			{ID: "gpt-other"},
		},
	})
	if b, _ := json.Marshal(ver44K); len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("44.5K version catalog exceeded 44 KiB: %d", len(b))
	}
	if ver44K.DefaultModel != "gpt-6.2-sol" || len(ver44K.Models) != 2 || !ver44K.Models[0].IsDefault {
		t.Fatalf("44.5K version wrongly wiped valid default_model/default item: %+v", ver44K)
	}

	// 1c. truncateModelCatalogText must strictly stay <= max bytes for both ASCII and multi-byte UTF-8.
	ascii241 := strings.Repeat("a", 241)
	if out := truncateModelCatalogText(ascii241, maxModelDescBytes); len(out) > maxModelDescBytes || !strings.HasSuffix(out, "...") {
		t.Fatalf("ASCII truncateModelCatalogText exceeded %d bytes: len=%d out=%q", maxModelDescBytes, len(out), out)
	}
	utf8Over := strings.Repeat("你", 100)
	if out := truncateModelCatalogText(utf8Over, maxModelDescBytes); len(out) > maxModelDescBytes || !strings.HasSuffix(out, "...") {
		t.Fatalf("UTF-8 truncateModelCatalogText exceeded %d bytes: len=%d", maxModelDescBytes, len(out))
	}

	// 2. Many normal models pushing right against 44 KiB boundary must never exceed 44 KiB even with NextStep suffix.
	many := make([]HarnessModelInfo, 0, 1200)
	for i := 0; i < 1200; i++ {
		many = append(many, HarnessModelInfo{ID: fmt.Sprintf("model-%04d-%s", i, strings.Repeat("x", 30)), IsDefault: i == 0})
	}
	exact := fitModelCatalogBudget(HarnessModelCatalog{
		HarnessID:    harnesses.HarnessCodex,
		Status:       "ready",
		DefaultModel: many[0].ID,
		NextStep:     "Choose model id.",
		Models:       many,
	})
	if b, _ := json.Marshal(exact); len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("expected hard <= 44 KiB ceiling, got %d", len(b))
	}
	if !exact.Truncated || len(exact.Models) == 0 {
		t.Fatalf("expected truncated non-empty fit, got truncated=%v len=%d", exact.Truncated, len(exact.Models))
	}

	// 3. Huge login_required message must also be bounded within 44 KiB.
	loginCat := fitModelCatalogBudget(HarnessModelCatalog{
		HarnessID: harnesses.HarnessClaudeCode,
		Status:    "login_required",
		Message:   strings.Repeat("auth-error-", 6000),
	})
	if b, _ := json.Marshal(loginCat); len(b) > maxModelCatalogJSONBytes {
		t.Fatalf("login_required exceeded 44 KiB ceiling: %d", len(b))
	}
}
