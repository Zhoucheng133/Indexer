package files

import (
	"errors"
	"io/fs"
	"os"
	"sync"
	"syscall"

	"github.com/gofiber/fiber/v3"
)

type manager struct {
	root         *os.Root
	mu           sync.RWMutex
	lastTransfer *transferUndo
	downloads    map[string]batchDownload
}

// Register mounts file operations under an authenticated router.
// The caller owns root and must keep it open for the lifetime of the server.
func Register(router fiber.Router, root *os.Root) {
	m := &manager{root: root}
	router.Get("/files", m.route(m.list))
	router.Get("/files/download", m.route(m.download))
	router.Get("/files/downloads/:id", m.route(m.downloadSelection))
	router.Get("/files/preview", m.route(m.preview))
	router.Get("/files/thumbnail", m.route(m.thumbnail))
	router.Post("/files/upload", m.route(m.upload))
	router.Post("/files/directories", m.route(m.createDirectory))
	router.Post("/files/transfer", m.route(m.transfer))
	router.Post("/files/transfer/undo", m.route(m.undoTransfer))
	router.Post("/files/downloads", m.route(m.prepareDownload))
	router.Patch("/files", m.route(m.rename))
	router.Delete("/files/selection", m.route(m.removeSelection))
	router.Delete("/files", m.route(m.remove))
}

func (m *manager) route(handler func(fiber.Ctx, string) error) fiber.Handler {
	return func(c fiber.Ctx) error {
		name := c.Query("path", ".")
		if name != "." && !validFilePath(name) {
			return fiber.NewError(400, "文件路径无效")
		}
		switch err := handler(c, name); {
		case errors.Is(err, fs.ErrNotExist):
			return fiber.NewError(404, "文件或文件夹不存在")
		case errors.Is(err, fs.ErrExist), errors.Is(err, syscall.ENOTEMPTY):
			return fiber.NewError(409, "目标位置已有同名文件或文件夹")
		case errors.Is(err, fs.ErrPermission):
			return fiber.NewError(403, "没有访问该文件或文件夹的权限")
		case errors.Is(err, syscall.ENOSPC):
			return fiber.NewError(507, "磁盘空间不足")
		case errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.ENAMETOOLONG):
			return fiber.NewError(400, "文件路径无效")
		default:
			return err
		}
	}
}
