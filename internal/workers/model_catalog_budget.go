package workers

import (
	"encoding/json"
	"strings"

	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
)

const (
	maxModelCatalogJSONBytes = 44 << 10
	maxModelDescBytes        = 240

	modelTruncatedNextStepSuffix = " (Model list truncated to fit response budget.)"
	modelTruncatedWarning        = "Model catalog response was trimmed to fit the 44 KiB payload budget; IDs were not truncated."
	modelDefaultDroppedWarning   = "Default model entry exceeded payload budget and was omitted along with top-level default metadata."
)

func fitModelCatalogBudget(cat HarnessModelCatalog) HarnessModelCatalog {
	out := cloneModelCatalog(cat)
	if out.Models == nil {
		out.Models = []HarnessModelInfo{}
	}
	for i := range out.Models {
		if len(out.Models[i].Description) > maxModelDescBytes {
			out.Models[i].Description = truncateModelCatalogText(out.Models[i].Description, maxModelDescBytes)
		}
	}
	if marshalLen(out) <= maxModelCatalogJSONBytes {
		return out
	}

	// Step 1: drop descriptions while keeping all model entries and dispatchable IDs.
	for i := range out.Models {
		out.Models[i].Description = ""
	}
	if marshalLen(out) <= maxModelCatalogJSONBytes {
		return out
	}

	// Step 2: drop optional aliases while keeping dispatchable IDs intact.
	for i := range out.Models {
		out.Models[i].Aliases = nil
		out.Models[i].ResolvedModel = ""
	}
	if marshalLen(out) <= maxModelCatalogJSONBytes {
		return out
	}

	return pruneModelCatalogToBudget(out)
}

func pruneModelCatalogToBudget(out HarnessModelCatalog) HarnessModelCatalog {
	out.Truncated = true
	if out.NextStep != "" && !strings.HasSuffix(out.NextStep, modelTruncatedNextStepSuffix) {
		out.NextStep += modelTruncatedNextStepSuffix
	}
	ordered := prioritizeModelEntries(out.Models)
	kept := make([]HarnessModelInfo, 0, len(ordered))
	defaultDropped := false
	activeWarn := modelTruncatedWarning

	// Trim independent oversized metadata strings BEFORE testing DefaultModel or candidates
	// so a huge Version (e.g. 44.5 KiB) never crowds out valid models or default metadata.
	out.Message = truncateModelCatalogText(out.Message, 512)
	out.Version = truncateModelCatalogText(out.Version, 128)
	out.NextStep = truncateModelCatalogText(out.NextStep, 512)
	baseShell := out
	baseShell.Models = []HarnessModelInfo{}
	baseShell.Warnings = appendUniqueModelWarning(out.Warnings, activeWarn)
	if marshalLen(baseShell) > maxModelCatalogJSONBytes {
		out = trimOversizedCatalogStrings(out, activeWarn)
		shellAfterTrim := out
		shellAfterTrim.Models = []HarnessModelInfo{}
		shellAfterTrim.Warnings = appendUniqueModelWarning(out.Warnings, activeWarn)
		if marshalLen(shellAfterTrim) > maxModelCatalogJSONBytes {
			if out.DefaultModel != "" || out.DefaultModelSource != "" || out.DefaultReasoningEffort != "" {
				out.DefaultModel = ""
				out.DefaultModelSource = ""
				out.DefaultReasoningEffort = ""
				defaultDropped = true
				activeWarn = modelDefaultDroppedWarning
			}
		}
	}

	for _, item := range ordered {
		if item.IsDefault && defaultDropped {
			continue
		}
		candidate := append(append([]HarnessModelInfo(nil), kept...), item)
		probe := out
		probe.Models = candidate
		probe.Warnings = appendUniqueModelWarning(out.Warnings, activeWarn)
		if marshalLen(probe) <= maxModelCatalogJSONBytes {
			kept = candidate
			continue
		}
		if item.IsDefault {
			defaultDropped = true
			out.DefaultModel = ""
			out.DefaultModelSource = ""
			out.DefaultReasoningEffort = ""
			activeWarn = modelDefaultDroppedWarning
		}
	}

	out.Models = kept
	if defaultDropped {
		out.DefaultModel = ""
		out.DefaultModelSource = ""
		out.DefaultReasoningEffort = ""
		out.Warnings = appendUniqueModelWarning(out.Warnings, modelDefaultDroppedWarning)
	} else {
		out.Warnings = appendUniqueModelWarning(out.Warnings, modelTruncatedWarning)
	}
	return clampCatalogFinalBytes(out)
}

func trimOversizedCatalogStrings(cat HarnessModelCatalog, activeWarn string) HarnessModelCatalog {
	probe := cat
	probe.Models = []HarnessModelInfo{}
	probe.Warnings = appendUniqueModelWarning(probe.Warnings, activeWarn)
	if marshalLen(probe) <= maxModelCatalogJSONBytes {
		return cat
	}
	cat.Message = truncateModelCatalogText(cat.Message, 512)
	cat.Version = truncateModelCatalogText(cat.Version, 128)
	cat.NextStep = truncateModelCatalogText(cat.NextStep, 512)
	probe = cat
	probe.Models = []HarnessModelInfo{}
	probe.Warnings = appendUniqueModelWarning(probe.Warnings, activeWarn)
	if marshalLen(probe) <= maxModelCatalogJSONBytes {
		return cat
	}
	cat.Warnings = nil
	return cat
}

func clampCatalogFinalBytes(cat HarnessModelCatalog) HarnessModelCatalog {
	for len(cat.Models) > 0 && marshalLen(cat) > maxModelCatalogJSONBytes {
		cat.Models = cat.Models[:len(cat.Models)-1]
		cat.Truncated = true
	}
	if marshalLen(cat) <= maxModelCatalogJSONBytes {
		return cat
	}
	cat.Message = truncateModelCatalogText(cat.Message, 256)
	cat.Version = truncateModelCatalogText(cat.Version, 128)
	cat.NextStep = truncateModelCatalogText(cat.NextStep, 256)
	for len(cat.Warnings) > 1 && marshalLen(cat) > maxModelCatalogJSONBytes {
		cat.Warnings = cat.Warnings[:len(cat.Warnings)-1]
	}
	if marshalLen(cat) > maxModelCatalogJSONBytes {
		cat.Warnings = nil
	}
	if marshalLen(cat) > maxModelCatalogJSONBytes {
		cat.DefaultModel = ""
		cat.DefaultModelSource = ""
		cat.DefaultReasoningEffort = ""
	}
	if marshalLen(cat) > maxModelCatalogJSONBytes {
		cat.Message = ""
		cat.NextStep = ""
		cat.Version = ""
	}
	return cat
}

func prioritizeModelEntries(items []HarnessModelInfo) []HarnessModelInfo {
	var def, vis, hid []HarnessModelInfo
	for _, it := range items {
		switch {
		case it.IsDefault:
			def = append(def, it)
		case !it.Hidden:
			vis = append(vis, it)
		default:
			hid = append(hid, it)
		}
	}
	out := make([]HarnessModelInfo, 0, len(items))
	out = append(out, def...)
	out = append(out, vis...)
	out = append(out, hid...)
	return out
}

func marshalLen(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return maxModelCatalogJSONBytes + 1
	}
	return len(b)
}

func appendUniqueModelWarning(list []string, msg string) []string {
	for _, existing := range list {
		if existing == msg {
			return list
		}
	}
	return append(list, msg)
}

func truncateModelCatalogText(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	if max <= 3 {
		return textcodec.ClampUTF8String(s, max)
	}
	return textcodec.ClampUTF8String(s, max-3) + "..."
}
