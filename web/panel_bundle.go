package web

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// DesktopPanelHTML returns the self-contained MCP App HTML document for a
// supported desktop host. Unknown hosts return "".
func DesktopPanelHTML(callerID string) string {
	switch callerID {
	case "codex":
		return desktopPanelMCPHTML()
	default:
		return ""
	}
}

var desktopPanelMCPHTML = sync.OnceValue(func() string {
	html, err := buildDesktopPanelHTML(Files, "desktop-panel.html", []string{"markdown.css", "desktop-panel.css"}, "desktop-panel-mcp-entry.mjs")
	if err != nil {
		panic(err) // static embedded manifest, checked in TestDesktopPanelHTML
	}
	return html
})

var (
	reNamedImport       = regexp.MustCompile(`(?m)^import[\t ]*\{([^}]*)\}[\t ]*from[\t ]*["']([^"'\n]+)["'][\t ]*;?[\t ]*\r?$`)
	reLocalExportList   = regexp.MustCompile(`(?m)^export[\t ]*\{([^}]*)\}[\t ]*;?[\t ]*\r?$`)
	reExportDestruct    = regexp.MustCompile(`(?m)^export[\t ]+const[\t ]*\{([^}]*)\}[\t ]*=`)
	reExportConst       = regexp.MustCompile(`(?m)^export[\t ]+const[\t ]+([A-Za-z_$][A-Za-z0-9_$]*)[\t ]*=`)
	reExportFunc        = regexp.MustCompile(`(?m)^export[\t ]+(async[\t ]+)?function[\t ]+([A-Za-z_$][A-Za-z0-9_$]*)[\t ]*\(`)
	reRemainingESM      = regexp.MustCompile(`(?m)^(?:import|export)\b.*$`)
	reDynamicImport     = regexp.MustCompile(`\bimport\s*\(`)
	reIdent             = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)
	reBlockComment      = regexp.MustCompile(`(?s)/\*.*?\*/`)
	reLineComment       = regexp.MustCompile(`(?m)//.*$`)
)

type moduleImport struct {
	dep   string
	names []string
}

type bundledModule struct {
	id      string
	deps    []string
	imports []moduleImport
	body    string
	exports map[string]string // exportedName -> localName
}

func buildDesktopPanelHTML(fsys fs.ReadFileFS, htmlName string, cssFiles []string, entryModule string) (string, error) {
	tmpl, err := fs.ReadFile(fsys, htmlName)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", htmlName, err)
	}
	var styles strings.Builder
	for i, name := range cssFiles {
		css, err := fs.ReadFile(fsys, name)
		if err != nil {
			return "", fmt.Errorf("read %s: %w", name, err)
		}
		if i > 0 {
			styles.WriteByte('\n')
		}
		styles.Write(css)
	}
	script, err := bundleESModules(fsys, entryModule)
	if err != nil {
		return "", err
	}
	return strings.NewReplacer(
		"<!--styles-->", styles.String(),
		"<!--app-->", script,
	).Replace(string(tmpl)), nil
}

