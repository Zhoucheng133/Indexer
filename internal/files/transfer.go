package files

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

type Transfer struct {
	Kind   string
	Source string
	Names  []string
}

func (m *manager) transfer(c fiber.Ctx, destination string) error {
	var input Transfer
	if err := c.Bind().JSON(&input); err != nil || len(input.Names) == 0 ||
		(input.Kind != "move" && input.Kind != "copy") ||
		(input.Source != "." && !validFilePath(input.Source)) {
		return fiber.NewError(400, "请选择要移动或复制的项目")
	}
	if err := validateSelection(input.Names); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	undo, err := applyTransfer(m.root, input, destination)
	if err != nil {
		return err
	}
	m.lastTransfer = undo
	c.Set("X-File-Undo", undo.id)
	return c.SendStatus(204)
}

func applyTransfer(root *os.Root, input Transfer, destination string) (*transferUndo, error) {
	if err := visibleDirectory(root, input.Source); err != nil {
		return nil, err
	}
	if err := visibleDirectory(root, destination); err != nil {
		return nil, err
	}
	ancestors, err := directoryAncestors(root, destination)
	if err != nil {
		return nil, err
	}
	sourceDirectory, err := root.Stat(filepath.FromSlash(input.Source))
	if err != nil {
		return nil, err
	}
	sameDirectory := os.SameFile(sourceDirectory, ancestors[0])
	if sameDirectory && input.Kind == "move" {
		return nil, fiber.NewError(400, "项目已在目标文件夹中")
	}
	undo := &transferUndo{
		id: rand.Text(), kind: input.Kind, source: input.Source, destination: strings.Clone(destination),
		sourceDirectory: sourceDirectory, targetDirectory: ancestors[0], names: input.Names,
	}
	for _, name := range input.Names {
		source, err := visibleFile(root, path.Join(input.Source, name))
		if err != nil {
			return nil, err
		}
		for _, ancestor := range ancestors {
			if os.SameFile(source, ancestor) {
				return nil, fiber.NewError(400, "不能将文件夹移动或复制到自身或其子文件夹")
			}
		}
		if !sameDirectory {
			if err := checkVacant(root, filepath.FromSlash(path.Join(destination, name))); err != nil {
				return nil, err
			}
		}
		if input.Kind == "move" {
			undo.moved = append(undo.moved, source)
		}
	}
	if input.Kind == "move" {
		err = moveFiles(root, input.Source, destination, input.Names)
		if errors.Is(err, syscall.EXDEV) {
			return nil, fiber.NewError(409, "无法直接移动到其他磁盘，请先复制到目标文件夹")
		}
	} else {
		undo.names, undo.copies, err = copyFiles(root, input, destination, sameDirectory)
	}
	if err != nil {
		return nil, err
	}
	return undo, nil
}

func directoryAncestors(root *os.Root, directory string) ([]fs.FileInfo, error) {
	var ancestors []fs.FileInfo
	for current := directory; ; current = path.Dir(current) {
		info, err := root.Stat(filepath.FromSlash(current))
		if err != nil {
			return nil, err
		}
		ancestors = append(ancestors, info)
		if current == "." {
			return ancestors, nil
		}
	}
}

func copyFiles(root *os.Root, input Transfer, destination string, sameDirectory bool) ([]string, map[string]fs.FileInfo, error) {
	area, err := newStagingArea(root, destination)
	if err != nil {
		return nil, nil, err
	}
	defer area.close()
	stage := area.stage
	copies := make(map[string]fs.FileInfo)
	for _, name := range input.Names {
		source := path.Join(input.Source, name)
		newName := name
		if sameDirectory {
			newName, err = duplicateName(root, area.target, stage, source)
			if err != nil {
				return nil, nil, err
			}
		}
		if err := copyFileTree(root, stage, source, newName); err != nil {
			return nil, nil, err
		}
		if err := fs.WalkDir(stage.FS(), newName, func(name string, item fs.DirEntry, err error) error {
			if err == nil {
				copies[name], err = item.Info()
			}
			return err
		}); err != nil {
			return nil, nil, err
		}
	}
	names, err := area.publish()
	return names, copies, err
}

func duplicateName(root, target, stage *os.Root, source string) (string, error) {
	info, err := root.Lstat(filepath.FromSlash(source))
	if err != nil {
		return "", err
	}
	name := path.Base(source)
	var ext string
	if !info.IsDir() {
		ext = path.Ext(name)
		if ext == name {
			ext = ""
		}
	}
	stem := strings.TrimSuffix(name, ext)
	for i := 1; ; {
		suffix := " - 副本"
		if i > 1 {
			suffix += " " + strconv.Itoa(i)
		}
		candidate := stem + suffix + ext
		_, targetErr := target.Lstat(candidate)
		_, stageErr := stage.Lstat(candidate)
		switch {
		case errors.Is(targetErr, fs.ErrNotExist) && errors.Is(stageErr, fs.ErrNotExist):
			return candidate, nil
		case errors.Is(targetErr, syscall.ENAMETOOLONG), errors.Is(stageErr, syscall.ENAMETOOLONG):
			_, width := utf8.DecodeLastRuneInString(stem)
			if width > 0 {
				stem = stem[:len(stem)-width]
			} else if ext != "" {
				stem, ext = ext, ""
			} else {
				return "", syscall.ENAMETOOLONG
			}
		case targetErr != nil && !errors.Is(targetErr, fs.ErrNotExist):
			return "", targetErr
		case stageErr != nil && !errors.Is(stageErr, fs.ErrNotExist):
			return "", stageErr
		default:
			i++
		}
	}
}

func copyFileTree(root, stage *os.Root, source, destination string) error {
	return fs.WalkDir(root.FS(), source, func(name string, item fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !visibleEntry(item) {
			if item.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		dst := destination
		if name != source {
			dst = path.Join(destination, strings.TrimPrefix(name, source+"/"))
		}
		if item.IsDir() {
			return stage.Mkdir(filepath.FromSlash(dst), 0700)
		}
		src, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		defer src.Close()
		return writeStagedFile(stage, dst, src)
	})
}
