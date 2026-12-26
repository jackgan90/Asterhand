package automation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/automation/core"
)

type optionalContractArgs struct {
	RequiredMode automation.OptionalString    `json:"mode" enum:"none,worker" description:"Required mode"`
	Limit        automation.OptionalInt       `json:"limit,omitempty,omitzero" description:"Optional limit"`
	AfterSeq     automation.OptionalInt64     `json:"after_seq,omitempty,omitzero"`
	MemoryMode   automation.OptionalString    `json:"memory_mode,omitempty,omitzero" enum:"default,disabled"`
	Flag         automation.Optional[bool]    `json:"flag,omitempty,omitzero"`
	Ratio        automation.Optional[float64] `json:"ratio,omitempty,omitzero"`
}

type customSchemaScalar string

func (customSchemaScalar) AutomationSchema() map[string]any {
	return map[string]any{"type": "string", "format": "custom-scalar"}
}

func TestOptionalPresenceZeroValuesAndMarshaling(t *testing.T) {
	// 1. Missing optional fields -> Set=false; required OptionalString still required.
	if _, err := automation.Decode[optionalContractArgs](json.RawMessage(`{}`)); err == nil {
		t.Fatalf("expected missing required OptionalString to fail")
	} else {
		var ae *automation.Error
		if !errors.As(err, &ae) || ae.Code != core.CodeInvalidParameters || ae.Field != "arguments.mode" {
			t.Fatalf("unexpected error for missing required OptionalString: %v", err)
		}
	}

	gotMissing, err := automation.Decode[optionalContractArgs](json.RawMessage(`{"mode":"none"}`))
	if err != nil {
		t.Fatalf("Decode missing optionals failed: %v", err)
	}
	if !gotMissing.RequiredMode.Set || gotMissing.RequiredMode.Value != "none" {
		t.Fatalf("RequiredMode = %+v", gotMissing.RequiredMode)
	}
	if gotMissing.Limit.Set || gotMissing.AfterSeq.Set || gotMissing.MemoryMode.Set || gotMissing.Flag.Set || gotMissing.Ratio.Set {
		t.Fatalf("expected omitted optional fields to have Set=false, got %+v", gotMissing)
	}
	marshaledMissing, err := json.Marshal(gotMissing)
	if err != nil {
		t.Fatal(err)
	}
	if string(marshaledMissing) != `{"mode":"none"}` {
		t.Fatalf("omitted Optional[T] fields should be omitted when marshaling, got %s", marshaledMissing)
	}

	// 2. Explicit zero values (0, "", false, 0.0) -> Set=true with zero Value, preserved on Marshal.
	gotZero, err := automation.Decode[optionalContractArgs](json.RawMessage(`{"mode":"","limit":0,"after_seq":0,"memory_mode":"","flag":false,"ratio":0}`))
	if err != nil {
		t.Fatalf("Decode explicit zero values failed: %v", err)
	}
	if !gotZero.RequiredMode.Set || gotZero.RequiredMode.Value != "" {
		t.Fatalf("RequiredMode = %+v", gotZero.RequiredMode)
	}
	if !gotZero.Limit.Set || gotZero.Limit.Value != 0 {
		t.Fatalf("Limit = %+v", gotZero.Limit)
	}
	if !gotZero.AfterSeq.Set || gotZero.AfterSeq.Value != 0 {
		t.Fatalf("AfterSeq = %+v", gotZero.AfterSeq)
	}
	if !gotZero.MemoryMode.Set || gotZero.MemoryMode.Value != "" {
		t.Fatalf("MemoryMode = %+v", gotZero.MemoryMode)
	}
	if !gotZero.Flag.Set || gotZero.Flag.Value != false {
		t.Fatalf("Flag = %+v", gotZero.Flag)
	}
	if !gotZero.Ratio.Set || gotZero.Ratio.Value != 0 {
		t.Fatalf("Ratio = %+v", gotZero.Ratio)
	}
	marshaledZero, err := json.Marshal(gotZero)
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip map[string]any
	if err := json.Unmarshal(marshaledZero, &roundTrip); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"mode", "limit", "after_seq", "memory_mode", "flag", "ratio"} {
		if _, exists := roundTrip[key]; !exists {
			t.Fatalf("explicit zero field %q disappeared after Marshal: %s", key, marshaledZero)
		}
	}

	// Constructors keep backward-compatible behavior.
	if v := automation.Int(0); !v.Set || v.Value != 0 || v.IsZero() {
		t.Fatalf("Int(0) = %+v", v)
	}
	if v := automation.Int64(-1); !v.Set || v.Value != -1 || v.IsZero() {
		t.Fatalf("Int64(-1) = %+v", v)
	}
	if v := automation.String(""); !v.Set || v.Value != "" || v.IsZero() {
		t.Fatalf("String(\"\") = %+v", v)
	}
}

