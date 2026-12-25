package files

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/gofiber/fiber/v3"
)

const stagingPrefix = ".indexer-upload-"

func validFilePath(name string) bool {
	if name == "." || !fs.ValidPath(name) || strings.ContainsRune(name, '\\') ||
		strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(strings.ToLower(part), stagingPrefix) {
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

func checkVacant(root *os.Root, name string) error {
	_, err := root.Lstat(name)
	if err == nil {
		return fiber.NewError(409, "已存在同名项目「"+filepath.Base(name)+"」")
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func visibleEntry(item fs.DirEntry) bool {
	return validFilePath(item.Name()) && (item.IsDir() || item.Type().IsRegular())
}
