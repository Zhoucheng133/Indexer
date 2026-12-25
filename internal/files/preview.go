package files

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

// Keep active documents such as HTML out of the inline preview endpoint.
var previewContentTypes = map[string]string{
	".pdf":  "application/pdf",
	".apng": "image/apng", ".avif": "image/avif", ".bmp": "image/bmp",
	".gif": "image/gif", ".ico": "image/x-icon", ".jpeg": "image/jpeg", ".jfif": "image/jpeg",
	".jpg": "image/jpeg", ".png": "image/png", ".svg": "image/svg+xml", ".webp": "image/webp",
	".aac": "audio/aac", ".flac": "audio/flac", ".m4a": "audio/mp4", ".mp3": "audio/mpeg",
	".oga": "audio/ogg", ".ogg": "audio/ogg", ".opus": "audio/ogg", ".wav": "audio/wav",
	".m4v": "video/mp4", ".mov": "video/quicktime", ".mp4": "video/mp4",
	".ogv": "video/ogg", ".webm": "video/webm",
}

func (m *manager) preview(c fiber.Ctx, name string) error {
	return m.servePreview(c, name, false)
}

func (m *manager) thumbnail(c fiber.Ctx, name string) error {
	return m.servePreview(c, name, true)
}

// Hold the read lock only until the file has been opened. Decoding thumbnails
// and streaming content must not block changes to unrelated files.
func (m *manager) openPreview(name string) (*os.File, int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	info, err := visibleFile(m.root, name)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fiber.NewError(415, "此文件类型无法预览")
	}
	file, err := m.root.Open(filepath.FromSlash(name))
	if err != nil {
		return nil, 0, err
	}
	info, err = file.Stat()
	if err != nil {
		file.Close()
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		file.Close()
		return nil, 0, fiber.NewError(415, "此文件类型无法预览")
	}

	return file, info.Size(), nil
}

func (m *manager) servePreview(c fiber.Ctx, name string, small bool) error {
	contentType := previewContentTypes[strings.ToLower(path.Ext(name))]
	asText := c.Query("format") == "text"
	if !asText && (contentType == "" || small && !strings.HasPrefix(contentType, "image/")) {
		return fiber.NewError(415, "此文件类型无法预览")
	}
	file, size, err := m.openPreview(name)
	if err != nil {
		return err
	}
	if asText {
		defer file.Close()
		limit := 1 << 20
		if small {
			limit = 1024
		}
		return sendText(c, file, limit)
	}
	if small {
		switch contentType {
		case "image/avif", "image/svg+xml", "image/x-icon":
			// Browser-native formats use the same sandboxed response as the viewer.
		default:
			defer file.Close()
			return sendThumbnail(c, file)
		}
	}
	return streamPreview(c, file, size, contentType)
}

func streamPreview(c fiber.Ctx, file *os.File, size int64, contentType string) error {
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

// Text is always inert, including HTML and source code.
func sendText(c fiber.Ctx, file io.Reader, limit int) error {
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		data = data[:limit]
		// Discard only the incomplete rune at the byte limit.
		start := len(data) - 1
		for start > 0 && !utf8.RuneStart(data[start]) {
			start--
		}
		if !utf8.FullRune(data[start:]) {
			data = data[:start]
		}
		c.Set("X-Preview-Truncated", "true")
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return fiber.NewError(415, "仅支持 UTF-8 文本预览")
	}
	c.Set("Content-Type", "text/plain; charset=utf-8")
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	return c.Send(data)
}