func TestOptionalRejectsNullAndWrongTypes(t *testing.T) {
	// 3. Explicit null -> invalid_parameters via both Decode and direct UnmarshalJSON.
	nullCases := []struct {
		payload string
		field   string
	}{
		{`{"mode":null}`, "arguments.mode"},
		{`{"mode":"none","limit":null}`, "arguments.limit"},
		{`{"mode":"none","after_seq":null}`, "arguments.after_seq"},
		{`{"mode":"none","memory_mode":null}`, "arguments.memory_mode"},
		{`{"mode":"none","flag":null}`, "arguments.flag"},
		{`{"mode":"none","ratio":null}`, "arguments.ratio"},
	}
	for _, tc := range nullCases {
		_, err := automation.Decode[optionalContractArgs](json.RawMessage(tc.payload))
		var ae *automation.Error
		if !errors.As(err, &ae) || ae.Code != core.CodeInvalidParameters || ae.Field != tc.field {
			t.Fatalf("Decode(%s): expected invalid_parameters on %s, got %v", tc.payload, tc.field, err)
		}
	}
	var oi automation.OptionalInt
	if err := json.Unmarshal([]byte("null"), &oi); err == nil {
		t.Fatalf("OptionalInt accepted null")
	} else if ae := automation.PublicError(err); ae.Code != core.CodeInvalidParameters || ae.Message != "Value cannot be null" {
		t.Fatalf("OptionalInt null error = %+v", ae)
	}
	var oi64 automation.OptionalInt64
	if err := json.Unmarshal([]byte("null"), &oi64); err == nil {
		t.Fatalf("OptionalInt64 accepted null")
	} else if ae := automation.PublicError(err); ae.Code != core.CodeInvalidParameters || ae.Message != "Value cannot be null" {
		t.Fatalf("OptionalInt64 null error = %+v", ae)
	}
	var osVal automation.OptionalString
	if err := json.Unmarshal([]byte("null"), &osVal); err == nil {
		t.Fatalf("OptionalString accepted null")
	} else if ae := automation.PublicError(err); ae.Code != core.CodeInvalidParameters || ae.Message != "Value cannot be null" {
		t.Fatalf("OptionalString null error = %+v", ae)
	}

	// 4. Wrong value types -> invalid_parameters via Decode and direct UnmarshalJSON.
	wrongTypePayloads := []string{
		`{"mode":123}`,
		`{"mode":"none","limit":"10"}`,
		`{"mode":"none","limit":1.5}`,
		`{"mode":"none","limit":true}`,
		`{"mode":"none","after_seq":"42"}`,
		`{"mode":"none","memory_mode":42}`,
		`{"mode":"none","memory_mode":{}}`,
		`{"mode":"none","flag":"true"}`,
		`{"mode":"none","ratio":"3.14"}`,
	}
	for _, payload := range wrongTypePayloads {
		_, err := automation.Decode[optionalContractArgs](json.RawMessage(payload))
		var ae *automation.Error
		if !errors.As(err, &ae) || ae.Code != core.CodeInvalidParameters {
			t.Fatalf("Decode(%s): expected invalid_parameters, got %v", payload, err)
		}
	}

	if err := json.Unmarshal([]byte(`"not-int"`), &oi); err == nil {
		t.Fatalf("OptionalInt accepted string")
	} else if ae := automation.PublicError(err); ae.Code != core.CodeInvalidParameters || ae.Message != "Expected an integer" {
		t.Fatalf("OptionalInt wrong type error = %+v", ae)
	}
	if err := json.Unmarshal([]byte(`"not-int64"`), &oi64); err == nil {
		t.Fatalf("OptionalInt64 accepted string")
	} else if ae := automation.PublicError(err); ae.Code != core.CodeInvalidParameters || ae.Message != "Expected an integer" {
		t.Fatalf("OptionalInt64 wrong type error = %+v", ae)
	}
	if err := json.Unmarshal([]byte(`123`), &osVal); err == nil {
		t.Fatalf("OptionalString accepted integer")
	} else if ae := automation.PublicError(err); ae.Code != core.CodeInvalidParameters || ae.Message != "Expected a string" {
		t.Fatalf("OptionalString wrong type error = %+v", ae)
	}

	// Nested struct inside Optional[T] still validates required/unknown fields.
	type nested struct {
		Name string `json:"name"`
	}
	type wrapper struct {
		Child automation.Optional[nested] `json:"child,omitempty,omitzero"`
	}
	if _, err := automation.Decode[wrapper](json.RawMessage(`{"child":{}}`)); err == nil {
		t.Fatalf("expected missing required nested field inside Optional[struct] to fail")
	}
	if _, err := automation.Decode[wrapper](json.RawMessage(`{"child":{"name":"ok","extra":1}}`)); err == nil {
		t.Fatalf("expected unknown field inside Optional[struct] to fail")
	}
	if w, err := automation.Decode[wrapper](json.RawMessage(`{"child":{"name":"ok"}}`)); err != nil || !w.Child.Set || w.Child.Value.Name != "ok" {
		t.Fatalf("expected valid Optional[struct], got %+v %v", w, err)
	}
}

