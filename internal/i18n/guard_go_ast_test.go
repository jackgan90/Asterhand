package i18n

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"
)

func exprContainsNaturalLiteral(expr ast.Expr) (string, bool) {
	var hit string
	var visit func(ast.Node) bool
	visit = func(n ast.Node) bool {
		if hit != "" || n == nil {
			return false
		}
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "i18n" && (sel.Sel.Name == "T" || sel.Sel.Name == "LocalizeMessage") {
					for i := 2; i < len(call.Args); i++ {
						if comp, ok := call.Args[i].(*ast.CompositeLit); ok {
							for _, elt := range comp.Elts {
								if kv, ok := elt.(*ast.KeyValueExpr); ok {
									ast.Inspect(kv.Value, visit)
								} else {
									ast.Inspect(elt, visit)
								}
							}
						} else {
							ast.Inspect(call.Args[i], visit)
						}
					}
					return false
				}
			}
		}
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		val, err := strconv.Unquote(lit.Value)
		if err != nil {
			return true
		}
		if guardKeyRe.MatchString(val) {
			return true
		}
		if guardCJKRe.MatchString(val) || guardEnglishRe.MatchString(val) {
			hit = val
			return false
		}
		return true
	}
	ast.Inspect(expr, visit)
	return hit, hit != ""
}

func checkSinkArgs(fset *token.FileSet, rel, label string, call *ast.CallExpr, indices []int) []string {
	var errs []string
	if len(indices) == 0 {
		for _, arg := range call.Args {
			if lit, bad := exprContainsNaturalLiteral(arg); bad {
				pos := fset.Position(call.Pos())
				errs = append(errs, fmt.Sprintf("%s:%d: direct UI literal %q in %s", rel, pos.Line, lit, label))
			}
		}
		return errs
	}
	for _, idx := range indices {
		if idx >= 0 && idx < len(call.Args) {
			if lit, bad := exprContainsNaturalLiteral(call.Args[idx]); bad {
				pos := fset.Position(call.Pos())
				errs = append(errs, fmt.Sprintf("%s:%d: direct UI literal %q in %s", rel, pos.Line, lit, label))
			}
		}
	}
	return errs
}

func checkDesktopSinkCall(fset *token.FileSet, rel string, call *ast.CallExpr, sinks []goSinkRule) []string {
	var errs []string
	for _, sink := range sinks {
		switch sink.Kind {
		case "func":
			if ident, ok := call.Fun.(*ast.Ident); ok && ident.Name == sink.Name {
				errs = append(errs, checkSinkArgs(fset, rel, sink.Name, call, sink.ArgIndices)...)
			}
		case "selector":
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != sink.Method {
				continue
			}
			if sink.Receiver != "" {
				ident, ok := sel.X.(*ast.Ident)
				if !ok || ident.Name != sink.Receiver {
					continue
				}
			}
			label := sink.Method
			if sink.Receiver != "" {
				label = sink.Receiver + "." + sink.Method
			}
			errs = append(errs, checkSinkArgs(fset, rel, label, call, sink.ArgIndices)...)
		case "win32_proc":
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Call" {
				continue
			}
			inner, ok := sel.X.(*ast.CallExpr)
			if !ok || len(inner.Args) != 1 {
				continue
			}
			procSel, ok := inner.Fun.(*ast.SelectorExpr)
			if !ok || procSel.Sel.Name != "NewProc" {
				continue
			}
			bl, ok := inner.Args[0].(*ast.BasicLit)
			if !ok || bl.Kind != token.STRING {
				continue
			}
			procName, err := strconv.Unquote(bl.Value)
			if err != nil {
				continue
			}
			for _, candidate := range sink.ProcNames {
				if procName == candidate {
					errs = append(errs, checkSinkArgs(fset, rel, procName, call, sink.ArgIndices)...)
					break
				}
			}
		}
	}
	return errs
}

