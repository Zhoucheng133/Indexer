package files

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gofiber/fiber/v3"
)

func validateSelection(names []string) error {
	if len(names) == 0 {
		return fiber.NewError(400, "请选择文件或文件夹")
	}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] || strings.ContainsRune(name, '/') || !validFilePath(name) {
			return fiber.NewError(400, "文件名无效或重复")
		}
		seen[name] = true
	}
	return nil
}

func readSelection(c fiber.Ctx) ([]string, error) {
	var input struct{ Names []string }
	if err := c.Bind().JSON(&input); err != nil {
		return nil, fiber.NewError(400, "无法读取所选项目")
	}
	return input.Names, validateSelection(input.Names)
}

func entryNames(items []fs.DirEntry) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, item.Name())
	}
	return names
}

func validateEntries(root *os.Root, parent string, names []string) error {
	if err := visibleDirectory(root, parent); err != nil {
		return err
	}
	for _, name := range names {
		if _, err := visibleFile(root, path.Join(parent, name)); err != nil {
			return err
		}
	}
	return nil
}

func (m *manager) removeSelection(c fiber.Ctx, parent string) error {
	names, err := readSelection(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := validateEntries(m.root, parent, names); err != nil {
		return err
	}
	if err := removeEntries(m.root, parent, names); err != nil {
		return err
	}
	return c.SendStatus(204)
}

func removeEntries(root *os.Root, parent string, names []string) error {
	staging := path.Join(parent, stagingPrefix+rand.Text())
	stagingPath := filepath.FromSlash(staging)
	if err := root.Mkdir(stagingPath, 0700); err != nil {
		return err
	}
	// Keep any remaining entries if a filesystem error also prevents rollback.
	defer root.Remove(stagingPath)
	if err := moveFiles(root, parent, staging, names); err != nil {
		return err
	}
	if err := root.RemoveAll(stagingPath); err != nil {
		items, readErr := fs.ReadDir(root.FS(), staging)
		if readErr != nil {
			return errors.Join(err, readErr)
		}
		return errors.Join(err, moveFiles(root, staging, parent, entryNames(items)))
	}
	return nil
}
