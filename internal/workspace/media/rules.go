// Package media implements workspace PDF and image argument normalization,
// bounded file reading/MIME detection, and sandboxed PDF worker execution.
package media

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/executor/workspaceplugin"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

const (
	ReadImageTool = "read_image"
	ReadPDFTool   = "read_pdf"
)

type intRangeRule struct {
	Default int `json:"default"`
	Min     int `json:"min"`
	Max     int `json:"max"`
}

type ImageDetailBudget struct {
	MaxSide int `json:"maxSide"`
	ByteCap int `json:"byteCap"`
}

type mediaNormalizeRules struct {
	ReadPDF struct {
		CanonicalKeys []string          `json:"canonicalKeys"`
		Aliases       map[string]string `json:"aliases"`
		MaxPages      intRangeRule      `json:"maxPages"`
		MaxChars      intRangeRule      `json:"maxChars"`
		Mode          struct {
			Default string   `json:"default"`
			Enum    []string `json:"enum"`
		} `json:"mode"`
		PageSpec struct {
			MaxInputLength int `json:"maxInputLength"`
			MaxSegments    int `json:"maxSegments"`
			MinPage        int `json:"minPage"`
			MaxPage        int `json:"maxPage"`
		} `json:"pageSpec"`
	} `json:"read_pdf"`
	ReadImage struct {
		CanonicalKeys []string                     `json:"canonicalKeys"`
		Aliases       map[string]string            `json:"aliases"`
		MaxPaths      int                          `json:"maxPaths"`
		MaxSide       intRangeRule                 `json:"maxSide"`
		DetailDefault string                       `json:"detailDefault"`
		Details       map[string]ImageDetailBudget `json:"details"`
	} `json:"read_image"`
}

var (
	rules = func() mediaNormalizeRules {
		var env struct {
			Media mediaNormalizeRules `json:"media"`
		}
		if err := json.Unmarshal([]byte(workspaceplugin.NormalizeRules), &env); err != nil {
			panic(err)
		}
		return env.Media
	}()

	drivePrefixRe = regexp.MustCompile(`^[a-zA-Z]:/`)
	pageSegmentRe = regexp.MustCompile(`^([0-9]{1,6})(?:[ \t]*-[ \t]*([0-9]{1,6}))?$`)
)

type PDFArgs struct {
	Path           string `json:"path"`
	MaxPages       int    `json:"maxPages"`
	MaxChars       int    `json:"maxChars"`
	Mode           string `json:"mode"`
	Pages          []int  `json:"pages"`
	PagesTruncated bool   `json:"pagesTruncated"`
}

type ImageArgs struct {
	Paths   []string `json:"paths"`
	Detail  string   `json:"detail"`
	MaxSide int      `json:"maxSide"`
	ByteCap int      `json:"byteCap"`
}

// PDFOptionsValid validates bridge pdf_options against the shared declarative rules.
func PDFOptionsValid(o contract.PDFOptions) bool {
	pdf := rules.ReadPDF
	if o.MaxPages < pdf.MaxPages.Min || o.MaxPages > pdf.MaxPages.Max || len(o.Pages) > o.MaxPages ||
		o.MaxChars < pdf.MaxChars.Min || o.MaxChars > pdf.MaxChars.Max ||
		!slices.Contains(pdf.Mode.Enum, o.Mode) {
		return false
	}
	seen := make(map[int]bool, len(o.Pages))
	for _, page := range o.Pages {
		if page < pdf.PageSpec.MinPage || page > pdf.PageSpec.MaxPage || seen[page] {
			return false
		}
		seen[page] = true
	}
	return true
}

// ParsePDFPageSpec parses a comma-separated PDF page range spec (e.g. "1,3-5")
// using the shared declarative bounds and deduplicating in appearance order.
func ParsePDFPageSpec(value string, maxPages int) ([]int, bool, bool) {
	pdf := rules.ReadPDF
	spec := pdf.PageSpec
	if len(value) > spec.MaxInputLength || maxPages < pdf.MaxPages.Min || maxPages > pdf.MaxPages.Max {
		return nil, false, false
	}
	segments := strings.Split(value, ",")
	if len(segments) > spec.MaxSegments {
		return nil, false, false
	}
	type pageRange struct{ first, last int }
	ranges := make([]pageRange, 0, len(segments))
	for _, seg := range segments {
		match := pageSegmentRe.FindStringSubmatch(strings.TrimSpace(seg))
		if match == nil {
			return nil, false, false
		}
		first, err1 := strconv.Atoi(match[1])
		last := first
		var err2 error
		if match[2] != "" {
			last, err2 = strconv.Atoi(match[2])
		}
		if err1 != nil || err2 != nil || first < spec.MinPage || last > spec.MaxPage || first > last {
			return nil, false, false
		}
		ranges = append(ranges, pageRange{first, last})
	}
	pages := make([]int, 0, min(maxPages, 16))
	seen := make(map[int]bool, min(maxPages, 16))
	for _, r := range ranges {
		for page := r.first; page <= r.last; page++ {
			if seen[page] {
				continue
			}
			if len(pages) == maxPages {
				return pages, true, true
			}
			seen[page] = true
			pages = append(pages, page)
		}
	}
	return pages, false, true
}

func decodeMediaObject(raw json.RawMessage, canonical []string, aliases map[string]string) (map[string]any, error) {
	if !utf8.Valid(raw) {
		return nil, contract.Fail("invalid_request")
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil, contract.Fail("invalid_request")
	}
	allowed := append([]string(nil), canonical...)
	for _, alias := range aliases {
		allowed = append(allowed, alias)
	}
	for k := range obj {
		if !slices.Contains(allowed, k) {
			return nil, contract.Fail("invalid_request")
		}
	}
	return obj, nil
}

