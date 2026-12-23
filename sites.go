package main

import (
	"database/sql"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

type site struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	Category    string `json:"category"`
	Description string `json:"description"`
}

func (s server) listSites(c fiber.Ctx) error {
	rows, err := s.db.Query("SELECT id,name,url,category,description FROM sites ORDER BY id DESC")
	if err != nil {
		return err
	}
	defer rows.Close()
	sites := []site{}
	for rows.Next() {
		var item site
		if err := rows.Scan(&item.ID, &item.Name, &item.URL, &item.Category, &item.Description); err != nil {
			return err
		}
		sites = append(sites, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return c.JSON(sites)
}

func (s server) saveSite(c fiber.Ctx) error {
	var item site
	if err := c.Bind().JSON(&item); err != nil {
		return fiber.NewError(400, "网站信息格式有误")
	}
	item.Name = strings.TrimSpace(item.Name)
	item.URL = strings.TrimSpace(item.URL)
	item.Category = strings.TrimSpace(item.Category)
	item.Description = strings.TrimSpace(item.Description)
	if item.Name == "" || utf8.RuneCountInString(item.Name) > 100 || utf8.RuneCountInString(item.Category) > 40 || utf8.RuneCountInString(item.Description) > 500 {
		return fiber.NewError(400, "请填写网站名称，并检查字段长度")
	}
	u, err := url.Parse(item.URL)
	if err != nil || len(item.URL) > 2048 || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.Contains(item.URL, "\\") {
		return fiber.NewError(400, "请输入有效的 HTTP 或 HTTPS 网址")
	}
	if c.Method() == "POST" {
		result, err := s.db.Exec("INSERT INTO sites(name,url,category,description) VALUES(?,?,?,?)", item.Name, item.URL, item.Category, item.Description)
		if err != nil {
			return err
		}
		item.ID, err = result.LastInsertId()
		if err != nil {
			return err
		}
		return c.Status(201).JSON(item)
	}
	result, err := s.db.Exec("UPDATE sites SET name=?,url=?,category=?,description=? WHERE id=?", item.Name, item.URL, item.Category, item.Description, c.Params("id"))
	return changed(c, result, err)
}

func (s server) deleteSite(c fiber.Ctx) error {
	result, err := s.db.Exec("DELETE FROM sites WHERE id=?", c.Params("id"))
	return changed(c, result, err)
}

func changed(c fiber.Ctx, result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return fiber.NewError(404, "网站不存在")
	}
	return c.SendStatus(204)
}
