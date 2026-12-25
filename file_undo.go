package main

import (
	"io/fs"
	"os"
	"path"

	"github.com/gofiber/fiber/v3"
)

type transferUndo struct {
	id, kind, source, destination    string
	sourceDirectory, targetDirectory fs.FileInfo
	names                            []string
	moved                            []fs.FileInfo
	copies                           map[string]fs.FileInfo
}

func (m *fileManager) undoTransfer(c fiber.Ctx, root *os.Root, _ string) error {
	var input struct{ ID string }
	if err := c.Bind().JSON(&input); err != nil || input.ID == "" {
		return fiber.NewError(400, "缺少要撤销的操作")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	undo := m.lastTransfer
	if undo == nil || undo.id != input.ID {
		return fiber.NewError(410, "该操作已无法撤销")
	}
	if !sameDirectoryAt(root, undo.destination, undo.targetDirectory) {
		return fiber.NewError(409, "目标文件夹已变更，无法撤销")
	}
	if undo.kind == "move" {
		if !sameDirectoryAt(root, undo.source, undo.sourceDirectory) {
			return fiber.NewError(409, "原文件夹已变更，无法撤销")
		}
		for i, name := range undo.names {
			current, err := visibleFile(root, path.Join(undo.destination, name))
			if err != nil || !os.SameFile(current, undo.moved[i]) {
				return fiber.NewError(409, "已移动的项目发生变更，无法撤销")
			}
			if err := checkVacant(root, path.Join(undo.source, name)); err != nil {
				return err
			}
		}
		if err := moveFiles(root, undo.destination, undo.source, undo.names); err != nil {
			return err
		}
	} else {
		folder, err := root.OpenRoot(undo.destination)
		if err != nil {
			return err
		}
		defer folder.Close()
		if !unchangedCopies(folder.FS(), undo) {
			return fiber.NewError(409, "复制的项目已变更，无法撤销")
		}
		if err := removeEntries(folder, ".", undo.names); err != nil {
			return err
		}
	}
	m.lastTransfer = nil
	return c.SendStatus(204)
}

func sameDirectoryAt(root *os.Root, name string, expected fs.FileInfo) bool {
	info, err := visibleFile(root, name)
	return err == nil && info.IsDir() && os.SameFile(info, expected)
}

func unchangedCopies(root fs.FS, undo *transferUndo) bool {
	verified := 0
	for _, name := range undo.names {
		err := fs.WalkDir(root, name, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			expected := undo.copies[name]
			current, err := entry.Info()
			if err != nil {
				return err
			}
			if expected == nil || !os.SameFile(current, expected) || current.Mode() != expected.Mode() ||
				current.Size() != expected.Size() || !current.ModTime().Equal(expected.ModTime()) {
				return fs.ErrInvalid
			}
			verified++
			return nil
		})
		if err != nil {
			return false
		}
	}
	return verified == len(undo.copies)
}