// bundleESModules walks static relative named imports from entryModule and wraps
// each ES module in its own isolated function scope so private top-level
// identifiers cannot collide across bundled files. Only the repository's safe
// immutable ESM subset is accepted; unsupported syntax fails loudly.
func bundleESModules(fsys fs.ReadFileFS, entryModule string) (string, error) {
	state := map[string]int{} // 0=unvisited, 1=visiting, 2=done
	modules := map[string]bundledModule{}
	var ordered []bundledModule

	var visit func(name string) error
	visit = func(name string) error {
		switch state[name] {
		case 2:
			return nil
		case 1:
			return fmt.Errorf("module import cycle involving %s", name)
		}
		state[name] = 1
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("read module %s: %w", name, err)
		}
		mod, err := transformESModule(name, string(raw))
		if err != nil {
			return err
		}
		for _, dep := range mod.deps {
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[name] = 2
		modules[name] = mod
		ordered = append(ordered, mod)
		return nil
	}
	if err := visit(entryModule); err != nil {
		return "", err
	}
	for _, mod := range ordered {
		for _, imp := range mod.imports {
			target := modules[imp.dep]
			for _, sym := range imp.names {
				if _, ok := target.exports[sym]; !ok {
					return "", fmt.Errorf("%s: imported symbol %q is not exported by %s", mod.id, sym, target.id)
				}
			}
		}
	}

	var out strings.Builder
	out.WriteString("(() => {\nconst __mods = Object.create(null);\nconst __req = id => {\n  if (!(id in __mods)) throw new Error(\"Missing bundled module: \" + id);\n  return __mods[id];\n};\n")
	for _, mod := range ordered {
		fmt.Fprintf(&out, "__mods[%q] = (() => {\n", mod.id)
		out.WriteString(strings.ReplaceAll(mod.body, "</script", "<\\/script"))
		out.WriteString("\nreturn {")
		keys := make([]string, 0, len(mod.exports))
		for k := range mod.exports {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for i, k := range keys {
			if i > 0 {
				out.WriteString(", ")
			}
			local := mod.exports[k]
			if k == local {
				out.WriteString(k)
			} else {
				fmt.Fprintf(&out, "%s: %s", k, local)
			}
		}
		out.WriteString("};\n})();\n")
	}
	out.WriteString("})();\n")
	return out.String(), nil
}

func transformESModule(name, src string) (bundledModule, error) {
	mod := bundledModule{
		id:      "./" + name,
		exports: map[string]string{},
	}
	var parseErr error

	body := reNamedImport.ReplaceAllStringFunc(src, func(match string) string {
		if parseErr != nil {
			return match
		}
		sub := reNamedImport.FindStringSubmatch(match)
		specList, target := sub[1], sub[2]
		if !strings.HasPrefix(target, "./") || strings.Contains(target, "..") {
			parseErr = fmt.Errorf("%s: unsupported import target %q", name, target)
			return match
		}
		dep := path.Clean(strings.TrimPrefix(target, "./"))
		if !slices.Contains(mod.deps, dep) {
			mod.deps = append(mod.deps, dep)
		}
		bindings, importedNames, err := rewriteImportBindings(name, specList)
		if err != nil {
			parseErr = err
			return match
		}
		mod.imports = append(mod.imports, moduleImport{dep: dep, names: importedNames})
		return fmt.Sprintf("const {%s} = __req(%q);", strings.Join(bindings, ", "), "./"+dep)
	})
	if parseErr != nil {
		return bundledModule{}, parseErr
	}

	body = reLocalExportList.ReplaceAllStringFunc(body, func(match string) string {
		if parseErr != nil {
			return match
		}
		sub := reLocalExportList.FindStringSubmatch(match)
		if err := recordExportList(name, sub[1], mod.exports); err != nil {
			parseErr = err
		}
		return ""
	})
	if parseErr != nil {
		return bundledModule{}, parseErr
	}

	body = reExportDestruct.ReplaceAllStringFunc(body, func(match string) string {
		if parseErr != nil {
			return match
		}
		sub := reExportDestruct.FindStringSubmatch(match)
		if err := recordDestructuredExports(name, sub[1], mod.exports); err != nil {
			parseErr = err
			return match
		}
		return strings.TrimPrefix(match, "export")
	})
	if parseErr != nil {
		return bundledModule{}, parseErr
	}

	for _, idx := range reExportConst.FindAllStringSubmatchIndex(body, -1) {
		if hasTopLevelCommaInDecl(body[idx[1]:]) {
			return bundledModule{}, fmt.Errorf("%s: multiple declarators in a single export const statement are not supported", name)
		}
	}
	body = reExportConst.ReplaceAllStringFunc(body, func(match string) string {
		sub := reExportConst.FindStringSubmatch(match)
		mod.exports[sub[1]] = sub[1]
		return strings.TrimPrefix(match, "export")
	})

	body = reExportFunc.ReplaceAllStringFunc(body, func(match string) string {
		sub := reExportFunc.FindStringSubmatch(match)
		mod.exports[sub[2]] = sub[2]
		return strings.TrimPrefix(match, "export")
	})

	if bad := reRemainingESM.FindString(body); bad != "" {
		return bundledModule{}, fmt.Errorf("%s: unsupported ESM syntax in panel bundle: %s", name, strings.TrimSpace(bad))
	}
	codeNoComments := reLineComment.ReplaceAllString(reBlockComment.ReplaceAllString(body, ""), "")
	if reDynamicImport.MatchString(codeNoComments) {
		return bundledModule{}, fmt.Errorf("%s: dynamic import() is not supported in panel bundle", name)
	}
	mod.body = body
	return mod, nil
}

func rewriteImportBindings(file, raw string) ([]string, []string, error) {
	cleaned := reLineComment.ReplaceAllString(reBlockComment.ReplaceAllString(raw, ""), "")
	var out, names []string
	for _, part := range strings.Split(cleaned, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		fields := strings.Fields(part)
		switch {
		case len(fields) == 1 && reIdent.MatchString(fields[0]):
			out = append(out, fields[0])
			names = append(names, fields[0])
		case len(fields) == 3 && fields[1] == "as" && reIdent.MatchString(fields[0]) && reIdent.MatchString(fields[2]):
			out = append(out, fields[0]+": "+fields[2])
			names = append(names, fields[0])
		default:
			return nil, nil, fmt.Errorf("%s: unsupported import binding %q", file, part)
		}
	}
	return out, names, nil
}

// hasTopLevelCommaInDecl checks whether the initializer tail following
// "export const <ident> =" contains a comma at nesting depth 0 before the
// statement ends (";" or newline at depth 0), which indicates unsupported
// multi-declarator syntax such as "export const a = 1, b = 2;".
func hasTopLevelCommaInDecl(tail string) bool {
	depth := 0
	var quote byte
	inLineComment, inBlockComment := false, false
	for i := 0; i < len(tail); i++ {
		ch := tail[i]
		if inLineComment {
			if ch == '\n' {
				inLineComment = false
				if depth == 0 {
					return false
				}
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < len(tail) && tail[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if quote != 0 {
			if ch == '\\' {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '/' && i+1 < len(tail) {
			if tail[i+1] == '/' {
				inLineComment = true
				i++
				continue
			}
			if tail[i+1] == '*' {
				inBlockComment = true
				i++
				continue
			}
		}
		switch ch {
		case '\'', '"', '`':
			quote = ch
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				return true
			}
		case ';', '\n':
			if depth == 0 {
				return false
			}
		}
	}
	return false
}

func recordExportList(file, raw string, dst map[string]string) error {
	cleaned := reLineComment.ReplaceAllString(reBlockComment.ReplaceAllString(raw, ""), "")
	for _, part := range strings.Split(cleaned, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		fields := strings.Fields(part)
		switch {
		case len(fields) == 1 && reIdent.MatchString(fields[0]):
			dst[fields[0]] = fields[0]
		case len(fields) == 3 && fields[1] == "as" && reIdent.MatchString(fields[0]) && reIdent.MatchString(fields[2]):
			dst[fields[2]] = fields[0]
		default:
			return fmt.Errorf("%s: unsupported export specifier %q", file, part)
		}
	}
	return nil
}

func recordDestructuredExports(file, raw string, dst map[string]string) error {
	cleaned := reLineComment.ReplaceAllString(reBlockComment.ReplaceAllString(raw, ""), "")
	for _, part := range strings.Split(cleaned, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if before, _, hasDefault := strings.Cut(part, "="); hasDefault {
			part = strings.TrimSpace(before)
		}
		if _, after, hasAlias := strings.Cut(part, ":"); hasAlias {
			part = strings.TrimSpace(after)
		}
		if !reIdent.MatchString(part) {
			return fmt.Errorf("%s: unsupported destructured export %q", file, part)
		}
		dst[part] = part
	}
	return nil
}
