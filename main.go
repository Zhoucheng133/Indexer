package main

import (
	"database/sql"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"indexer/internal/files"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/gofiber/fiber/v3/middleware/static"
	_ "github.com/mattn/go-sqlite3"
)

const schema = `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY CHECK(id = 1),
	username TEXT NOT NULL,
	password_hash TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
	token_hash BLOB PRIMARY KEY NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sites (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	url TEXT NOT NULL,
	category TEXT NOT NULL DEFAULT '',
	icon TEXT NOT NULL DEFAULT '',
	position INTEGER NOT NULL DEFAULT 0
);`

type server struct {
	db          *sql.DB
	dataDir     string
	filesRoot   *os.Root
	frontendDir string
}

func openDatabase(dir string) (*sql.DB, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", filepath.Join(dir, "indexer.sqlite")+"?_busy_timeout=5000&_journal_mode=WAL")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := initializeSchema(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func initializeSchema(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(schema); err != nil {
		return err
	}
	var hasIcon bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('sites') WHERE name='icon')").Scan(&hasIcon); err != nil {
		return err
	}
	if !hasIcon {
		if _, err := tx.Exec("ALTER TABLE sites ADD COLUMN icon TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	var hasPosition bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('sites') WHERE name='position')").Scan(&hasPosition); err != nil {
		return err
	}
	if !hasPosition {
		// Legacy rows share position zero and retain their original descending ID order.
		if _, err := tx.Exec("ALTER TABLE sites ADD COLUMN position INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s server) app() *fiber.App {
	app := fiber.New(fiber.Config{BodyLimit: maxIconSize + 32*1024, StreamRequestBody: true, ErrorHandler: func(c fiber.Ctx, err error) error {
		var e *fiber.Error
		if errors.As(err, &e) {
			return c.Status(e.Code).JSON(fiber.Map{"error": e.Message})
		}
		log.Printf("request failed: %v", err)
		return c.Status(500).JSON(fiber.Map{"error": "服务暂时不可用，请稍后重试"})
	}})
	api := app.Group("/api", func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		// Cross-origin browser requests cannot set this header without a CORS preflight.
		if c.Method() != "GET" && c.Get("X-Requested-With") != "Indexer" {
			return fiber.NewError(403, "请求来源无效")
		}
		return c.Next()
	})
	limit := limiter.New(limiter.Config{Max: 10, Expiration: time.Minute, SkipSuccessfulRequests: true,
		LimitReached: func(c fiber.Ctx) error { return fiber.NewError(429, "尝试次数过多，请稍后再试") }})
	api.Get("/auth/status", s.status)
	api.Post("/auth/register", limit, s.register)
	api.Post("/auth/login", limit, s.login)
	private := api.Group("", s.requireSession)
	private.Post("/auth/logout", s.logout)
	private.Get("/sites", s.listSites)
	private.Post("/sites", s.saveSite)
	private.Put("/sites/order", s.orderSites)
	private.Put("/sites/:id", s.saveSite)
	private.Delete("/sites/:id", s.deleteSite)
	private.Get("/sites/:id/icon", s.siteIcon)
	private.Get("/metrics", metricsHandler(app, s.dataDir))
	files.Register(private, s.filesRoot)
	index := filepath.Join(s.frontendDir, "index.html")
	app.Get("/login", func(c fiber.Ctx) error { return c.SendFile(index) })
	app.Get("/register", func(c fiber.Ctx) error { return c.SendFile(index) })
	app.Use("/", static.New(s.frontendDir))
	return app
}

func main() {
	workingDir, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}
	dir := filepath.Join(workingDir, "db")
	filesDir := filepath.Join(workingDir, "data")
	if err := os.MkdirAll(filesDir, 0700); err != nil {
		log.Fatal(err)
	}
	filesRoot, err := os.OpenRoot(filesDir)
	if err != nil {
		log.Fatal(err)
	}
	defer filesRoot.Close()
	db, err := openDatabase(dir)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	address := os.Getenv("LISTEN_ADDR")
	if address == "" {
		address = "127.0.0.1:3000"
	}
	s := server{db: db, dataDir: dir, filesRoot: filesRoot, frontendDir: filepath.Join(workingDir, "frontend", "dist")}
	if err := s.app().Listen(address); err != nil {
		log.Fatal(err)
	}
}
