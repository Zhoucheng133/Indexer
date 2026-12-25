package main

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/gofiber/fiber/v3"
)

const uploadPrefix = ".indexer-upload-"

type fileManager struct {
	directory    string
	mu           sync.Mutex
	lastTransfer *transferUndo
	downloads    map[string]batchDownload
}

type fileEntry struct {
	Name       string    `json:"name"`
	Directory  bool      `json:"directory"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

func (m *fileManager) registerRoutes(router fiber.Router) {
	router.Get("/files", m.route(m.list))
	router.Get("/files/download", m.route(m.download))
	router.Get("/files/downloads/:id", m.route(m.downloadSelection))
	router.Get("/files/preview", m.route(m.preview))
	router.Post("/files/upload", m.route(m.upload))
	router.Post("/files/directories", m.route(m.createDirectory))
	router.Post("/files/transfer", m.route(m.transfer))
	router.Post("/files/transfer/undo", m.route(m.undoTransfer))
	router.Post("/files/downloads", m.route(m.prepareDownload))
	router.Patch("/files", m.route(m.rename))
	router.Delete("/files/selection", m.route(m.removeSelection))
	router.Delete("/files", m.route(m.remove))
}

func (m *fileManager) route(handler func(fiber.Ctx, *os.Root, string) error) fiber.Handler {
	return func(c fiber.Ctx) error {
		name := c.Query("path", ".")
		if name != "." && !validFilePath(name) {
			return fiber.NewError(400, "文件路径无效")
		}
		root, err := os.OpenRoot(m.directory)
		if err != nil {
			return err
		}
		defer root.Close()
		switch err = handler(c, root, name); {
		case errors.Is(err, fs.ErrNotExist):
			return fiber.NewError(404, "文件或文件夹不存在")
		case errors.Is(err, fs.ErrExist), errors.Is(err, syscall.ENOTEMPTY):
			return fiber.NewError(409, "目标位置已有同名文件或文件夹")
		case errors.Is(err, fs.ErrPermission):
			return fiber.NewError(403, "没有访问该文件或文件夹的权限")
		case errors.Is(err, syscall.ENOSPC):
			return fiber.NewError(507, "磁盘空间不足")
		case errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.ENAMETOOLONG):
			return fiber.NewError(400, "文件路径无效")
		default:
			return err
		}
	}
}

func validFilePath(name string) bool {
	if name == "." || !fs.ValidPath(name) || strings.ContainsRune(name, '\\') ||
		strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(strings.ToLower(part), uploadPrefix) {
			return false
		}
	}
	_, err := filepath.Localize(name)
	return err == nil
}

// Expose ordinary files and directories only. os.Root confines filesystem calls
// even if a local process changes a path between the check and the operation.
func visibleFile(root *os.Root, name string) (fs.FileInfo, error) {
	dir := "."
	var info fs.FileInfo
	for part := range strings.SplitSeq(name, "/") {
		dir = path.Join(dir, part)
		var err error
		info, err = root.Lstat(filepath.FromSlash(dir))
		if err != nil {
			return nil, err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil, fs.ErrNotExist
		}
	}
	return info, nil
}

func visibleDirectory(root *os.Root, name string) error {
	info, err := visibleFile(root, name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fiber.NewError(400, "请选择文件夹")
	}
	return nil
}

func (m *fileManager) list(c fiber.Ctx, root *os.Root, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := visibleDirectory(root, name); err != nil {
		return err
	}
	items, err := fs.ReadDir(root.FS(), name)
	if err != nil {
		return err
	}
	entries := make([]fileEntry, 0, len(items))
	for _, item := range items {
		if !validFilePath(item.Name()) || (!item.IsDir() && !item.Type().IsRegular()) {
			continue
		}
		info, err := item.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		entry := fileEntry{Name: item.Name(), Directory: info.IsDir(), ModifiedAt: info.ModTime()}
		if !entry.Directory {
			entry.Size = info.Size()
		}
		entries = append(entries, entry)
	}
	slices.SortStableFunc(entries, func(a, b fileEntry) int {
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

func (m *fileManager) createDirectory(c fiber.Ctx, root *os.Root, parent string) error {
	name, err := readFileName(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := visibleDirectory(root, parent); err != nil {
		return err
	}
	if err := root.Mkdir(filepath.FromSlash(path.Join(parent, name)), 0700); err != nil {
		return err
	}
	return c.SendStatus(201)
}

func (m *fileManager) rename(c fiber.Ctx, root *os.Root, name string) error {
	if name == "." {
		return fiber.NewError(400, "根目录不能重命名")
	}
	nextName, err := readFileName(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	source, err := visibleFile(root, name)
	if err != nil {
		return err
	}
	nextPath := filepath.FromSlash(path.Join(path.Dir(name), nextName))
	target, err := root.Lstat(nextPath)
	switch {
	case err == nil && !os.SameFile(source, target):
		return fs.ErrExist
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := root.Rename(filepath.FromSlash(name), nextPath); err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (m *fileManager) remove(c fiber.Ctx, root *os.Root, name string) error {
	if name == "." {
		return fiber.NewError(400, "根目录不能删除")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := visibleFile(root, name); err != nil {
		return err
	}
	if err := root.RemoveAll(filepath.FromSlash(name)); err != nil {
		return err
	}
	return c.SendStatus(204)
}
