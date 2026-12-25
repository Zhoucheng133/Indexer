package main

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gofiber/fiber/v3"
)

func (m *fileManager) upload(c fiber.Ctx, root *os.Root, parent string) error {
	contentType, params, err := mime.ParseMediaType(c.Get("Content-Type"))
	if err != nil || contentType != "multipart/form-data" || params["boundary"] == "" {
		return fiber.NewError(400, "上传表单格式有误")
	}
	if err := visibleDirectory(root, parent); err != nil {
		return err
	}
	target, err := root.OpenRoot(filepath.FromSlash(parent))
	if err != nil {
		return err
	}
	defer target.Close()
	directory, err := target.Stat(".")
	if err != nil {
		return err
	}
	staging := uploadPrefix + rand.Text()
	if err := target.Mkdir(staging, 0700); err != nil {
		return err
	}
	defer target.RemoveAll(staging)
	stage, err := target.OpenRoot(staging)
	if err != nil {
		return err
	}
	defer stage.Close()

	body := c.BodyStream()
	if body == nil {
		body = bytes.NewReader(c.Body())
	}
	if err := receiveUpload(stage, multipart.NewReader(body, params["boundary"])); err != nil {
		return err
	}
	if _, err := io.Copy(io.Discard, body); err != nil {
		return fiber.NewError(400, "上传中断")
	}
	items, err := fs.ReadDir(stage.FS(), ".")
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return fiber.NewError(400, "请选择要上传的文件或文件夹")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := visibleFile(root, parent)
	if err != nil {
		return err
	}
	if !os.SameFile(directory, current) {
		return fiber.NewError(409, "目标文件夹已变更，请重新选择")
	}
	if err := publishStagedEntries(target, staging, items); err != nil {
		return err
	}
	return c.SendStatus(201)
}

func receiveUpload(stage *os.Root, reader *multipart.Reader) error {
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fiber.NewError(400, "上传未完成或格式有误")
		}
		kind, encoded, _ := strings.Cut(part.FormName(), ":")
		name, err := url.PathUnescape(encoded)
		if err != nil || !validFilePath(name) {
			return fiber.NewError(400, "上传文件路径无效")
		}
		if kind == "dir" {
			data, err := io.ReadAll(io.LimitReader(part, 1))
			if err != nil || len(data) != 0 {
				return fiber.NewError(400, "上传目录格式有误")
			}
			if err := stage.MkdirAll(filepath.FromSlash(name), 0700); err != nil {
				return err
			}
			continue
		}
		if kind != "file" {
			return fiber.NewError(400, "上传表单格式有误")
		}
		if err := saveUploadFile(stage, name, part); err != nil {
			return err
		}
	}
}

func saveUploadFile(stage *os.Root, name string, body io.Reader) error {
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
		var diskError *os.PathError
		if errors.As(copyErr, &diskError) {
			return copyErr
		}
		return fiber.NewError(400, "上传中断")
	}
	return closeErr
}

func publishStagedEntries(target *os.Root, staging string, items []fs.DirEntry) error {
	for _, item := range items {
		if err := checkVacant(target, item.Name()); err != nil {
			return err
		}
	}
	for i, item := range items {
		if err := target.Rename(filepath.Join(staging, item.Name()), item.Name()); err != nil {
			for _, moved := range items[:i] {
				err = errors.Join(err, target.Rename(moved.Name(), filepath.Join(staging, moved.Name())))
			}
			return err
		}
	}
	return nil
}

func (m *fileManager) download(c fiber.Ctx, root *os.Root, name string) error {
	// Copy the name out of the request buffer before handing it to the ZIP writer.
	base := strings.Clone(path.Base(name))
	if name == "." {
		base = "data"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info, err := visibleFile(root, name)
	if err != nil {
		return err
	}
	if info.IsDir() {
		folder, err := root.OpenRoot(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		setDownloadHeaders(c, base+".zip", "application/zip")
		reader, writer := io.Pipe()
		go func() {
			defer folder.Close()
			writer.CloseWithError(zipEntries(writer, folder.FS(), base, []string{"."}))
		}()
		return c.SendStream(reader)
	}
	file, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		return err
	}
	setDownloadHeaders(c, base, "application/octet-stream")
	return c.SendStream(file, int(info.Size()))
}

func setDownloadHeaders(c fiber.Ctx, name, contentType string) {
	c.Set("Content-Type", contentType)
	c.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	c.Set("X-Content-Type-Options", "nosniff")
}

func zipEntries(w io.Writer, folder fs.FS, base string, names []string) error {
	archive := zip.NewWriter(w)
	addEntry := func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if (name != "." && !validFilePath(entry.Name())) || (!entry.IsDir() && !entry.Type().IsRegular()) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = path.Join(base, name)
		if entry.IsDir() {
			header.Name += "/"
			_, err := archive.CreateHeader(header)
			return err
		}
		header.Method = zip.Deflate
		dst, err := archive.CreateHeader(header)
		if err != nil {
			return err
		}
		file, err := folder.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = io.Copy(dst, file)
		return err
	}
	for _, name := range names {
		if err := fs.WalkDir(folder, name, addEntry); err != nil {
			return err
		}
	}
	return archive.Close()
}
