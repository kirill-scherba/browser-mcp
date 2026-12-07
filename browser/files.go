// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/chromedp/cdproto/dom"
)

// Upload puts files into a file input, as a person would after clicking it.
// The paths are on the machine the browser runs on, which is the machine the
// agent works on.
func (t *Tab) Upload(sel Selector, paths []string) (int, error) {
	if len(paths) == 0 {
		return 0, fmt.Errorf("no files to upload")
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			return 0, fmt.Errorf("file %q: %w", p, err)
		}
	}
	backend, err := t.Find(sel)
	if err != nil {
		return 0, err
	}
	err = t.run(func(ctx context.Context) error {
		return dom.SetFileInputFiles(paths).WithBackendNodeID(backend).Do(ctx)
	}, 20*time.Second)
	if err != nil {
		return 0, fmt.Errorf("upload: %w", err)
	}
	return len(paths), nil
}

// Download is one file the browser saved.
type Download struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	Bytes    int64     `json:"bytes"`
	Modified time.Time `json:"modified"`
}

// Downloads lists what the browser has downloaded.
func (b *Browser) Downloads() ([]Download, error) {
	entries, err := os.ReadDir(b.opts.DownloadDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Download{}, nil
		}
		return nil, err
	}
	out := []Download{}
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".crdownload") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Download{
			Name:     e.Name(),
			Path:     filepath.Join(b.opts.DownloadDir, e.Name()),
			Bytes:    info.Size(),
			Modified: info.ModTime(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// WaitForDownload waits until a new file appears in the download directory and
// stops growing. name is a substring to look for; empty takes any new file.
func (t *Tab) WaitForDownload(name string, timeout time.Duration) (Download, error) {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	known := map[string]bool{}
	if list, err := t.b.Downloads(); err == nil {
		for _, d := range list {
			known[d.Name] = true
		}
	}

	deadline := time.Now().Add(timeout)
	var last Download
	stable := 0
	for {
		list, err := t.b.Downloads()
		if err == nil {
			for _, d := range list {
				if known[d.Name] {
					continue
				}
				if name != "" && !strings.Contains(d.Name, name) {
					continue
				}
				if d.Name == last.Name && d.Bytes == last.Bytes {
					stable++
					if stable >= 2 {
						return d, nil
					}
				} else {
					stable = 0
				}
				last = d
			}
		}
		if time.Now().After(deadline) {
			if last.Name != "" {
				return last, fmt.Errorf("download %q did not finish within %s", last.Name, timeout)
			}
			return Download{}, fmt.Errorf("no download appeared within %s", timeout)
		}
		time.Sleep(150 * time.Millisecond)
	}
}
