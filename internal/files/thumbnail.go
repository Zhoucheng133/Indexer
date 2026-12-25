package files

import (
	"bytes"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"

	"github.com/gofiber/fiber/v3"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Limit peak memory when a grid brings many large images into view at once.
var thumbnailDecoders = make(chan struct{}, 2)

func sendThumbnail(c fiber.Ctx, file io.ReadSeeker) error {
	const maxSide = 360
	const maxPixels = 32_000_000
	thumbnailDecoders <- struct{}{}
	defer func() { <-thumbnailDecoders }()
	config, format, err := image.DecodeConfig(file)
	if err != nil || config.Width <= 0 || config.Height <= 0 || config.Width > maxPixels/config.Height {
		return fiber.NewError(415, "无法生成图片缩略图")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	src, _, err := image.Decode(file)
	if err != nil {
		return fiber.NewError(415, "无法解码图片")
	}
	width, height := config.Width, config.Height
	if longest := max(width, height); longest > maxSide {
		width = max(1, width*maxSide/longest)
		height = max(1, height*maxSide/longest)
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	var data bytes.Buffer
	if format == "jpeg" {
		err = jpeg.Encode(&data, dst, &jpeg.Options{Quality: 82})
		c.Set("Content-Type", "image/jpeg")
	} else {
		err = png.Encode(&data, dst)
		c.Set("Content-Type", "image/png")
	}
	if err != nil {
		return err
	}
	c.Set("X-Content-Type-Options", "nosniff")
	return c.Send(data.Bytes())
}