func assertOptionalArgsSchema(t *testing.T, schema map[string]any) {
	t.Helper()
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("schema missing properties: %+v", schema)
	}
	wantTypes := map[string]string{
		"mode":        "string",
		"limit":       "integer",
		"after_seq":   "integer",
		"memory_mode": "string",
		"flag":        "boolean",
		"ratio":       "number",
	}
	for field, wantType := range wantTypes {
		prop, ok := props[field].(map[string]any)
		if !ok {
			t.Fatalf("missing schema property %q: %+v", field, props)
		}
		if prop["type"] != wantType {
			t.Fatalf("field %q schema type = %v, want %q (full=%+v)", field, prop["type"], wantType, prop)
		}
		if _, hasProps := prop["properties"]; hasProps {
			t.Fatalf("field %q leaked Optional struct properties: %+v", field, prop)
		}
	}
	modeProp := props["mode"].(map[string]any)
	if modeProp["description"] != "Required mode" {
		t.Fatalf("mode description lost: %+v", modeProp)
	}
	switch req := schema["required"].(type) {
	case []string:
		if !reflect.DeepEqual(req, []string{"mode"}) {
			t.Fatalf("required = %v, want [mode]", req)
		}
	case []any:
		if !reflect.DeepEqual(req, []any{"mode"}) {
			t.Fatalf("required = %v, want [mode]", req)
		}
	default:
		t.Fatalf("unexpected required type %T: %v", schema["required"], schema["required"])
	}
}

