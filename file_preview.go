package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gofiber/fiber/v3"
)

// Keep active documents such as HTML out of the inline preview endpoint.
var previewContentTypes = map[string]string{
	".pdf":  "application/pdf",
	".apng": "image/apng", ".avif": "image/avif", ".bmp": "image/bmp",
	".gif": "image/gif", ".ico": "image/x-icon", ".jpeg": "image/jpeg",
	".jpg": "image/jpeg", ".png": "image/png", ".svg": "image/svg+xml", ".webp": "image/webp",
	".aac": "audio/aac", ".flac": "audio/flac", ".m4a": "audio/mp4", ".mp3": "audio/mpeg",
	".oga": "audio/ogg", ".ogg": "audio/ogg", ".opus": "audio/ogg", ".wav": "audio/wav",
	".m4v": "video/mp4", ".mov": "video/quicktime", ".mp4": "video/mp4",
	".ogv": "video/ogg", ".webm": "video/webm",
}

func (m *fileManager) preview(c fiber.Ctx, root *os.Root, name string) error {
	contentType := previewContentTypes[strings.ToLower(path.Ext(name))]
	if contentType == "" {
		return fiber.NewError(415, "此文件类型无法预览")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info, err := visibleFile(root, name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fiber.NewError(415, "此文件类型无法预览")
	}
	file, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		return err
	}
	info, err = file.Stat()
	if err != nil {
		file.Close()
		return err
	}
	if !info.Mode().IsRegular() {
		file.Close()
		return fiber.NewError(415, "此文件类型无法预览")
	}

	size := info.Size()
	start, length := int64(0), size
	if c.Get("Range") != "" && c.Get("If-Range") == "" {
		ranges, err := c.Range(size)
		switch {
		case errors.Is(err, fiber.ErrRequestedRangeNotSatisfiable), errors.Is(err, fiber.ErrRangeTooLarge):
			file.Close()
			c.Set("Accept-Ranges", "bytes")
			return c.SendStatus(fiber.StatusRequestedRangeNotSatisfiable)
		case err == nil && len(ranges.Ranges) == 1:
			span := ranges.Ranges[0]
			start, length = span.Start, span.End-span.Start+1
			c.Status(fiber.StatusPartialContent)
			c.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", span.Start, span.End, size))
		}
	}
	c.Set("Accept-Ranges", "bytes")
	c.Set("Content-Type", contentType)
	c.Set("Content-Disposition", "inline")
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	return c.SendStream(struct {
		io.Reader
		io.Closer
	}{io.NewSectionReader(file, start, length), file}, int(length))
}
