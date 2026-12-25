package main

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

type fileTransfer struct {
	Kind   string
	Source string
	Names  []string
}

func (m *fileManager) transfer(c fiber.Ctx, root *os.Root, destination string) error {
	var input fileTransfer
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
	if err := visibleDirectory(root, input.Source); err != nil {
		return err
	}
	if err := visibleDirectory(root, destination); err != nil {
		return err
	}
	ancestors, err := directoryAncestors(root, destination)
	if err != nil {
		return err
	}
	sourceDirectory, err := root.Stat(filepath.FromSlash(input.Source))
	if err != nil {
		return err
	}
	sameDirectory := os.SameFile(sourceDirectory, ancestors[0])
	if sameDirectory && input.Kind == "move" {
		return fiber.NewError(400, "项目已在目标文件夹中")
	}
	undo := &transferUndo{
		id: rand.Text(), kind: input.Kind, source: input.Source, destination: strings.Clone(destination),
		sourceDirectory: sourceDirectory, targetDirectory: ancestors[0], names: input.Names,
	}
	for _, name := range input.Names {
		source, err := visibleFile(root, path.Join(input.Source, name))
		if err != nil {
			return err
		}
		for _, ancestor := range ancestors {
			if os.SameFile(source, ancestor) {
				return fiber.NewError(400, "不能将文件夹移动或复制到自身或其子文件夹")
			}
		}
		if !sameDirectory {
			if err := checkVacant(root, filepath.FromSlash(path.Join(destination, name))); err != nil {
				return err
			}
		}
		if input.Kind == "move" {
			undo.moved = append(undo.moved, source)
		}
	}
	if input.Kind == "move" {
		err = moveFiles(root, input.Source, destination, input.Names)
		if errors.Is(err, syscall.EXDEV) {
			return fiber.NewError(409, "无法直接移动到其他磁盘，请先复制到目标文件夹")
		}
	} else {
		undo.names, undo.copies, err = copyFiles(root, input, destination, sameDirectory)
	}
	if err != nil {
		return err
	}
	m.lastTransfer = undo
	c.Set("X-File-Undo", undo.id)
	return c.SendStatus(204)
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

func moveFiles(root *os.Root, source, destination string, names []string) error {
	moveOne := func(from, to, name string) error {
		source := filepath.FromSlash(path.Join(from, name))
		target := filepath.FromSlash(path.Join(to, name))
		if err := checkVacant(root, target); err != nil {
			return err
		}
		return root.Rename(source, target)
	}
	for i, name := range names {
		if err := moveOne(source, destination, name); err != nil {
			for j := i - 1; j >= 0; j-- {
				err = errors.Join(err, moveOne(destination, source, names[j]))
			}
			return err
		}
	}
	return nil
}

func copyFiles(root *os.Root, input fileTransfer, destination string, sameDirectory bool) ([]string, map[string]fs.FileInfo, error) {
	target, err := root.OpenRoot(filepath.FromSlash(destination))
	if err != nil {
		return nil, nil, err
	}
	defer target.Close()
	staging := uploadPrefix + rand.Text()
	if err := target.Mkdir(staging, 0700); err != nil {
		return nil, nil, err
	}
	defer target.RemoveAll(staging)
	stage, err := target.OpenRoot(staging)
	if err != nil {
		return nil, nil, err
	}
	defer stage.Close()
	copies := make(map[string]fs.FileInfo)
	for _, name := range input.Names {
		source := path.Join(input.Source, name)
		newName := name
		if sameDirectory {
			newName, err = duplicateName(root, target, stage, source)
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
	items, err := fs.ReadDir(stage.FS(), ".")
	if err != nil {
		return nil, nil, err
	}
	if err := publishStagedEntries(target, staging, items); err != nil {
		return nil, nil, err
	}
	return entryNames(items), copies, nil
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
		if !validFilePath(item.Name()) || (!item.IsDir() && !item.Type().IsRegular()) {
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
		return saveUploadFile(stage, dst, src)
	})
}
