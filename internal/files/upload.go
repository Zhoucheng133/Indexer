package files

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/gofiber/fiber/v3"
)

func (m *manager) upload(c fiber.Ctx, parent string) error {
	contentType, params, err := mime.ParseMediaType(c.Get("Content-Type"))
	if err != nil || contentType != "multipart/form-data" || params["boundary"] == "" {
		return fiber.NewError(400, "上传表单格式有误")
	}
	if err := visibleDirectory(m.root, parent); err != nil {
		return err
	}
	area, err := newStagingArea(m.root, parent)
	if err != nil {
		return err
	}
	defer area.close()
	directory, err := area.target.Stat(".")
	if err != nil {
		return err
	}
	body := c.BodyStream()
	if body == nil {
		body = bytes.NewReader(c.Body())
	}
	if err := receiveUpload(area.stage, multipart.NewReader(body, params["boundary"])); err != nil {
		return err
	}
	if _, err := io.Copy(io.Discard, body); err != nil {
		return fiber.NewError(400, "上传中断")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !sameDirectoryAt(m.root, parent, directory) {
		return fiber.NewError(409, "目标文件夹已变更，请重新选择")
	}
	if _, err := area.publish(); err != nil {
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
		if err := writeStagedFile(stage, name, part); err != nil {
			var diskError *os.PathError
			if errors.As(err, &diskError) {
				return err
			}
			return fiber.NewError(400, "上传中断")
		}
	}
}
