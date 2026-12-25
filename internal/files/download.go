package files

import (
	"archive/zip"
	"crypto/rand"
	"io"
	"io/fs"
	"mime"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type batchDownload struct {
	parent  string
	names   []string
	expires time.Time
}

func (m *manager) prepareDownload(c fiber.Ctx, parent string) error {
	names, err := readSelection(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := validateEntries(m.root, parent, names); err != nil {
		return err
	}
	now := time.Now()
	for id, selection := range m.downloads {
		if !now.Before(selection.expires) {
			delete(m.downloads, id)
		}
	}
	if len(m.downloads) >= 32 {
		return fiber.NewError(429, "待下载的任务过多，请稍后重试")
	}
	if m.downloads == nil {
		m.downloads = make(map[string]batchDownload)
	}
	id := rand.Text()
	m.downloads[id] = batchDownload{parent: strings.Clone(parent), names: names, expires: now.Add(time.Minute)}
	return c.JSON(fiber.Map{"url": "/api/files/downloads/" + id})
}

func (m *manager) downloadSelection(c fiber.Ctx, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := c.Params("id")
	selection, ok := m.downloads[id]
	delete(m.downloads, id)
	if !ok || !time.Now().Before(selection.expires) {
		return fiber.NewError(410, "下载链接已失效，请重新下载")
	}
	if err := validateEntries(m.root, selection.parent, selection.names); err != nil {
		return err
	}
	return sendArchive(c, m.root, selection.parent, "选中文件.zip", "", selection.names)
}

func sendArchive(c fiber.Ctx, root *os.Root, directory, filename, base string, names []string) error {
	folder, err := root.OpenRoot(filepath.FromSlash(directory))
	if err != nil {
		return err
	}
	setDownloadHeaders(c, filename, "application/zip")
	reader, writer := io.Pipe()
	go func() {
		defer folder.Close()
		writer.CloseWithError(zipEntries(writer, folder.FS(), base, names))
	}()
	return c.SendStream(reader)
}

func (m *manager) download(c fiber.Ctx, name string) error {
	// Copy the name out of the request buffer before handing it to the ZIP writer.
	base := strings.Clone(path.Base(name))
	if name == "." {
		base = "data"
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	info, err := visibleFile(m.root, name)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return sendArchive(c, m.root, name, base+".zip", base, []string{"."})
	}
	file, err := m.root.Open(filepath.FromSlash(name))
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
		if name != "." && !visibleEntry(entry) {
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
