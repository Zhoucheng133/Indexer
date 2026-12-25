package files

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type Entry struct {
	Name       string    `json:"name"`
	Directory  bool      `json:"directory"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

func (m *manager) list(c fiber.Ctx, name string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if err := visibleDirectory(m.root, name); err != nil {
		return err
	}
	items, err := fs.ReadDir(m.root.FS(), name)
	if err != nil {
		return err
	}
	entries := make([]Entry, 0, len(items))
	for _, item := range items {
		if !visibleEntry(item) {
			continue
		}
		info, err := item.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		entry := Entry{Name: item.Name(), Directory: info.IsDir(), ModifiedAt: info.ModTime()}
		if !entry.Directory {
			entry.Size = info.Size()
		}
		entries = append(entries, entry)
	}
	slices.SortStableFunc(entries, func(a, b Entry) int {
		if a.Directory == b.Directory {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		}
		if a.Directory {
			return -1
		}
		return 1
	})
	return c.JSON(entries)
}

func readFileName(c fiber.Ctx) (string, error) {
	var input struct{ Name string }
	if err := c.Bind().JSON(&input); err != nil || strings.Contains(input.Name, "/") ||
		strings.TrimSpace(input.Name) == "" || !validFilePath(input.Name) {
		return "", fiber.NewError(400, "请输入有效的名称")
	}
	return input.Name, nil
}

func (m *manager) createDirectory(c fiber.Ctx, parent string) error {
	name, err := readFileName(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := visibleDirectory(m.root, parent); err != nil {
		return err
	}
	if err := m.root.Mkdir(filepath.FromSlash(path.Join(parent, name)), 0700); err != nil {
		return err
	}
	return c.SendStatus(201)
}

func (m *manager) rename(c fiber.Ctx, name string) error {
	if name == "." {
		return fiber.NewError(400, "根目录不能重命名")
	}
	nextName, err := readFileName(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	source, err := visibleFile(m.root, name)
	if err != nil {
		return err
	}
	nextPath := filepath.FromSlash(path.Join(path.Dir(name), nextName))
	target, err := m.root.Lstat(nextPath)
	switch {
	case err == nil && !os.SameFile(source, target):
		return fs.ErrExist
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := m.root.Rename(filepath.FromSlash(name), nextPath); err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (m *manager) remove(c fiber.Ctx, name string) error {
	if name == "." {
		return fiber.NewError(400, "根目录不能删除")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := visibleFile(m.root, name); err != nil {
		return err
	}
	if err := m.root.RemoveAll(filepath.FromSlash(name)); err != nil {
		return err
	}
	return c.SendStatus(204)
}
