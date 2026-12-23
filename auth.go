package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alexedwards/argon2id"
	"github.com/gofiber/fiber/v3"
	"golang.org/x/crypto/bcrypt"
)

const sessionName = "indexer_session"
const lifetime = 7 * 24 * time.Hour

type credentials struct {
	Username        string `json:"username"`
	Password        string `json:"password"`
	ConfirmPassword string `json:"confirmPassword"`
}

func readCredentials(c fiber.Ctx) (credentials, error) {
	var in credentials
	err := c.Bind().JSON(&in)
	in.Username = strings.TrimSpace(in.Username)
	if err != nil || in.Username == "" || utf8.RuneCountInString(in.Username) > 64 || in.Password == "" {
		return in, fiber.NewError(400, "请输入有效的用户名和密码")
	}
	return in, nil
}

func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func (s server) status(c fiber.Ctx) error {
	var exists bool
	var name string
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM users), COALESCE((
		SELECT username FROM users WHERE EXISTS(SELECT 1 FROM sessions WHERE token_hash=? AND expires_at>?)
	), '')`, tokenHash(c.Cookies(sessionName)), time.Now().Unix()).Scan(&exists, &name)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"registered": exists, "username": name})
}

func (s server) requireSession(c fiber.Ctx) error {
	var valid bool
	err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM sessions WHERE token_hash=? AND expires_at>?)",
		tokenHash(c.Cookies(sessionName)), time.Now().Unix()).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return fiber.NewError(401, "请先登录")
	}
	return c.Next()
}

func (s server) register(c fiber.Ctx) error {
	in, err := readCredentials(c)
	if err != nil {
		return err
	}
	if in.Password != in.ConfirmPassword {
		return fiber.NewError(400, "两次输入的密码不一致")
	}
	hash, err := argon2id.CreateHash(in.Password, &argon2id.Params{
		Memory: 64 * 1024, Iterations: 3, Parallelism: 4, SaltLength: 16, KeyLength: 32,
	})
	if err != nil {
		return err
	}
	return s.startSession(c, in.Username, []byte(hash))
}

func passwordMatches(password, hash string) bool {
	if strings.HasPrefix(hash, "$argon2id$") {
		match, err := argon2id.ComparePasswordAndHash(password, hash)
		return err == nil && match
	}
	// Accounts created with bcrypt only accepted passwords up to 72 bytes.
	return len(password) <= 72 && bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func (s server) login(c fiber.Ctx) error {
	in, err := readCredentials(c)
	if err != nil {
		return err
	}
	var hash string
	err = s.db.QueryRow("SELECT password_hash FROM users WHERE username=?", in.Username).Scan(&hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err != nil || !passwordMatches(in.Password, hash) {
		return fiber.NewError(401, "用户名或密码错误")
	}
	return s.startSession(c, in.Username, nil)
}

func sessionCookie(c fiber.Ctx, token string, maxAge int) {
	c.Cookie(&fiber.Cookie{Name: sessionName, Value: token, Path: "/", MaxAge: maxAge,
		HTTPOnly: true, Secure: c.Protocol() == "https", SameSite: "Strict"})
}

func (s server) startSession(c fiber.Ctx, name string, newPasswordHash []byte) error {
	secret := make([]byte, 32)
	rand.Read(secret)
	token := hex.EncodeToString(secret)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if newPasswordHash != nil {
		result, err := tx.Exec("INSERT INTO users(id,username,password_hash) VALUES(1,?,?) ON CONFLICT(id) DO NOTHING", name, newPasswordHash)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return fiber.NewError(409, "账户已存在，请登录")
		}
	}
	now := time.Now()
	if _, err := tx.Exec("DELETE FROM sessions WHERE expires_at<=? OR token_hash=?", now.Unix(), tokenHash(c.Cookies(sessionName))); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO sessions(token_hash,expires_at) VALUES(?,?)", tokenHash(token), now.Add(lifetime).Unix()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	sessionCookie(c, token, int(lifetime.Seconds()))
	return c.JSON(fiber.Map{"username": name})
}

func (s server) logout(c fiber.Ctx) error {
	if _, err := s.db.Exec("DELETE FROM sessions WHERE token_hash=?", tokenHash(c.Cookies(sessionName))); err != nil {
		return err
	}
	sessionCookie(c, "", -1)
	return c.SendStatus(204)
}
