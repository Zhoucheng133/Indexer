package main

import (
	"database/sql"
	"errors"
	"mime/multipart"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

type site struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Category string `json:"category"`
	Icon     string `json:"icon"`
}

func siteError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fiber.NewError(404, "网站或图标不存在")
	}
	return err
}

func (s server) listSites(c fiber.Ctx) error {
	rows, err := s.db.Query("SELECT id,name,url,category,icon FROM sites ORDER BY id DESC")
	if err != nil {
		return err
	}
	defer rows.Close()
	sites := []site{}
	for rows.Next() {
		var item site
		if err := rows.Scan(&item.ID, &item.Name, &item.URL, &item.Category, &item.Icon); err != nil {
			return err
		}
		sites = append(sites, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return c.JSON(sites)
}

type siteForm struct {
	site
	file      *multipart.FileHeader
	clearIcon bool
}

func isMultipart(c fiber.Ctx) bool {
	mediaType, _, _ := strings.Cut(c.Get("Content-Type"), ";")
	return strings.EqualFold(strings.TrimSpace(mediaType), "multipart/form-data")
}

func readSite(c fiber.Ctx) (siteForm, error) {
	var form siteForm
	// Only these metadata fields are writable. The server owns icon paths and IDs.
	var fields struct{ Name, URL, Category string }
	if isMultipart(c) {
		data, err := c.MultipartForm()
		if err != nil {
			return form, fiber.NewError(400, "上传表单格式有误")
		}
		values := url.Values(data.Value)
		fields.Name, fields.URL, fields.Category = values.Get("name"), values.Get("url"), values.Get("category")
		form.clearIcon = values.Get("removeIcon") == "true"
		if files := data.File["icon"]; len(files) > 0 {
			form.file = files[0]
		}
	} else if err := c.Bind().JSON(&fields); err != nil {
		return form, fiber.NewError(400, "网站信息格式有误")
	}
	form.Name = strings.TrimSpace(fields.Name)
	form.URL = strings.TrimSpace(fields.URL)
	form.Category = strings.TrimSpace(fields.Category)
	if form.Name == "" || utf8.RuneCountInString(form.Name) > 100 || utf8.RuneCountInString(form.Category) > 40 {
		return form, fiber.NewError(400, "请填写网站名称，并检查字段长度")
	}
	u, err := url.Parse(form.URL)
	if err != nil || len(form.URL) > 2048 || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.Contains(form.URL, "\\") {
		return form, fiber.NewError(400, "请输入有效的 HTTP 或 HTTPS 网址")
	}
	return form, nil
}

func (s server) saveSite(c fiber.Ctx) error {
	form, err := readSite(c)
	if err != nil {
		return err
	}
	var uploaded string
	if form.file != nil {
		uploaded, err = s.storeIcon(form.file)
		if err != nil {
			return err
		}
	}
	// A failed write must not leave the newly uploaded file behind.
	committed := false
	defer func() {
		if !committed {
			s.removeIcon(uploaded)
		}
	}()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	item := form.site
	item.Icon = uploaded
	var old string
	if c.Method() == "POST" {
		err = tx.QueryRow("INSERT INTO sites(name,url,category,icon) VALUES(?,?,?,?) RETURNING id", item.Name, item.URL, item.Category, item.Icon).Scan(&item.ID)
	} else {
		item.ID, err = strconv.ParseInt(c.Params("id"), 10, 64)
		if err != nil {
			return fiber.NewError(404, "网站不存在")
		}
		if err := tx.QueryRow("SELECT icon FROM sites WHERE id=?", item.ID).Scan(&old); err != nil {
			return siteError(err)
		}
		if uploaded == "" && !form.clearIcon {
			item.Icon = old
		}
		_, err = tx.Exec("UPDATE sites SET name=?,url=?,category=?,icon=? WHERE id=?", item.Name, item.URL, item.Category, item.Icon, item.ID)
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	if old != item.Icon {
		s.removeIcon(old)
	}
	if c.Method() == "POST" {
		return c.Status(201).JSON(item)
	}
	if isMultipart(c) {
		return c.JSON(item)
	}
	return c.SendStatus(204)
}

func (s server) deleteSite(c fiber.Ctx) error {
	var old string
	err := s.db.QueryRow("DELETE FROM sites WHERE id=? RETURNING icon", c.Params("id")).Scan(&old)
	if err != nil {
		return siteError(err)
	}
	s.removeIcon(old)
	return c.SendStatus(204)
}
