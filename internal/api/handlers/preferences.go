package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/SiIverAsh/otoha/internal/config"
	"github.com/SiIverAsh/otoha/internal/dlsite"
)

var mirrorLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func validMirrorHost(host string) bool {
	if host == "" || len(host) > 253 || strings.Contains(host, "%") {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	for _, label := range strings.Split(host, ".") {
		if !mirrorLabel.MatchString(label) {
			return false
		}
	}
	return true
}

// NormalizeMirror validates an explicit HTTPS API base. An empty result
// selects automatic mirror discovery without storing a placeholder URL.
func NormalizeMirror(raw string) (string, error) {
	address := strings.TrimSpace(raw)
	if address == "" {
		return "", nil
	}
	if len(address) > 2048 || strings.ContainsAny(address, "?#\\") ||
		strings.ContainsFunc(address, unicode.IsSpace) || strings.ContainsFunc(address, unicode.IsControl) {
		return "", errors.New("镜像地址不能包含空白、查询参数或片段")
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.User != nil || !validMirrorHost(strings.ToLower(u.Hostname())) {
		return "", errors.New("请输入有效的 HTTPS 镜像地址，不能包含账号或密码")
	}
	if strings.HasSuffix(u.Host, ":") {
		return "", errors.New("镜像端口不能为空")
	}
	if port := u.Port(); port != "" {
		value, err := strconv.ParseUint(port, 10, 16)
		if err != nil || value == 0 {
			return "", errors.New("镜像端口必须在 1 至 65535 之间")
		}
	}
	if strings.ContainsRune(u.Path, '\\') || strings.ContainsFunc(u.Path, unicode.IsControl) {
		return "", errors.New("镜像路径包含无效字符")
	}
	for segment := range strings.SplitSeq(u.Path, "/") {
		if segment == "." || segment == ".." {
			return "", errors.New("镜像地址不能包含相对路径")
		}
	}
	u.Host = strings.ToLower(u.Host)
	return strings.TrimRight(u.String(), "/"), nil
}

// SetMirror selects one ASMR.one API base, or restores automatic failover.
func (a *API) SetMirror(w http.ResponseWriter, r *http.Request) {
	if !UserFromContext(r.Context()).IsAdmin {
		writeErr(w, http.StatusForbidden, "仅管理员可更改镜像")
		return
	}
	var input struct {
		URL *string `json:"url"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if err := decodeBody(r, &input); err != nil || input.URL == nil {
		writeErr(w, http.StatusBadRequest, "请提供镜像地址，留空可恢复自动切换")
		return
	}
	mirror, err := NormalizeMirror(*input.URL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	err = a.Cfg.Update(func(cfg *config.Config) {
		cfg.AsmrOneBaseURLs = nil
		if mirror != "" {
			cfg.AsmrOneBaseURLs = []string{mirror}
		}
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "无法保存镜像设置，请检查数据目录写入权限")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": mirror})
}

// ClearCovers removes only cached copies that have a remote source. It
// leaves local covers, imported files without a source and symlinks alone.
func (a *API) ClearCovers(w http.ResponseWriter, r *http.Request) {
	if !UserFromContext(r.Context()).IsAdmin {
		writeErr(w, http.StatusForbidden, "仅管理员可清理封面缓存")
		return
	}
	count, err := a.clearCachedCovers(r.Context(), a.Cfg.Snapshot())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("已清理 %d 张封面，清理中断，请检查缓存目录与权限", count))
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"count": count})
}

// Pin both directories before removal. Do not accept symlinked roots,
// even if they point to a location inside the data directory.
func openCoverDirectory(cfg config.Config) (*os.Root, error) {
	dataDir, err := filepath.Abs(cfg.DataDir)
	if err != nil || strings.TrimSpace(cfg.DataDir) == "" || filepath.Dir(dataDir) == dataDir {
		return nil, errors.New("invalid data directory")
	}
	info, err := os.Lstat(dataDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("invalid data directory")
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer closeCoverReader(root)
	if pinned, err := root.Stat("."); err != nil || !os.SameFile(info, pinned) {
		return nil, errors.New("data directory changed")
	}
	name := filepath.Base(cfg.CoversDir())
	expected, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !expected.IsDir() {
		return nil, errors.New("invalid cover directory")
	}
	covers, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if pinned, err := covers.Stat("."); err != nil || !os.SameFile(expected, pinned) {
		if closeErr := covers.Close(); closeErr != nil {
			return nil, closeErr
		}
		return nil, errors.New("cover directory changed")
	}
	return covers, nil
}

func cachedCoverName(coverDir, workno, storedPath, source string) string {
	if workno == "" || dlsite.NormalizeWorkno(workno) != workno {
		return ""
	}
	remote, err := url.Parse(source)
	if err != nil || remote.Scheme != "https" || remote.Hostname() == "" || remote.User != nil {
		return ""
	}
	ext := filepath.Ext(storedPath)
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp":
	default:
		return ""
	}
	name := workno + ext
	if storedPath != filepath.Join(coverDir, name) {
		return ""
	}
	return name
}

func closeCoverReader(reader io.Closer) {
	if err := reader.Close(); err != nil {
		slog.Warn("close cover cache reader", "error", err)
	}
}

func (a *API) clearCachedCovers(ctx context.Context, cfg config.Config) (int, error) {
	covers, err := openCoverDirectory(cfg)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer closeCoverReader(covers)
	rows, err := a.Store.DB().QueryContext(ctx, `
		SELECT workno, cover_path, cover_url FROM work
		WHERE cover_path != '' AND cover_url != ''`)
	if err != nil {
		return 0, err
	}
	defer closeCoverReader(rows)
	count := 0
	coverDir := cfg.CoversDir()
	for rows.Next() {
		var workno, storedPath, source string
		if err := rows.Scan(&workno, &storedPath, &source); err != nil {
			return count, err
		}
		name := cachedCoverName(coverDir, workno, storedPath, source)
		if name == "" {
			continue
		}
		info, err := covers.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return count, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := covers.Remove(name); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return count, err
		}
		count++
	}
	return count, rows.Err()
}
