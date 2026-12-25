package files

import (
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/gofiber/fiber/v3"
)

// Both copies and multipart uploads are built in a private directory on the
// destination volume. Only complete top-level entries are published.
type stagingArea struct {
	target, stage *os.Root
	name          string
}

func newStagingArea(root *os.Root, parent string) (*stagingArea, error) {
	target, err := root.OpenRoot(filepath.FromSlash(parent))
	if err != nil {
		return nil, err
	}
	name := stagingPrefix + rand.Text()
	if err := target.Mkdir(name, 0700); err != nil {
		target.Close()
		return nil, err
	}
	stage, err := target.OpenRoot(name)
	if err != nil {
		target.Remove(name)
		target.Close()
		return nil, err
	}
	return &stagingArea{target, stage, name}, nil
}

func (a *stagingArea) close() {
	a.stage.Close()
	a.target.RemoveAll(a.name)
	a.target.Close()
}

func (a *stagingArea) publish() ([]string, error) {
	items, err := fs.ReadDir(a.stage.FS(), ".")
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fiber.NewError(400, "请选择文件或文件夹")
	}
	names := entryNames(items)
	for _, name := range names {
		if err := checkVacant(a.target, name); err != nil {
			return nil, err
		}
	}
	return names, moveFiles(a.target, a.name, ".", names)
}

func writeStagedFile(stage *os.Root, name string, body io.Reader) error {
	if err := stage.MkdirAll(filepath.FromSlash(path.Dir(name)), 0700); err != nil {
		return err
	}
	file, err := stage.OpenFile(filepath.FromSlash(name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(file, body)
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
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