func TestOptionalSchemaAcrossSchemaCLIAndMCP(t *testing.T) {
	// 5a. Direct Schema[T]() preserves primitive schemas, custom SchemaProvider, HotkeyCheck tags, and SettingsPatch rules.
	assertOptionalArgsSchema(t, automation.Schema[optionalContractArgs]())

	hotkeySchema := automation.Schema[automation.HotkeyCheck]()
	actionProp := hotkeySchema["properties"].(map[string]any)["action"].(map[string]any)
	if actionProp["type"] != "string" || !reflect.DeepEqual(actionProp["enum"], []string{"quick_input", "capture"}) {
		t.Fatalf("unexpected HotkeyCheck.action schema: %+v", actionProp)
	}

	customSchema := automation.Schema[struct {
		Val customSchemaScalar `json:"val"`
	}]()
	valProp := customSchema["properties"].(map[string]any)["val"].(map[string]any)
	if valProp["type"] != "string" || valProp["format"] != "custom-scalar" {
		t.Fatalf("unexpected custom SchemaProvider schema: %+v", valProp)
	}

	patchSchema := automation.Schema[automation.SettingsPatch]()
	if _, hasIf := patchSchema["if"]; !hasIf {
		t.Fatalf("SettingsPatch lost conditional schema rule: %+v", patchSchema)
	}
	if _, err := automation.Decode[automation.SettingsPatch](json.RawMessage(`{"settings":"capture","expected_revision":"rev1","enabled":null}`)); err == nil {
		t.Fatalf("SettingsPatch capture rule should still reject null enabled")
	}

	// Register an operation using optionalContractArgs to verify CLI help/schema and MCP discovery.
	r := automation.NewRegistry("node", "inst", nil)
	automation.Register(r, automation.Definition{
		Name:        "optional_contract_op",
		Description: "Contract check for Optional[T] schema",
		Role:        "read",
		Toolset:     automation.ToolsetGeneral,
	}, nil, nil, func(context.Context, automation.Call, optionalContractArgs) (automation.Outcome, error) {
		return automation.Outcome{}, nil
	})
	defs := r.Definitions(automation.Principal{Roles: []string{"read"}})

	// 5b. CLI schema & help output primitive JSON Schema types.
	var cliOut bytes.Buffer
	if err := automation.RunCLI(t.Context(), []string{"schema", "optional_contract_op"}, nil, &cliOut, io.Discard, defs); err != nil {
		t.Fatalf("RunCLI schema failed: %v", err)
	}
	var cliDef struct {
		Name   string         `json:"name"`
		Schema map[string]any `json:"input_schema"`
	}
	if err := json.Unmarshal(cliOut.Bytes(), &cliDef); err != nil {
		t.Fatalf("invalid CLI schema JSON: %v\n%s", err, cliOut.String())
	}
	assertOptionalArgsSchema(t, cliDef.Schema)

	cliOut.Reset()
	if err := automation.RunCLI(t.Context(), []string{"help"}, nil, &cliOut, io.Discard, defs); err != nil {
		t.Fatalf("RunCLI help failed: %v", err)
	}
	var helpPayload struct {
		Operations []struct {
			Name   string         `json:"name"`
			Schema map[string]any `json:"input_schema"`
		} `json:"operations"`
	}
	if err := json.Unmarshal(cliOut.Bytes(), &helpPayload); err != nil || len(helpPayload.Operations) != 1 {
		t.Fatalf("invalid CLI help JSON: err=%v body=%s", err, cliOut.String())
	}
	assertOptionalArgsSchema(t, helpPayload.Operations[0].Schema)

	// 5c. MCP tools/list discovery exposes primitive JSON Schema types.
	p := automation.Principal{ID: "local", Roles: []string{"read"}, Toolsets: map[string]bool{automation.ToolsetGeneral: true}}
	host := automation.NewMCPHost(fakeMCPCaller{}, p, defs)
	ctx, session, _ := connectTestMCPHost(t, host, "optional-schema-client", 5*time.Second, 0)
	listed, err := session.ListTools(ctx, nil)
	if err != nil || len(listed.Tools) != 1 {
		t.Fatalf("ListTools = %+v, %v", listed, err)
	}
	rawSchema, err := json.Marshal(listed.Tools[0].InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var mcpSchema map[string]any
	if err := json.Unmarshal(rawSchema, &mcpSchema); err != nil {
		t.Fatal(err)
	}
	assertOptionalArgsSchema(t, mcpSchema)
}
