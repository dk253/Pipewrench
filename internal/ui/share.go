package ui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dk253/pipewrench/internal/config"
	"github.com/dk253/pipewrench/internal/manager"
	"github.com/dk253/pipewrench/internal/share"
)

// ExportTunnels asks where to save and writes the chosen tunnels to a
// .pipewrench file. It returns the saved path, or "" if the user cancelled.
func (svc *Service) ExportTunnels(ids []string, includeUsers bool) (string, error) {
	data, err := svc.s.m.ExportTunnels(ids, includeUsers)
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("PipeWrench tunnels %s%s", time.Now().Format("2006-01-02"), share.Extension)
	if len(ids) == 1 {
		if v, gerr := svc.s.m.Get(ids[0]); gerr == nil {
			name = safeFileName(v.Config.Name) + share.Extension
		}
	}
	path, err := svc.s.app.Dialog.SaveFile().
		SetFilename(name).
		AddFilter("PipeWrench tunnels", "*"+share.Extension).
		CanCreateDirectories(true).
		AttachToWindow(svc.s.main).
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", nil //nolint:nilerr // cancelled
	}
	if !strings.HasSuffix(strings.ToLower(path), share.Extension) {
		path += share.Extension
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", fmt.Errorf("couldn't save %s: %w", filepath.Base(path), err)
	}
	return path, nil
}

// OpenTunnelFile asks for a .pipewrench file and previews it. It returns nil
// if the user cancelled.
func (svc *Service) OpenTunnelFile() (*manager.FilePreview, error) {
	path, err := svc.s.app.Dialog.OpenFile().
		SetTitle("Import tunnels").
		AddFilter("PipeWrench tunnels", "*"+share.Extension).
		CanChooseFiles(true).
		AttachToWindow(svc.s.main).
		PromptForSingleSelection()
	if err != nil || path == "" {
		return nil, nil //nolint:nilerr // cancelled
	}
	data, err := readLimited(path)
	if err != nil {
		return nil, err
	}
	return svc.preview(data)
}

// PreviewTunnelFile previews a file's contents (dropped on the window).
func (svc *Service) PreviewTunnelFile(text string) (*manager.FilePreview, error) {
	if len(text) > share.MaxFileBytes {
		return nil, share.ErrTooBig
	}
	return svc.preview([]byte(text))
}

func (svc *Service) preview(data []byte) (*manager.FilePreview, error) {
	p, err := svc.s.m.PreviewFile(data)
	if err != nil {
		return nil, err
	}
	svc.s.pendingMu.Lock()
	svc.s.pendingFile = data
	svc.s.pendingMu.Unlock()
	return &p, nil
}

// ImportTunnelFile imports the previewed file with the user's choices.
func (svc *Service) ImportTunnelFile(o manager.FileImport) (int, error) {
	svc.s.pendingMu.Lock()
	data := svc.s.pendingFile
	svc.s.pendingMu.Unlock()
	if data == nil {
		return 0, errors.New("open a file to import first")
	}
	n, err := svc.s.m.ImportFile(data, o, config.ByUI)
	if err == nil {
		svc.s.pendingMu.Lock()
		svc.s.pendingFile = nil
		svc.s.pendingMu.Unlock()
	}
	return n, err
}

func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // the user picked this file
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read-only
	data, err := io.ReadAll(io.LimitReader(f, share.MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > share.MaxFileBytes {
		return nil, share.ErrTooBig
	}
	return data, nil
}

func safeFileName(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < 32 {
			return '-'
		}
		return r
	}, s)
	if s = strings.TrimSpace(s); s == "" {
		s = "PipeWrench tunnels"
	}
	return s
}
