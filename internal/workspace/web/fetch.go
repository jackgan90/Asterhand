package web

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
	"github.com/jackgan90/Asterhand/internal/workspace/contract"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
	unicodeenc "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

const MaxBodyBytes = 1 << 20

type FetchArgs struct {
	URL         string `json:"url"`
	ExtractMode string `json:"extractMode"`
	MaxChars    int    `json:"maxChars"`
}

type FetchResult struct {
	URL         string `json:"url"`
	FinalURL    string `json:"final_url"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
	Category    string `json:"category"`
	Body        string `json:"body"`
	Truncated   bool   `json:"truncated"`
	TookMS      int64  `json:"took_ms"`
	Cached      bool   `json:"cached,omitempty"`
}

func ReadBody(resp *http.Response) ([]byte, bool, error) {
	var reader io.Reader = resp.Body
	var compressed io.ReadCloser
	var err error
	switch strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))) {
	case "", "identity":
	case "gzip", "x-gzip":
		compressed, err = gzip.NewReader(reader)
	case "deflate":
		buffered := bufio.NewReader(reader)
		prefix, _ := buffered.Peek(2)
		if len(prefix) == 2 && prefix[0]&15 == 8 && (int(prefix[0])*256+int(prefix[1]))%31 == 0 {
			compressed, err = zlib.NewReader(buffered)
		} else {
			compressed = flate.NewReader(buffered)
		}
	default:
		return nil, false, contract.Fail("invalid_response")
	}
	if err != nil {
		return nil, false, contract.Fail("invalid_response")
	}
	if compressed != nil {
		defer compressed.Close()
		reader = compressed
	}
	body, err := io.ReadAll(io.LimitReader(reader, MaxBodyBytes+1))
	if err != nil {
		return nil, false, contract.Fail("invalid_response")
	}
	return body[:min(len(body), MaxBodyBytes)], len(body) > MaxBodyBytes, nil
}

var htmlMetaCharset = regexp.MustCompile(`(?i)<meta\b[^>]{0,512}\bcharset\s*=\s*["']?\s*([a-z0-9_-]+)`)

func DecodeText(body []byte, category, charset string) (string, error) {
	var enc encoding.Encoding
	if trimmed := textcodec.TrimUTF8BOM(body); len(trimmed) != len(body) {
		body, charset = trimmed, "utf-8"
	} else if bytes.HasPrefix(body, []byte{0xff, 0xfe}) {
		enc = unicodeenc.UTF16(unicodeenc.LittleEndian, unicodeenc.UseBOM)
	} else if bytes.HasPrefix(body, []byte{0xfe, 0xff}) {
		enc = unicodeenc.UTF16(unicodeenc.BigEndian, unicodeenc.UseBOM)
	}
	if enc == nil && charset == "" && category == "html" {
		if match := htmlMetaCharset.FindSubmatch(body[:min(len(body), 8192)]); len(match) > 1 {
			charset = string(match[1])
		}
	}
	if enc == nil && charset != "" && !strings.EqualFold(charset, "utf-8") {
		var err error
		enc, err = htmlindex.Get(charset)
		if err != nil {
			return "", contract.Fail("invalid_response")
		}
	}
	if enc != nil {
		decoded, _, err := transform.Bytes(enc.NewDecoder(), body)
		if err != nil {
			return "", contract.Fail("invalid_response")
		}
		body = decoded
	}
	if !utf8.Valid(body) {
		return strings.ToValidUTF8(string(body), "\uFFFD"), nil
	}
	return string(body), nil
}

func ContentType(header string, body []byte) (media, category, charset string, err error) {
	if header == "" {
		header = http.DetectContentType(body)
	}
	media, params, parseErr := mime.ParseMediaType(header)
	if parseErr != nil || len(media) > 128 {
		return "", "", "", contract.Fail("unsupported_content_type")
	}
	switch {
	case media == "text/html" || media == "application/xhtml+xml":
		category = "html"
	case media == "text/markdown" || media == "text/x-markdown":
		category = "markdown"
	case media == "application/json" || strings.HasSuffix(media, "+json"):
		category = "json"
	case strings.HasPrefix(media, "text/"):
		category = "text"
	default:
		return "", "", "", contract.Fail("unsupported_content_type")
	}
	return media, category, params["charset"], nil
}

func StripControls(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
}

func NormalizeDate(value string) string {
	if len(value) > 64 {
		return ""
	}
	value = strings.TrimSpace(StripControls(value))
	for _, layout := range []string{time.RFC3339, time.DateOnly, time.RFC1123Z, time.RFC822Z, time.RFC1123, time.RFC822} {
		if date, err := time.Parse(layout, value); err == nil {
			if layout == time.RFC3339 || layout == time.RFC1123Z || layout == time.RFC822Z {
				return date.Format(time.RFC3339)
			}
			return date.Format(time.DateOnly)
		}
	}
	return ""
}

func SetHeaders(req *http.Request, accept string) {
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	req.Header.Set("User-Agent", "Asterhand")
}

func Fetch(ctx context.Context, client *http.Client, args FetchArgs) (FetchResult, error) {
	u, err := ParseURL(args.URL)
	if err != nil {
		return FetchResult{}, err
	}
	if err := ValidateTarget(u, Public); err != nil {
		return FetchResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return FetchResult{}, contract.Fail("invalid_request")
	}
	SetHeaders(req, "text/html, text/markdown, application/json, text/plain, text/*;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return FetchResult{}, HTTPError(ctx, err)
	}
	defer resp.Body.Close()
	if err := HTTPStatus(resp.StatusCode); err != nil {
		return FetchResult{}, err
	}
	header := resp.Header.Get("Content-Type")
	if header != "" {
		if _, _, _, err := ContentType(header, nil); err != nil {
			return FetchResult{}, err
		}
	}
	body, truncated, err := ReadBody(resp)
	if err != nil {
		return FetchResult{}, HTTPError(ctx, err)
	}
	media, category, charset, err := ContentType(header, body)
	if err != nil {
		return FetchResult{}, err
	}
	decoded, err := DecodeText(body, category, charset)
	if err != nil {
		return FetchResult{}, err
	}
	return FetchResult{
		URL: args.URL, FinalURL: resp.Request.URL.String(), Status: resp.StatusCode,
		ContentType: media, Category: category, Body: decoded, Truncated: truncated,
	}, nil
}

func HTTPError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return contract.Fail("timeout")
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return contract.Fail("cancelled")
	}
	var code *contract.Error
	if errors.As(err, &code) {
		return code
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return contract.Fail("timeout")
	}
	return contract.Fail("upstream_error")
}

func HTTPStatus(status int) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == 401 || status == 403:
		return contract.Fail("auth_failed")
	case status == 429:
		return contract.Fail("rate_limited")
	default:
		return contract.Fail("upstream_error")
	}
}