func collectProtocolNamePositions(rel string, file *ast.File) map[token.Pos]bool {
	protocolNames := map[token.Pos]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if rel == "internal/workspace/descriptor.go" {
			// These are workspace capability IDs on the wire.
			if spec, ok := n.(*ast.ValueSpec); ok && len(spec.Names) == 1 && len(spec.Values) == 1 {
				switch spec.Names[0].Name {
				case "SemanticWebSearch", "SemanticWebFetch":
					protocolNames[spec.Values[0].Pos()] = true
				}
			}
		}
		if rel == "internal/app/automation_schemas.go" {
			if call, ok := n.(*ast.CallExpr); ok && len(call.Args) > 0 {
				if fn, ok := call.Fun.(*ast.Ident); ok && fn.Name == "set" {
					if value, ok := call.Args[0].(*ast.BasicLit); ok {
						protocolNames[value.Pos()] = true
					}
				}
			}
		}
		literal, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if rel == "internal/managementipc/operations.go" {
			// Only the first field of a registry row is a protocol identifier.
			// In particular desktop.* overlaps the desktop catalog namespace.
			if list, ok := literal.Type.(*ast.ArrayType); ok {
				if typ, ok := list.Elt.(*ast.Ident); ok && typ.Name == "Operation" {
					for _, element := range literal.Elts {
						if row, ok := element.(*ast.CompositeLit); ok && len(row.Elts) > 0 {
							protocolNames[row.Elts[0].Pos()] = true
						}
					}
				}
			}
		}
		typ, ok := literal.Type.(*ast.SelectorExpr)
		if !ok || typ.Sel.Name != "Definition" {
			return true
		}
		pkg, ok := typ.X.(*ast.Ident)
		if !ok || pkg.Name != "automation" {
			return true
		}
		for _, element := range literal.Elts {
			pair, ok := element.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := pair.Key.(*ast.Ident)
			if !ok || key.Name != "Name" {
				continue
			}
			if value, ok := pair.Value.(*ast.BasicLit); ok {
				protocolNames[value.Pos()] = true
			}
		}
		return true
	})
	return protocolNames
}

func checkGoFileAST(rel string, src []byte, exemptSymbols map[string]bool, validKeys map[string]bool, sinks []goSinkRule) (errs []string, refs map[string]bool) {
	refs = map[string]bool{}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, rel, src, 0)
	if err != nil {
		return []string{fmt.Sprintf("%s: parse error: %v", rel, err)}, refs
	}
	protocolNames := collectProtocolNamePositions(rel, file)
	checkSubtree := func(node ast.Node, exempted bool) {
		ast.Inspect(node, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.ImportSpec:
				return false
			case *ast.CallExpr:
				errs = append(errs, checkDesktopSinkCall(fset, rel, x, sinks)...)
				checkI18nCallKey(fset, rel, x, validKeys, &errs, refs)
			case *ast.BasicLit:
				if x.Kind != token.STRING {
					return true
				}
				val, err := strconv.Unquote(x.Value)
				if err != nil {
					return true
				}
				if guardKeyRe.MatchString(val) && !protocolNames[x.Pos()] {
					refs[val] = true
					if !validKeys[val] {
						pos := fset.Position(x.Pos())
						errs = append(errs, fmt.Sprintf("%s:%d: unknown i18n key literal %q", rel, pos.Line, val))
					}
				}
				if !exempted && guardCJKRe.MatchString(val) {
					pos := fset.Position(x.Pos())
					errs = append(errs, fmt.Sprintf("%s:%d: unexempted CJK string literal %q", rel, pos.Line, val))
				}
			}
			return true
		})
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			for _, spec := range d.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					exempt := false
					for _, name := range vs.Names {
						if exemptSymbols[name.Name] {
							exempt = true
						}
					}
					checkSubtree(vs, exempt)
				} else {
					checkSubtree(spec, false)
				}
			}
		case *ast.FuncDecl:
			checkSubtree(d, exemptSymbols[d.Name.Name])
		default:
			checkSubtree(d, false)
		}
	}
	return errs, refs
}