func pickArg(obj map[string]any, key, alias string) (any, bool) {
	if v, ok := obj[key]; ok {
		return v, true
	}
	if alias != "" {
		if v, ok := obj[alias]; ok {
			return v, true
		}
	}
	return nil, false
}

func intArg(val any, minVal, maxVal int) (int, error) {
	f, ok := val.(float64)
	if !ok || math.Trunc(f) != f || f < float64(minVal) || f > float64(maxVal) {
		return 0, contract.Fail("invalid_request")
	}
	return int(f), nil
}

func normalizeMediaPath(val any, resolvePath func(string) string) (string, error) {
	raw, ok := val.(string)
	if !ok || strings.TrimSpace(raw) == "" {
		return "", contract.Fail("invalid_path")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", contract.Fail("invalid_path")
		}
	}
	slashed := strings.ReplaceAll(raw, `\`, "/")
	withoutDrive := drivePrefixRe.ReplaceAllString(slashed, "")
	if strings.HasPrefix(slashed, "//") || strings.Contains(withoutDrive, ":") {
		return "", contract.Fail("invalid_path")
	}
	normalized := resolvePath(slashed)
	if normalized == "" || normalized == "." {
		return "", contract.Fail("invalid_path")
	}
	return normalized, nil
}

func NormalizePDFArgs(raw json.RawMessage, resolvePath func(string) string) (PDFArgs, error) {
	pdf := rules.ReadPDF
	obj, err := decodeMediaObject(raw, pdf.CanonicalKeys, pdf.Aliases)
	if err != nil {
		return PDFArgs{}, err
	}
	rawPath, _ := pickArg(obj, "path", pdf.Aliases["path"])
	cleanPath, err := normalizeMediaPath(rawPath, resolvePath)
	if err != nil {
		return PDFArgs{}, err
	}
	maxPages := pdf.MaxPages.Default
	if v, ok := pickArg(obj, "maxPages", pdf.Aliases["maxPages"]); ok {
		maxPages, err = intArg(v, pdf.MaxPages.Min, pdf.MaxPages.Max)
		if err != nil {
			return PDFArgs{}, err
		}
	}
	maxChars := pdf.MaxChars.Default
	if v, ok := pickArg(obj, "maxChars", pdf.Aliases["maxChars"]); ok {
		maxChars, err = intArg(v, pdf.MaxChars.Min, pdf.MaxChars.Max)
		if err != nil {
			return PDFArgs{}, err
		}
	}
	mode := pdf.Mode.Default
	if v, ok := obj["mode"]; ok {
		s, isStr := v.(string)
		if !isStr || !slices.Contains(pdf.Mode.Enum, s) {
			return PDFArgs{}, contract.Fail("invalid_request")
		}
		mode = s
	}
	pages := []int{}
	pagesTruncated := false
	if v, ok := obj["pages"]; ok {
		s, isStr := v.(string)
		if !isStr {
			return PDFArgs{}, contract.Fail("invalid_request")
		}
		parsed, truncated, valid := ParsePDFPageSpec(s, maxPages)
		if !valid {
			return PDFArgs{}, contract.Fail("invalid_request")
		}
		pages, pagesTruncated = parsed, truncated
	}
	return PDFArgs{
		Path: cleanPath, MaxPages: maxPages, MaxChars: maxChars,
		Mode: mode, Pages: pages, PagesTruncated: pagesTruncated,
	}, nil
}

func NormalizeImageArgs(raw json.RawMessage, resolvePath func(string) string) (ImageArgs, error) {
	img := rules.ReadImage
	obj, err := decodeMediaObject(raw, img.CanonicalKeys, img.Aliases)
	if err != nil {
		return ImageArgs{}, err
	}
	detail := img.DetailDefault
	if v, ok := obj["detail"]; ok {
		s, isStr := v.(string)
		if !isStr {
			return ImageArgs{}, contract.Fail("invalid_request")
		}
		detail = s
	}
	budget, ok := img.Details[detail]
	if !ok {
		return ImageArgs{}, contract.Fail("invalid_request")
	}
	var source []any
	if v, has := obj["paths"]; has {
		arr, isArr := v.([]any)
		if !isArr {
			return ImageArgs{}, contract.Fail("invalid_request")
		}
		source = arr
	}
	seen := map[string]bool{}
	paths := make([]string, 0, img.MaxPaths)
	addPath := func(v any) error {
		rel, err := normalizeMediaPath(v, resolvePath)
		if err != nil {
			return err
		}
		key := strings.ToLower(rel)
		if !seen[key] {
			seen[key] = true
			paths = append(paths, rel)
		}
		if len(paths) > img.MaxPaths {
			return contract.Fail("batch_limit")
		}
		return nil
	}
	if v, has := pickArg(obj, "path", img.Aliases["path"]); has {
		if err := addPath(v); err != nil {
			return ImageArgs{}, err
		}
	}
	for _, v := range source {
		if err := addPath(v); err != nil {
			return ImageArgs{}, err
		}
	}
	if len(paths) == 0 {
		return ImageArgs{}, contract.Fail("batch_limit")
	}
	maxSide := budget.MaxSide
	if v, has := pickArg(obj, "maxSide", img.Aliases["maxSide"]); has {
		maxSide, err = intArg(v, img.MaxSide.Min, img.MaxSide.Max)
		if err != nil {
			return ImageArgs{}, err
		}
	}
	return ImageArgs{Paths: paths, Detail: detail, MaxSide: maxSide, ByteCap: budget.ByteCap}, nil
}
