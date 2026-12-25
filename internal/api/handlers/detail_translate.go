package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SiIverAsh/otoha/internal/stream"
)

const (
	translateEndpoint = "https://translate.googleapis.com/translate_a/single"
	maxTranslateBatch = 16
	maxTranslateURL   = 4096
	maxTranslateBytes = 128 << 10
	maxTranslateNames = 256
)

var errTranslationLimited = errors.New("translation rate limited")

type nameRequest struct {
	Target string   `json:"target"`
	Names  []string `json:"names"`
}

func (n nameRequest) batches() ([]string, error) {
	switch n.Target {
	case "zh-CN", "zh-TW", "en", "ko", "fr", "de", "es", "pt", "ru", "th", "vi", "id":
	default:
		return nil, errors.New("不支持的翻译语言")
	}
	if len(n.Names) == 0 || len(n.Names) > maxTranslateNames {
		return nil, errors.New("翻译名称数量无效")
	}
	base := translateEndpoint + "?client=gtx&sl=ja&dt=t&tl=" + n.Target + "&q="
	next := make([]string, 0, maxTranslateBatch)
	var batches []string
	for _, name := range n.Names {
		if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\r\n") {
			return nil, errors.New("翻译名称必须是非空单行文本")
		}
		if len(base)+len(url.QueryEscape(name)) > maxTranslateURL {
			return nil, errors.New("单个名称过长，无法翻译")
		}
		group := strings.Join(append(next, name), "\n")
		if len(next) == maxTranslateBatch || len(base)+len(url.QueryEscape(group)) > maxTranslateURL {
			batches = append(batches, strings.Join(next, "\n"))
			next = next[:0]
		}
		next = append(next, name)
	}
	return append(batches, strings.Join(next, "\n")), nil
}

// TranslateNames forwards only explicitly selected names to Google's
// unofficial web endpoint. Text and provider URLs are never logged.
func (a *API) TranslateNames(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, "请提交 JSON 格式的名称列表")
		return
	}
	var names nameRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxTranslateBytes)
	if err := decodeBody(r, &names); err != nil {
		writeErr(w, http.StatusBadRequest, "翻译请求格式无效或内容过长")
		return
	}
	batches, err := names.batches()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	tr, err := stream.PooledTransport(a.Cfg.Snapshot().ScraperProxy)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "无法配置翻译请求，请检查代理设置")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	lines, err := translateBatches(ctx, tr, names.Target, batches)
	if errors.Is(err, errTranslationLimited) {
		writeErr(w, http.StatusTooManyRequests, "Google 翻译请求受限，请稍后再试")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, "Google 翻译暂不可用，请检查网络或稍后重试")
		return
	}
	writeJSON(w, http.StatusOK, lines)
}

func translateBatches(ctx context.Context, tr http.RoundTripper, target string, batches []string) ([]string, error) {
	client := &http.Client{
		Transport: tr, Timeout: 12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	var all []string
	for _, batch := range batches {
		address := translateEndpoint + "?client=gtx&sl=ja&dt=t&tl=" + target + "&q=" + url.QueryEscape(batch)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, errors.New("invalid translation request")
		}
		response, err := client.Do(req)
		if err != nil {
			return nil, errors.New("translation request failed")
		}
		lines, err := readTranslations(response, strings.Count(batch, "\n")+1)
		closeErr := response.Body.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, errors.New("closing translation response failed")
		}
		all = append(all, lines...)
	}
	return all, nil
}

func readTranslations(response *http.Response, expected int) ([]string, error) {
	if response.StatusCode == http.StatusTooManyRequests {
		return nil, errTranslationLimited
	}
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("translation rejected")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxTranslateBytes+1))
	if err != nil || len(body) > maxTranslateBytes || !utf8.Valid(body) {
		return nil, errors.New("invalid translation response size or encoding")
	}
	var root []json.RawMessage
	var segments [][]json.RawMessage
	if json.Unmarshal(body, &root) != nil || len(root) == 0 || json.Unmarshal(root[0], &segments) != nil {
		return nil, errors.New("missing translation segments")
	}
	// Provider sentence boundaries need not coincide with input lines.
	var text strings.Builder
	for _, segment := range segments {
		var value string
		if len(segment) == 0 || len(segment[0]) == 0 || segment[0][0] != '"' || json.Unmarshal(segment[0], &value) != nil {
			return nil, errors.New("invalid translation segment")
		}
		text.WriteString(value)
	}
	lines := strings.Split(strings.ReplaceAll(text.String(), "\r\n", "\n"), "\n")
	if len(lines) != expected {
		return nil, errors.New("translation alignment mismatch")
	}
	for index := range lines {
		lines[index] = strings.TrimSpace(lines[index])
		if lines[index] == "" {
			return nil, errors.New("missing translated name")
		}
	}
	return lines, nil
}