func checkI18nCallKey(fset *token.FileSet, rel string, call *ast.CallExpr, validKeys map[string]bool, errs *[]string, refs map[string]bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || pkg.Name != "i18n" {
		return
	}
	keyArgIdx := -1
	switch sel.Sel.Name {
	case "Err", "ErrArgs", "Wrap", "FromKey", "HasKey":
		keyArgIdx = 0
	case "T", "LocalizeMessage":
		keyArgIdx = 1
	}
	if keyArgIdx < 0 || keyArgIdx >= len(call.Args) {
		return
	}
	if bl, ok := call.Args[keyArgIdx].(*ast.BasicLit); ok && bl.Kind == token.STRING {
		val, err := strconv.Unquote(bl.Value)
		if err == nil && val != "" {
			refs[val] = true
			if !validKeys[val] {
				pos := fset.Position(bl.Pos())
				*errs = append(*errs, fmt.Sprintf("%s:%d: unknown key %q in i18n.%s", rel, pos.Line, val, sel.Sel.Name))
			}
		}
	}
}

func TestG4GoSyntheticViolationsDetected(t *testing.T) {
	rules := loadGuardRules(t)
	valid := map[string]bool{"desktop.tray.open_web": true}
	src := []byte(`package sample
func bad() {
	_ = "硬编码中文"
	menuItem(0, 1, 0, "Open Asterhand")
	messageBox.Call(0, ptr("Fatal startup error"), ptr("Asterhand"), 0)
	uiDLL.NewProc("SetWindowTextW").Call(0, ptr("Quick Input"))
}
`)
	errs, _ := checkGoFileAST("internal/desktop/sample.go", src, nil, valid, rules.GoDesktopUISinks)
	if len(errs) < 4 {
		t.Fatalf("expected CJK + 3 desktop UI sink violations, got (%d): %v", len(errs), errs)
	}

	// Registering a new sink rule in go_desktop_ui_sinks immediately expands AST detection without code changes.
	extendedSinks := append([]goSinkRule{}, rules.GoDesktopUISinks...)
	extendedSinks = append(extendedSinks,
		goSinkRule{Kind: "func", Name: "customBanner", ArgIndices: []int{0}},
		goSinkRule{Kind: "selector", Receiver: "toast", Method: "Show", ArgIndices: []int{0}},
	)
	customSrc := []byte(`package sample
func extra() {
	customBanner("Save changes")
	toast.Show("Connection failed")
}
`)
	beforeErrs, _ := checkGoFileAST("internal/desktop/extra.go", customSrc, nil, valid, rules.GoDesktopUISinks)
	if len(beforeErrs) != 0 {
		t.Fatalf("expected unregistered sinks not to match before registration, got: %v", beforeErrs)
	}
	afterErrs, _ := checkGoFileAST("internal/desktop/extra.go", customSrc, nil, valid, extendedSinks)
	if len(afterErrs) != 2 {
		t.Fatalf("expected 2 violations after registering new go_desktop_ui_sinks, got (%d): %v", len(afterErrs), afterErrs)
	}

	// Unknown JS map key literals are also rejected by the Go full-stack scanner.
	refs := map[string]bool{}
	jsErrs := scanJSKeyLiterals("web/sample.mjs", "// 'web.comment.ignored'\nconst keys = {done: 'web.not_a_real_key'};\nt(keys.done);\n", valid, refs)
	if len(jsErrs) != 1 || !strings.Contains(jsErrs[0], "web.not_a_real_key") {
		t.Fatalf("expected unknown JS map key literal error, got: %v", jsErrs)
	}
}

func TestManagementOperationNamesAreProtocolIdentifiers(t *testing.T) {
	src := []byte(`package managementipc
var operations=[]Operation{{"desktop.settings_get","GET","/api/desktop/settings","desktop.missing_key",false}}
var label="desktop.unknown_label"`)
	errs, refs := checkGoFileAST("internal/managementipc/operations.go", src, nil, nil, nil)
	if len(errs) != 2 || refs["desktop.settings_get"] || !refs["desktop.missing_key"] || !refs["desktop.unknown_label"] {
		t.Fatalf("operation and UI key classification: %v %v", errs, refs)
	}
}
