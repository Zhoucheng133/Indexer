package main

import (
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"log"
	"mime/multipart"
	"os"
	"path/filepath"

	"github.com/gofiber/fiber/v3"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const maxIconSize = 2 << 20

// Normalize uploaded images to small PNGs; client-supplied filenames never become paths.
func (s server) storeIcon(header *multipart.FileHeader) (string, error) {
	if header.Size > maxIconSize {
		return "", fiber.NewError(413, "图标文件请控制在 2 MB 以内")
	}
	src, err := header.Open()
	if err != nil {
		return "", err
	}
	defer src.Close()
	config, _, err := image.DecodeConfig(src)
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 4096 || config.Height > 4096 || int64(config.Width)*int64(config.Height) > 8_000_000 {
		return "", fiber.NewError(400, "图片无效或尺寸过大，请选择较小的 PNG、JPEG、GIF 或 WebP 图片")
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	img, _, err := image.Decode(src)
	if err != nil {
		return "", fiber.NewError(400, "无法读取图片")
	}
	if longest := max(config.Width, config.Height); longest > 128 {
		thumb := image.NewNRGBA(image.Rect(0, 0, max(1, config.Width*128/longest), max(1, config.Height*128/longest)))
		draw.ApproxBiLinear.Scale(thumb, thumb.Bounds(), img, img.Bounds(), draw.Src, nil)
		img = thumb
	}
	dir := filepath.Join(s.dataDir, "icons")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	out, err := os.CreateTemp(dir, "icon-*.png")
	if err != nil {
		return "", err
	}
	name := filepath.Base(out.Name())
	writeErr := png.Encode(out, img)
	closeErr := out.Close()
	if writeErr != nil || closeErr != nil {
		s.removeIcon(name)
		if writeErr != nil {
			return "", writeErr
		}
		return "", closeErr
	}
	return name, nil
}

func (s server) removeIcon(name string) {
	if name == "" {
		return
	}
	if err := os.Remove(filepath.Join(s.dataDir, "icons", name)); err != nil && !os.IsNotExist(err) {
		log.Printf("remove site icon: %v", err)
	}
}

func (s server) siteIcon(c fiber.Ctx) error {
	var name string
	err := s.db.QueryRow("SELECT icon FROM sites WHERE id=? AND icon<>''", c.Params("id")).Scan(&name)
	if err != nil {
		return siteError(err)
	}
	c.Set("X-Content-Type-Options", "nosniff")
	return c.SendFile(filepath.Join(s.dataDir, "icons", name))
}
