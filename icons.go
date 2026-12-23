package main

import (
	"bytes"
	"encoding/xml"
	"errors"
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

// File names and extensions come from the server, independent of upload metadata.
func (s server) storeIcon(header *multipart.FileHeader) (string, error) {
	if header.Size > maxIconSize {
		return "", fiber.NewError(413, "图标文件请控制在 2 MB 以内")
	}
	src, err := header.Open()
	if err != nil {
		return "", err
	}
	defer src.Close()
	data, err := io.ReadAll(src)
	if err != nil {
		return "", err
	}
	ext, data, err := prepareIcon(data)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(s.dataDir, "icons")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	out, err := os.CreateTemp(dir, "icon-*"+ext)
	if err != nil {
		return "", err
	}
	name := filepath.Base(out.Name())
	_, writeErr := out.Write(data)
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

func prepareIcon(data []byte) (string, []byte, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if errors.Is(err, image.ErrFormat) && validSVG(data) {
		return ".svg", data, nil
	}
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 4096 || config.Height > 4096 || int64(config.Width)*int64(config.Height) > 8_000_000 {
		return "", nil, fiber.NewError(400, "图片无效或尺寸过大，请选择较小的 SVG、PNG、JPEG、GIF 或 WebP 图片")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", nil, fiber.NewError(400, "无法读取图片")
	}
	if longest := max(config.Width, config.Height); longest > 128 {
		thumb := image.NewNRGBA(image.Rect(0, 0, max(1, config.Width*128/longest), max(1, config.Height*128/longest)))
		draw.ApproxBiLinear.Scale(thumb, thumb.Bounds(), img, img.Bounds(), draw.Src, nil)
		img = thumb
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		return "", nil, err
	}
	return ".png", encoded.Bytes(), nil
}

// Check the whole XML document, including its root namespace, before serving it as SVG.
func validSVG(data []byte) bool {
	decoder := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	foundRoot := false
	depth := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			return err == io.EOF && foundRoot && depth == 0
		}
		switch t := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				if foundRoot || t.Name != (xml.Name{Space: "http://www.w3.org/2000/svg", Local: "svg"}) {
					return false
				}
				foundRoot = true
			}
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) != 0 {
				return false
			}
		case xml.Directive:
			// Common SVG exporters include a DOCTYPE. Icon files do not need entity declarations.
			if foundRoot || !bytes.HasPrefix(t, []byte("DOCTYPE ")) || bytes.ContainsRune(t, '[') {
				return false
			}
		case xml.ProcInst:
			if t.Target != "xml" || foundRoot {
				return false
			}
		}
	}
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
	if filepath.Ext(name) == ".svg" {
		c.Set("Content-Type", "image/svg+xml")
		c.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	}
	return c.SendFile(filepath.Join(s.dataDir, "icons", name))
}
