package app

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestDesktopOpenSchema(t *testing.T) {
	def, ok := staticAutomationDefinition("desktop_open")
	if !ok {
		t.Fatal("missing desktop_open")
	}
	var schema struct {
		Required   []string
		Properties map[string]struct{ Enum []string }
	}
	if err := json.Unmarshal(compactResult(def.Schema), &schema); err != nil {
		t.Fatal(err)
	}
	slices.Sort(schema.Required)
	views := schema.Properties["view"].Enum
	slices.Sort(views)
	if !slices.Equal(schema.Required, []string{"command_id", "view"}) ||
		!slices.Equal(views, []string{"logs", "settings"}) || len(schema.Properties) != 2 {
		t.Fatalf("unexpected desktop_open schema: %+v", def.Schema)
	}
}
