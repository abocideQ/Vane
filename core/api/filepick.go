package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// FilePickerFunc opens a native file dialog and returns the chosen path.
// An empty path means the user cancelled.
type FilePickerFunc func(ctx context.Context, kind string) (string, error)

// ErrFilePickerUnavailable is returned when the current runtime has no native
// file picker (e.g. the headless daemon served in a normal browser).
var ErrFilePickerUnavailable = errors.New("当前环境不支持系统文件选择器")

const maxPickedFileBytes = 8 << 20

// PickedFile is the result returned by POST /api/file/pick. Image picks include
// a base64 data URL; text picks include the decoded file content.
type PickedFile struct {
	Name     string `json:"name,omitempty"`
	Size     int64  `json:"size,omitempty"`
	DataURL  string `json:"dataUrl,omitempty"`
	Text     string `json:"text,omitempty"`
	Canceled bool   `json:"canceled,omitempty"`
}

// SetFilePicker installs the desktop native file-dialog hook.
func (a *App) SetFilePicker(fn FilePickerFunc) {
	a.mu.Lock()
	a.filePicker = fn
	a.mu.Unlock()
}

// PickFile opens the native picker (when available) and reads the selected
// file. kind must be "image" (PNG/JPEG/GIF) or "text".
func (a *App) PickFile(ctx context.Context, kind string) (PickedFile, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "image" && kind != "text" {
		return PickedFile{}, errors.New("不支持的文件类型")
	}
	a.mu.RLock()
	picker := a.filePicker
	a.mu.RUnlock()
	if picker == nil {
		return PickedFile{}, ErrFilePickerUnavailable
	}
	path, err := picker(ctx, kind)
	if err != nil {
		return PickedFile{}, err
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return PickedFile{Canceled: true}, nil
	}
	st, err := os.Stat(path)
	if err != nil {
		return PickedFile{}, err
	}
	if !st.Mode().IsRegular() {
		return PickedFile{}, errors.New("请选择普通文件")
	}
	if st.Size() > maxPickedFileBytes {
		if kind == "image" {
			return PickedFile{}, errors.New("图片过大，请选择 8MB 以内的二维码图片")
		}
		return PickedFile{}, errors.New("文件过大（最大 8MB）")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return PickedFile{}, err
	}
	name := filepath.Base(path)
	if kind == "image" {
		mime := http.DetectContentType(data)
		if mime != "image/png" && mime != "image/jpeg" && mime != "image/gif" {
			return PickedFile{}, errors.New("仅支持 PNG / JPG / GIF 二维码图片")
		}
		return PickedFile{
			Name:    name,
			Size:    int64(len(data)),
			DataURL: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data),
		}, nil
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return PickedFile{}, errors.New("文件不是文本格式")
	}
	return PickedFile{
		Name: name,
		Size: int64(len(data)),
		Text: string(data),
	}, nil
}

func (s *Server) handlePickFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind string `json:"kind"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	picked, err := s.app.PickFile(r.Context(), req.Kind)
	if err != nil {
		if errors.Is(err, ErrFilePickerUnavailable) {
			writeErr(w, http.StatusNotImplemented, "native file picker unavailable")
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, picked)
}
